package main

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

// M6-2A §6 — friends and blocks as ONE server-side truth layer on Nakama
// storage. Original rules: social.md §10 (friends are per character, ≤100,
// same realm, formed by an accepted pair), §5 (invitations: 1 per 2 s,
// burst 3, at most 5 pending) and platform.md §9.3 (ignore is ACCOUNT
// level, silent, ≤100, server-side filtered). Nakama's built-in Friends
// API is account-dimension with no accept/reject split, so both features
// ride custom RPCs over storage (SOCIAL_MIGRATION.md §6).
//
// The game zone never sees any of this: RPCs are client → Nakama only,
// so the tick loop stays free of social database work.

const (
	// friendLimit / blockLimit mirror the original caps (SOC-24, SOC-16).
	friendLimit = 100
	blockLimit  = 100
	// maxOutgoing caps a character's pending OUTGOING requests ("at most
	// 5 pending", social.md §5).
	maxOutgoing = 5
	// socialAttempts bounds the read-modify-write convergence loops (see
	// mutateSocial).
	socialAttempts = 6
)

var (
	errSocialSelf        = errors.New("cannot use this action on yourself")
	errSocialNoIdentity  = errors.New("character identity is incomplete")
	errSocialNotFound    = errors.New("player not found")
	errSocialBlocked     = errors.New("player is blocked; unblock them first")
	errSocialRealm       = errors.New("players on opposing realms cannot become friends")
	errSocialFriendLimit = errors.New("friend limit reached")
	errSocialBlockLimit  = errors.New("block limit reached")
	errSocialPendingCap  = errors.New("too many pending friend requests")
	errSocialRate        = errors.New("friend request rate limited; try again shortly")
	errSocialNotPending  = errors.New("no pending friend request")
	errSocialNotBlocked  = errors.New("player is not blocked")
)

// --- pair record (the shared truth) ----------------------------------------

// pairRecord is the canonical relation between TWO character refs (stored
// under the sorted key, SOCIAL_MIGRATION.md §6). Req holds the refs that
// have sent a request; two entries or Accepted mark the accepted state.
// Rev bumps on every real transition (audit/debug only).
type pairRecord struct {
	Req      []string `json:"req,omitempty"`
	Accepted bool     `json:"accepted,omitempty"`
	Rev      int      `json:"rev"`
}

// pairKey is the canonical storage key: refs sorted, so (A,B) and (B,A)
// address the SAME record.
func pairKey(refA, refB string) string {
	if refB < refA {
		refA, refB = refB, refA
	}
	return "social:pair:" + refA + "|" + refB
}

func (p *pairRecord) has(ref string) bool {
	for _, r := range p.Req {
		if r == ref {
			return true
		}
	}
	return false
}

// applyRequest folds a request from `me` into the record. Reverse
// requests converge to accepted (the later arrival accepts by rule), a
// repeat of the same request is an idempotent no-op, and an accepted pair
// stays accepted. Returns whether a write is needed.
func (p *pairRecord) applyRequest(me, them string) (bool, error) {
	if p.Accepted {
		return false, nil // already friends: idempotent success
	}
	if p.has(me) {
		return false, nil // duplicate request: idempotent success
	}
	p.Req = append(p.Req, me)
	if p.has(them) {
		// The other side already asked: converge to accepted.
		p.Accepted = true
	}
	p.Rev++
	return true, nil
}

// applyAccept accepts the request `them` sent to me.
func (p *pairRecord) applyAccept(me, them string) (bool, error) {
	if p.Accepted {
		return false, nil // duplicate accept: idempotent success
	}
	if !p.has(them) {
		return false, errSocialNotPending
	}
	p.Accepted = true
	p.Rev++
	return true, nil
}

// applyDecline drops the incoming request `them` sent (friends are never
// declined through this path — that is remove).
func (p *pairRecord) applyDecline(me, them string) (bool, error) {
	if p.Accepted {
		return false, errSocialNotPending
	}
	if !p.has(them) {
		return false, errSocialNotPending
	}
	p.drop(them)
	p.Rev++
	return true, nil
}

// applyRemove deletes the whole relation: an accepted friendship, my own
// outgoing request, or an incoming request I do not want.
func (p *pairRecord) applyRemove(me, them string) (bool, error) {
	if !p.Accepted && !p.has(me) && !p.has(them) {
		return false, nil // already gone: idempotent success
	}
	return true, nil // out = delete (handled by the caller's apply wrapper)
}

func (p *pairRecord) drop(ref string) {
	out := p.Req[:0]
	for _, r := range p.Req {
		if r != ref {
			out = append(out, r)
		}
	}
	p.Req = out
}

// --- per-character index (the read model) -----------------------------------

// friendEntry is the display summary stored in a character's index.
type friendEntry struct {
	Ref   string `json:"ref"`
	Name  string `json:"name"`
	Realm int    `json:"realm"`
}

// friendIndex is the per-ref read model: three buckets, one per relation
// direction. Entries are projections of the pair records — recomputed on
// every mutation of a pair they touch (healed, never authoritative).
type friendIndex struct {
	Outgoing []friendEntry `json:"outgoing,omitempty"`
	Incoming []friendEntry `json:"incoming,omitempty"`
	Friends  []friendEntry `json:"friends,omitempty"`
}

