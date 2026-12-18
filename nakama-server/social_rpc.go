package main

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/heroiclabs/nakama-common/runtime"
)

// M6-2A §6 — the friends & blocks RPC surface. Every call is client →
// Nakama over HTTP (the zone game loop never waits on social storage),
// the acting character comes from a payload charref that is re-resolved
// against the SESSION user, and all reads/writes happen server-side so
// clients cannot forge relations. The client refreshes its lists after
// each commit (HTTP refresh; no socket friend events — §6).
//
// M6-2A.1 §2 — every relation change goes through commitPairChange /
// commitSocial: the pair, BOTH friend indexes and the pinned block lists
// commit in one transaction with both SIDES' capacity verified against
// the snapshot the write is based on. A capacity refusal therefore
// touches nothing, and two pairs racing for one slot serialize on the
// shared character index instead of both winning.

const (
	rpcIdSocialFind    = "social_find"
	rpcIdSocialRequest = "social_request"
	rpcIdSocialAccept  = "social_accept"
	rpcIdSocialDecline = "social_decline"
	rpcIdSocialRemove  = "social_remove"
	rpcIdSocialList    = "social_list"
	rpcIdSocialBlock   = "social_block"
	rpcIdSocialUnblock = "social_unblock"
)

// mapSocialErr converts domain errors into the gRPC codes clients and
// tests assert on. errSocialNotFound is deliberately GENERIC: it is also
// what a target-blocks-caller rejection returns, so the caller cannot
// probe who blocked them (platform.md §9.3 silent ignore).
func mapSocialErr(err error) error {
	switch err {
	case errSocialNotFound, errCharacterNotFound:
		return runtime.NewError(err.Error(), 5) // NOT_FOUND
	case errSocialBlocked, errSocialRealm, errSocialNotPending, errSocialNotBlocked:
		return runtime.NewError(err.Error(), 9) // FAILED_PRECONDITION
	case errSocialFriendLimit, errSocialBlockLimit, errSocialPendingCap, errSocialRate:
		return runtime.NewError(err.Error(), 8) // RESOURCE_EXHAUSTED
	case errSocialSelf, errSocialNoIdentity:
		return runtime.NewError(err.Error(), 3) // INVALID_ARGUMENT
	case ErrForbiddenUser:
		return runtime.NewError(err.Error(), 7) // PERMISSION_DENIED
	case ErrVersionConflict:
		return runtime.NewError(err.Error(), 10) // ABORTED: retry
	default:
		return runtime.NewError(err.Error(), 13) // INTERNAL
	}
}

// --- social_find --------------------------------------------------------------

type findRequest struct {
	Name    string `json:"name"`
	CharRef string `json:"char_ref"`
}

type findResponse struct {
	Found   bool   `json:"found"`
	CharRef string `json:"char_ref,omitempty"`
	Name    string `json:"name,omitempty"`
	Realm   int    `json:"realm,omitempty"`
}

// socialFind resolves a player by charref (exact) or display name (via
// the charname index). A target that has blocked the caller is invisible
// (silent not-found); a caller-side block does NOT hide the target (the
// blocker still sees their own blocked list working).
func socialFind(ctx context.Context, io socialIO, sessionUID string, req findRequest) (findResponse, error) {
	ref := req.CharRef
	if ref == "" {
		if req.Name == "" {
			return findResponse{}, nil
		}
		resolved, ok, err := io.ReadNameIndex(ctx, lowerName(req.Name))
		if err != nil {
			return findResponse{}, err
		}
		if !ok || resolved == "" {
			return findResponse{}, nil
		}
		ref = resolved
	}
	uid, st, err := resolveTargetRef(ctx, io, ref)
	if err == errSocialNotFound {
		return findResponse{}, nil // silent: unknown ref/name
	}
	if err != nil {
		return findResponse{}, err
	}
	blocks, err := blocksContain(ctx, io, uid, sessionUID)
	if err != nil {
		return findResponse{}, err
	}
	if blocks {
		return findResponse{}, nil // target blocked the caller: invisible
	}
	return findResponse{Found: true, CharRef: st.CharRef, Name: st.Name, Realm: st.Realm}, nil
}

// --- shared verification --------------------------------------------------------

// refRequest identifies the acting character (actor_ref, re-resolved
// against the session — never trusted from the payload) and the target
// (char_ref, the subject of the action).
type refRequest struct {
	CharRef  string `json:"char_ref"`
	ActorRef string `json:"actor_ref"`
}

