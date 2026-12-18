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

// blocksContain reads ONE account's block list (directional check).
func blocksContain(ctx context.Context, io socialIO, ownerUID, otherUID string) (bool, error) {
	idx, err := readBlocks(ctx, io, ownerUID)
	if err != nil {
		return false, err
	}
	return idx.has(otherUID), nil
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

// --- social_request -----------------------------------------------------------

// refRequest identifies the acting character (actor_ref, re-resolved
// against the session — never trusted from the payload) and the target
// (char_ref, the subject of the action).
type refRequest struct {
	CharRef  string `json:"char_ref"`
	ActorRef string `json:"actor_ref"`
}

// socialRequest sends a friend request from the session's character to
// the target ref: identity ownership, rate gate (social.md §5), block
// rules (both directions), same-realm rule and the list caps are all
// enforced BEFORE the pair record is touched.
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
	// Block rules first: target-blocks-caller is silent, the reverse is
	// an explicit "unblock first".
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
	idx, err := readFriendIndex(ctx, io, me.CharRef)
	if err != nil {
		return err
	}
	if entriesContain(idx.Friends, them.CharRef) || entriesContain(idx.Outgoing, them.CharRef) {
		return nil // already friends / already asked: idempotent success
	}
	// Caps before the gate: an over-full list must say so even when the
	// caller is also out of invitation tokens (the two share code8).
	if len(idx.Friends) >= friendLimit {
		return errSocialFriendLimit
	}
	if len(idx.Outgoing) >= maxOutgoing {
		return errSocialPendingCap
	}
	// The invitation gate (social.md §5:1/2s, burst 3) charges NEW
	// invitations only — after the idempotency check, so retries of a
	// pending request and refusals (unknown/blocked/enemy) never burn a
	// token; the fan-out of fresh requests is what gets paced.
	if gate != nil && !gate.allow(sessionUID) {
		return errSocialRate
	}
	return mutatePair(ctx, io, me.CharRef, them.CharRef,
		func(rec *pairRecord) (bool, bool, error) {
			changed, err := rec.applyRequest(me.CharRef, them.CharRef)
			return false, changed, err
		},
		summarize(me), summarize(them))
}

// --- social_accept ------------------------------------------------------------

// socialAccept accepts the request the target sent to the caller. Block
// checks run immediately before the write (SOCIAL_MIGRATION §6: block
// wins the race), and a duplicate accept is an idempotent success.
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
	return mutatePair(ctx, io, me.CharRef, them.CharRef,
		func(rec *pairRecord) (bool, bool, error) {
			changed, err := rec.applyAccept(me.CharRef, them.CharRef)
			return false, changed, err
		},
		summarize(me), summarize(them))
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
	return mutatePair(ctx, io, me.CharRef, them.CharRef,
		func(rec *pairRecord) (bool, bool, error) {
			changed, err := rec.applyDecline(me.CharRef, them.CharRef)
			return false, changed, err
		},
		summarize(me), summarize(them))
}

// socialRemove deletes the whole relation: friendship, my outgoing
// request, or an incoming request (idempotent when nothing is there).
func socialRemove(ctx context.Context, io socialIO, sessionUID, actorRef, targetRef string) error {
	me, err := resolveOwnRef(ctx, io, sessionUID, actorRef)
	if err != nil {
		return err
	}
	_, them, err := resolveTargetRef(ctx, io, targetRef)
	if err != nil {
		return err
	}
	return mutatePair(ctx, io, me.CharRef, them.CharRef,
		func(rec *pairRecord) (bool, bool, error) {
			changed, err := rec.applyRemove(me.CharRef, them.CharRef)
			if err != nil || !changed {
				return false, changed, err
			}
			return true, true, nil // remove = delete the record
		},
		summarize(me), summarize(them))
}

// --- social_list ---------------------------------------------------------------

type listResponse struct {
	CharRef  string        `json:"char_ref"`
	Name     string        `json:"name"`
	Realm    int           `json:"realm"`
	Friends  []friendEntry `json:"friends"`
	Incoming []friendEntry `json:"incoming"`
	Outgoing []friendEntry `json:"outgoing"`
	Blocked  []blockEntry  `json:"blocked"`
}

// socialList returns the authoritative lists for the window (the client
// re-reads after every commit — HTTP refresh, §6).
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
		Blocked: blocks.Blocked,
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
	if out.Blocked == nil {
		out.Blocked = []blockEntry{}
	}
	return out, nil
}

// --- social_block / social_unblock ---------------------------------------------

// socialBlock blocks the target's ACCOUNT (platform.md §9.3): the block
// list is written FIRST so a racing accept observes it (block wins), then
// the pending request between the two given characters is cleared.
// Existing friendships survive a block — the block only silences future
// contact (is_blocked governs M6-2B filtering).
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
	blocks, err := readBlocks(ctx, io, sessionUID)
	if err != nil {
		return err
	}
	if blocks.has(themUID) {
		return nil // idempotent
	}
	if len(blocks.Blocked) >= blockLimit {
		return errSocialBlockLimit
	}
	entry := blockEntry{UserID: themUID, Ref: them.CharRef, Name: them.Name}
	if err := mutateSocial(ctx, io, blockIndexKey(sessionUID),
		func(raw string, found bool) (string, bool, bool, error) {
			idx := &blockIndex{}
			if found {
				if err := json.Unmarshal([]byte(raw), idx); err != nil {
					return "", false, false, errUnmarshal
				}
			}
			if idx.has(themUID) {
				return "", false, false, nil // racer already added it
			}
			if len(idx.Blocked) >= blockLimit {
				return "", false, false, errSocialBlockLimit
			}
			idx.Blocked = append(idx.Blocked, entry)
			out, mErr := jsonBytes(idx)
			return out, false, true, mErr
		}); err != nil {
		return err
	}
	// Clear the pending request between these two characters (accepted
	// friendships are left alone — see doc comment).
	return mutatePair(ctx, io, me.CharRef, them.CharRef,
		func(rec *pairRecord) (bool, bool, error) {
			if rec.Accepted || len(rec.Req) == 0 {
				return false, false, nil
			}
			return true, true, nil
		},
		summarize(me), summarize(them))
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
	return mutateSocial(ctx, io, blockIndexKey(sessionUID),
		func(raw string, found bool) (string, bool, bool, error) {
			if !found {
				return "", false, false, errSocialNotBlocked
			}
			idx := &blockIndex{}
			if err := json.Unmarshal([]byte(raw), idx); err != nil {
				return "", false, false, errUnmarshal
			}
			if !idx.remove(themUID) {
				return "", false, false, errSocialNotBlocked
			}
			out, mErr := jsonBytes(idx)
			return out, false, true, mErr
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