// clone deep-copies the index so a simulated projection can never touch
// the snapshot's slices (projectPair reuses the backing arrays).
func (idx *friendIndex) clone() *friendIndex {
	return &friendIndex{
		Outgoing: append([]friendEntry(nil), idx.Outgoing...),
		Incoming: append([]friendEntry(nil), idx.Incoming...),
		Friends:  append([]friendEntry(nil), idx.Friends...),
	}
}

func entriesContain(list []friendEntry, ref string) bool {
	for _, e := range list {
		if e.Ref == ref {
			return true
		}
	}
	return false
}

// projectPair rewrites THIS ref's entries for the given pair inside the
// index (removes any stale entry for other, then inserts per state).
// Returns whether a write is needed.
func (idx *friendIndex) projectPair(rec *pairRecord, me, other friendEntry) (bool, error) {
	before := friendIndex{
		Outgoing: append([]friendEntry(nil), idx.Outgoing...),
		Incoming: append([]friendEntry(nil), idx.Incoming...),
		Friends:  append([]friendEntry(nil), idx.Friends...),
	}
	removeEntry := func(list []friendEntry, ref string) []friendEntry {
		out := list[:0]
		for _, e := range list {
			if e.Ref != ref {
				out = append(out, e)
			}
		}
		return out
	}
	idx.Outgoing = removeEntry(idx.Outgoing, other.Ref)
	idx.Incoming = removeEntry(idx.Incoming, other.Ref)
	idx.Friends = removeEntry(idx.Friends, other.Ref)

	switch {
	case rec.Accepted:
		idx.Friends = append(idx.Friends, other)
	case rec.has(me.Ref):
		idx.Outgoing = append(idx.Outgoing, other)
	case rec.has(other.Ref):
		idx.Incoming = append(idx.Incoming, other)
	default:
		// No relation: entries stay removed.
	}
	return !friendIndexEqual(before, *idx), nil
}

func friendIndexEqual(a, b friendIndex) bool {
	return entriesEqual(a.Outgoing, b.Outgoing) &&
		entriesEqual(a.Incoming, b.Incoming) &&
		entriesEqual(a.Friends, b.Friends)
}

func entriesEqual(a, b []friendEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// --- account block index -----------------------------------------------------

// blockEntry records WHICH account was blocked, plus the character the
// blocker saw at the time (original: only the typed/seen name is kept).
type blockEntry struct {
	UserID string `json:"user_id"`
	Ref    string `json:"ref"`
	Name   string `json:"name"`
}

// blockView is the PUBLIC shape of a block entry (§3): clients get the
// character ref and display name only — the account id stays inside the
// persisted blockEntry for server-side matching and never leaves in
// listResponse.
type blockView struct {
	Ref  string `json:"ref"`
	Name string `json:"name"`
}

// blockIndex is account-dimension: one list per blocking ACCOUNT, so the
// block survives the target switching characters (platform.md §9.3).
type blockIndex struct {
	Blocked []blockEntry `json:"blocked,omitempty"`
}

func (b *blockIndex) has(uid string) bool {
	for _, e := range b.Blocked {
		if e.UserID == uid {
			return true
		}
	}
	return false
}

func (b *blockIndex) remove(uid string) bool {
	out := b.Blocked[:0]
	found := false
	for _, e := range b.Blocked {
		if e.UserID == uid {
			found = true
			continue
		}
		out = append(out, e)
	}
	b.Blocked = out
	return found
}

// --- storage keys -------------------------------------------------------------

func friendIndexKey(ref string) string   { return "social:friends:" + ref }
func blockIndexKey(userID string) string { return "social:block:" + userID }

// nameIndexKey is the global find-by-name index (SOC-13 was not migrated:
// names are not registered-uniqueness, so the index resolves to the most
// recently bound character of that name — SOCIAL_MIGRATION.md §7).
func nameIndexKey(name string) string {
	return "charname:" + strings.ToLower(strings.TrimSpace(name))
}

// --- rate gate (social.md §5: 1 per 2 s, burst 3) -----------------------------

// inviteGate is a per-actor token bucket: capacity 3, refill one token
// every 2 s. Process-local by design (single-instance slice, §6) with an
// injectable clock for tests.
type inviteGate struct {
	mu     sync.Mutex
	now    func() time.Time
	tokens map[string]float64
	last   map[string]time.Time
}

func newInviteGate() *inviteGate {
	return &inviteGate{
		now:    time.Now,
		tokens: map[string]float64{},
		last:   map[string]time.Time{},
	}
}

const (
	inviteRefillEvery = 2 * time.Second
	inviteBurst       = 3.0
)

// allow reports whether the actor may send another invitation now.
func (g *inviteGate) allow(actor string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	tokens := inviteBurst
	if last, ok := g.last[actor]; ok {
		tokens = g.tokens[actor]
		tokens += now.Sub(last).Seconds() / inviteRefillEvery.Seconds()
		if tokens > inviteBurst {
			tokens = inviteBurst
		}
	}
	g.last[actor] = now
	g.tokens[actor] = tokens
	if tokens < 1 {
		return false
	}
	g.tokens[actor] = tokens - 1
	return true
}

// --- shared helpers ----------------------------------------------------------

// sortRefs returns the canonical (smaller, larger) ref pair.
func sortRefs(a, b string) (string, string) {
	if b < a {
		return b, a
	}
	return a, b
}

// lowerName normalizes a display name for the find index.
func lowerName(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

// jsonBytes marshals a social record (shared error sentinels).
func jsonBytes(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", errMarshal
	}
	return string(b), nil
}