// checkBlocks applies the direction rules against the block lists pinned
// into the transaction: target-blocks-caller is the silent not-found,
// caller-blocks-target the explicit "unblock first".
func checkBlocks(blocks map[string]*blockIndex, callerUID, targetUID string) error {
	if t := blocks[targetUID]; t != nil && t.has(callerUID) {
		return errSocialNotFound
	}
	if c := blocks[callerUID]; c != nil && c.has(targetUID) {
		return errSocialBlocked
	}
	return nil
}

// verifyRelation is the shared capacity + block gate for request and
// accept (§2: BOTH sides, verified against the simulated post-state, at
// commit time — never a stale pre-read, never a truncated list):
//
//   - both sides must have a free friend slot BEFORE a new relation can
//     open (a full target refuses the request early; a full acceptor
//     refuses the accept), and the simulated result must still fit —
//     the reverse-request convergence adds a friend in the same way;
//   - the caller's simulated outgoing must stay within the pending cap;
//   - the pinned block lists are re-checked so a block that committed
//     after our reads forces a retry that then refuses.
func verifyRelation(callerUID, targetUID string) func(preA, postA, preB, postB *friendIndex, blocks map[string]*blockIndex) error {
	return func(preA, postA, preB, postB *friendIndex, blocks map[string]*blockIndex) error {
		if len(preA.Friends) >= friendLimit || len(preB.Friends) >= friendLimit {
			return errSocialFriendLimit
		}
		if len(postA.Friends) > friendLimit || len(postB.Friends) > friendLimit {
			return errSocialFriendLimit
		}
		if len(postA.Outgoing) > maxOutgoing || len(postB.Outgoing) > maxOutgoing {
			return errSocialPendingCap
		}
		return checkBlocks(blocks, callerUID, targetUID)
	}
}

// --- social_request -----------------------------------------------------------

// socialRequest sends a friend request from the session's character to
// the target ref: identity ownership, rate gate (social.md §5), block
// rules (both directions), same-realm rule and the list caps are all
// enforced before the atomic pair commit (which re-verifies caps and
// blocks against the snapshot it writes from).
func socialRequest(ctx context.Context, io socialIO, gate *inviteGate,
	sessionUID, actorRef, targetRef string) error {
	me, err := resolveOwnRef(ctx, io, sessionUID, actorRef)
	if err != nil {
		return err
	}
	if actorRef == targetRef {
		return errSocialSelf
	}
	themUID, them, err := resolveTargetRef(ctx, io, targetRef)
	if err != nil {
		return err
	}
	// Fast-path block UX (the commit pins and re-checks the same lists).
	blocks, err := blocksContain(ctx, io, themUID, sessionUID)
	if err != nil {
		return err
	}
	if blocks {
		return errSocialNotFound
	}
	blocks, err = blocksContain(ctx, io, sessionUID, themUID)
	if err != nil {
		return err
	}
	if blocks {
		return errSocialBlocked
	}
	if me.Realm != them.Realm {
		return errSocialRealm
	}
	idxA, err := readFriendIndex(ctx, io, me.CharRef)
	if err != nil {
		return err
	}
	if entriesContain(idxA.Friends, them.CharRef) || entriesContain(idxA.Outgoing, them.CharRef) {
		return nil // already friends / already asked: idempotent success
	}
	// Fast refusals (both SIDES — M6-2A.1): a doomed request must not
	// burn an invitation token. The commit re-verifies authoritatively.
	idxB, err := readFriendIndex(ctx, io, them.CharRef)
	if err != nil {
		return err
	}
	if len(idxA.Friends) >= friendLimit || len(idxB.Friends) >= friendLimit {
		return errSocialFriendLimit
	}
	if len(idxA.Outgoing) >= maxOutgoing {
		return errSocialPendingCap
	}
	// The invitation gate (social.md §5:1/2s, burst 3) charges NEW
	// invitations only — after the idempotency check, so retries of a
	// pending request and refusals never burn a token. Internal retries
	// inside commitSocial happen BELOW the gate and never re-charge.
	if gate != nil && !gate.allow(sessionUID) {
		return errSocialRate
	}
	return commitPairChange(ctx, io, pairChangeSpec{
		refA: me.CharRef, refB: them.CharRef,
		sumA: summarize(me), sumB: summarize(them),
		transition: func(rec *pairRecord) (bool, bool, error) {
			changed, err := rec.applyRequest(me.CharRef, them.CharRef)
			return false, changed, err
		},
		verify:    verifyRelation(sessionUID, themUID),
		blockUIDs: []string{sessionUID, themUID},
	})
}

// --- social_accept ------------------------------------------------------------

// socialAccept accepts the request the target sent to the caller. The
// same atomic commit as socialRequest: both caps verified on the
// simulated post-state, block lists pinned (block wins the race), and a
// duplicate accept of an existing friendship is an idempotent success
// even when both lists are full (§1.3).
func socialAccept(ctx context.Context, io socialIO, sessionUID, actorRef, targetRef string) error {
	me, err := resolveOwnRef(ctx, io, sessionUID, actorRef)
	if err != nil {
		return err
	}
	if actorRef == targetRef {
		return errSocialSelf
	}
	themUID, them, err := resolveTargetRef(ctx, io, targetRef)
	if err != nil {
		return err
	}
	blocks, err := blocksContain(ctx, io, themUID, sessionUID)
	if err != nil {
		return err
	}
	if blocks {
		return errSocialNotFound
	}
	blocks, err = blocksContain(ctx, io, sessionUID, themUID)
	if err != nil {
		return err
	}
	if blocks {
		return errSocialBlocked
	}
	if me.Realm != them.Realm {
		return errSocialRealm
	}
	return commitPairChange(ctx, io, pairChangeSpec{
		refA: me.CharRef, refB: them.CharRef,
		sumA: summarize(me), sumB: summarize(them),
		transition: func(rec *pairRecord) (bool, bool, error) {
			changed, err := rec.applyAccept(me.CharRef, them.CharRef)
			return false, changed, err
		},
		verify:    verifyRelation(sessionUID, themUID),
		blockUIDs: []string{sessionUID, themUID},
	})
}

// --- social_decline / social_remove ------------------------------------------

// socialDecline drops the incoming request from the target. No block or
// realm checks: declining must always be possible (cleanup never fails).
func socialDecline(ctx context.Context, io socialIO, sessionUID, actorRef, targetRef string) error {
	me, err := resolveOwnRef(ctx, io, sessionUID, actorRef)
	if err != nil {
		return err
	}
	_, them, err := resolveTargetRef(ctx, io, targetRef)
	if err != nil {
		return err
	}
	return commitPairChange(ctx, io, pairChangeSpec{
		refA: me.CharRef, refB: them.CharRef,
		sumA: summarize(me), sumB: summarize(them),
		transition: func(rec *pairRecord) (bool, bool, error) {
			changed, err := rec.applyDecline(me.CharRef, them.CharRef)
			return false, changed, err
		},
	})
}

// socialRemove deletes the whole relation: friendship, my outgoing
// request, or an incoming request (idempotent when nothing is there).
// Removal never capacity-checks — over-limit data converges one step at
// a time (§2), and the tombstone commits with both indexes atomically.
func socialRemove(ctx context.Context, io socialIO, sessionUID, actorRef, targetRef string) error {
	me, err := resolveOwnRef(ctx, io, sessionUID, actorRef)
	if err != nil {
		return err
	}
	_, them, err := resolveTargetRef(ctx, io, targetRef)
	if err != nil {
		return err
	}
	return commitPairChange(ctx, io, pairChangeSpec{
		refA: me.CharRef, refB: them.CharRef,
		sumA: summarize(me), sumB: summarize(them),
		transition: func(rec *pairRecord) (bool, bool, error) {
			changed, err := rec.applyRemove(me.CharRef, them.CharRef)
			if err != nil || !changed {
				return false, changed, err
			}
			return true, true, nil // remove = tombstone the record
		},
	})
}

// --- social_list ---------------------------------------------------------------

type listResponse struct {
	CharRef  string        `json:"char_ref"`
	Name     string        `json:"name"`
	Realm    int           `json:"realm"`
	Friends  []friendEntry `json:"friends"`
	Incoming []friendEntry `json:"incoming"`
	Outgoing []friendEntry `json:"outgoing"`
	Blocked  []blockView   `json:"blocked"`
}

// socialList returns the authoritative lists for the window (the client
// re-reads after every commit — HTTP refresh, §6). The blocked list is
// the PUBLIC view (§3): ref + name only, the internal account id never
// leaves the server. Lists are returned in full — never truncated to
// the cap (over-limit legacy data must stay readable, §20).
func socialList(ctx context.Context, io socialIO, sessionUID, actorRef string) (listResponse, error) {
	me, err := resolveOwnRef(ctx, io, sessionUID, actorRef)
	if err != nil {
		return listResponse{}, err
	}
	idx, err := readFriendIndex(ctx, io, me.CharRef)
	if err != nil {
		return listResponse{}, err
	}
	blocks, err := readBlocks(ctx, io, sessionUID)
	if err != nil {
		return listResponse{}, err
	}
	out := listResponse{
		CharRef: me.CharRef, Name: me.Name, Realm: me.Realm,
		Friends: idx.Friends, Incoming: idx.Incoming, Outgoing: idx.Outgoing,
		Blocked: make([]blockView, 0, len(blocks.Blocked)),
	}
	for _, b := range blocks.Blocked {
		out.Blocked = append(out.Blocked, blockView{Ref: b.Ref, Name: b.Name})
	}
	if out.Friends == nil {
		out.Friends = []friendEntry{}
	}
	if out.Incoming == nil {
		out.Incoming = []friendEntry{}
	}
	if out.Outgoing == nil {
		out.Outgoing = []friendEntry{}
	}
	return out, nil
}

// --- social_block / social_unblock ---------------------------------------------

// socialBlock blocks the target's ACCOUNT (platform.md §9.3). One
// transaction carries the block-list write and — when a pending
// relation exists — its tombstone; an existing accepted friendship is
// left alone (blocks silence, they do not dissolve). The pair's version
// participates in the transaction, so an accept racing from the other
// side either lands first (block retries, sees accepted, keeps it) or
// is refused by the block lists the accept pinned (§2 ordering: once a
// block commits, no new request or accept can).
func socialBlock(ctx context.Context, io socialIO, sessionUID, actorRef, targetRef string) error {
	me, err := resolveOwnRef(ctx, io, sessionUID, actorRef)
	if err != nil {
		return err
	}
	if actorRef == targetRef {
		return errSocialSelf
	}
	themUID, them, err := resolveTargetRef(ctx, io, targetRef)
	if err != nil {
		return err
	}
	// The indexes participate in the snapshot too: the pending-kill
	// projection below reads them from here (an absent key would read as
	// an empty index and silently skip the write).
	keys := []string{
		blockIndexKey(sessionUID),
		friendIndexKey(me.CharRef),
		friendIndexKey(them.CharRef),
		pairKey(me.CharRef, them.CharRef),
	}
	return commitSocial(ctx, io, keys, func(snap *socialSnapshot) ([]socialWrite, error) {
		listRead := snap.get(blockIndexKey(sessionUID))
		list, err := parseBlockIndex(listRead)
		if err != nil {
			return nil, err
		}
		if list.has(themUID) {
			return nil, nil // idempotent
		}
		if len(list.Blocked) >= blockLimit {
			return nil, errSocialBlockLimit
		}
		list.Blocked = append(list.Blocked,
			blockEntry{UserID: themUID, Ref: them.CharRef, Name: them.Name})
		listValue, err := jsonBytes(list)
		if err != nil {
			return nil, err
		}
		writes := []socialWrite{{Key: blockIndexKey(sessionUID),
			Value: listValue, Version: writeVersion(listRead)}}

		// Kill a pending relation in the SAME transaction — pair
		// tombstone AND both index projections, so no ghost pending can
		// survive the block (accepted friendships are left alone; an
		// absent pair needs no write — a racing accept pins our block
		// list and will be retried into refusal).
		pairRead := snap.get(pairKey(me.CharRef, them.CharRef))
		if pairRead.Found {
			rec := &pairRecord{}
			if err := json.Unmarshal([]byte(pairRead.Raw), rec); err != nil {
				return nil, errUnmarshal
			}
			if len(rec.Req) > 0 && !rec.Accepted {
				tombstone, err := pairWriteValue(rec, true)
				if err != nil {
					return nil, err
				}
				writes = append(writes, socialWrite{Key: pairKey(me.CharRef, them.CharRef),
					Value: tombstone, Version: writeVersion(pairRead)})

				// Project the killed relation out of both indexes (the
				// tombstone's relation state is EMPTY).
				preA, err := parseFriendIndex(snap.get(friendIndexKey(me.CharRef)))
				if err != nil {
					return nil, err
				}
				preB, err := parseFriendIndex(snap.get(friendIndexKey(them.CharRef)))
				if err != nil {
					return nil, err
				}
				postA, postB := preA.clone(), preB.clone()
				if _, err := postA.projectPair(&pairRecord{}, summarize(me), summarize(them)); err != nil {
					return nil, err
				}
				if _, err := postB.projectPair(&pairRecord{}, summarize(them), summarize(me)); err != nil {
					return nil, err
				}
				if !friendIndexEqual(*preA, *postA) {
					out, err := jsonBytes(postA)
					if err != nil {
						return nil, err
					}
					writes = append(writes, socialWrite{Key: friendIndexKey(me.CharRef),
						Value: out, Version: writeVersion(snap.get(friendIndexKey(me.CharRef)))})
				}
				if !friendIndexEqual(*preB, *postB) {
					out, err := jsonBytes(postB)
					if err != nil {
						return nil, err
					}
					writes = append(writes, socialWrite{Key: friendIndexKey(them.CharRef),
						Value: out, Version: writeVersion(snap.get(friendIndexKey(them.CharRef)))})
				}
			}
		}
		return writes, nil
	})
}

// socialUnblock removes the target account from the caller's block list.
func socialUnblock(ctx context.Context, io socialIO, sessionUID, actorRef, targetRef string) error {
	if _, err := resolveOwnRef(ctx, io, sessionUID, actorRef); err != nil {
		return err
	}
	themUID, _, err := resolveTargetRef(ctx, io, targetRef)
	if err != nil {
		return err
	}
	return commitSocial(ctx, io, []string{blockIndexKey(sessionUID)},
		func(snap *socialSnapshot) ([]socialWrite, error) {
			read := snap.get(blockIndexKey(sessionUID))
			if !read.Found {
				return nil, errSocialNotBlocked
			}
			idx := &blockIndex{}
			if err := json.Unmarshal([]byte(read.Raw), idx); err != nil {
				return nil, errUnmarshal
			}
			if !idx.remove(themUID) {
				return nil, errSocialNotBlocked
			}
			out, err := jsonBytes(idx)
			if err != nil {
				return nil, err
			}
			return []socialWrite{{Key: blockIndexKey(sessionUID),
				Value: out, Version: writeVersion(read)}}, nil
		})
}

// summarize packs a character for index projection.
func summarize(st *CharacterState) friendEntry {
	return friendEntry{Ref: st.CharRef, Name: st.Name, Realm: st.Realm}
}

// --- RPC wrappers ---------------------------------------------------------------

func jsonError(err error) (string, error) { return "", mapSocialErr(err) }

// decodeRefs pulls the acting and target charrefs from a payload.
func decodeRefs(payload string) (refRequest, error) {
	req := refRequest{}
	if payload != "" {
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return refRequest{}, errUnmarshal
		}
	}
	return req, nil
}

func rpcSocialFind(io socialIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		uid, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		req := findRequest{}
		if payload != "" {
			if err := json.Unmarshal([]byte(payload), &req); err != nil {
				return "", errUnmarshal
			}
		}
		out, err := socialFind(ctx, io, uid, req)
		if err != nil {
			logger.Error("social_find: %v", err)
			return jsonError(err)
		}
		body, err := json.Marshal(out)
		if err != nil {
			return "", errMarshal
		}
		return string(body), nil
	}
}

// socialRPC wraps a (ctx, io, uid, actorRef, targetRef) operation into a
// Nakama RPC.
func socialRPC(io socialIO, op func(context.Context, socialIO, string, string, string) error) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		uid, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		req, err := decodeRefs(payload)
		if err != nil {
			return "", err
		}
		if err := op(ctx, io, uid, req.ActorRef, req.CharRef); err != nil {
			logger.Error("social rpc: %v", err)
			return jsonError(err)
		}
		return `{"ok":true}`, nil
	}
}

func rpcSocialRequest(io socialIO, gate *inviteGate) nakamaRpcFunc {
	return socialRPC(io, func(ctx context.Context, io socialIO, uid, actorRef, targetRef string) error {
		return socialRequest(ctx, io, gate, uid, actorRef, targetRef)
	})
}

func rpcSocialList(io socialIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		uid, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		req, err := decodeRefs(payload)
		if err != nil {
			return "", err
		}
		out, err := socialList(ctx, io, uid, req.ActorRef)
		if err != nil {
			logger.Error("social_list: %v", err)
			return jsonError(err)
		}
		body, err := json.Marshal(out)
		if err != nil {
			return "", errMarshal
		}
		return string(body), nil
	}
}
