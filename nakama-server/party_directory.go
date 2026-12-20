package main

// Production party directory and session lifecycle (M6-2C-NIGHT-02 J):
// the live implementation of partyapp.Directory over the three real
// sources — the session registry (the ONLY trusted Actor.Gen), the chat
// presence table (in-world + zone instance) and the character/social
// stores (ownership, realm, account-level blocks) — plus the bridge that
// turns a presence-TTL expiry into a real party offline.
//
// Lock discipline (J): chatPresenceMu, the party Manager's mutex and any
// push happen in separate scopes. The presence sweeper collects expired
// refs UNDER chatPresenceMu and invokes the expiry hook AFTER releasing
// it; the hook re-reads presence (RLock again, briefly) and only then
// calls into the party Service, which takes the Manager lock, and the
// Service pushes only after that lock is released. No path holds two of
// these locks at once.
//
// Single-node note: this registry lives in this process (like the party
// Manager itself); a restart clears it together with every party
// (PARTY_MIGRATION §6/§12.3).

import (
	"context"
	"strconv"
	"sync"

	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partyapp"
)

// partySessions is the process-wide session registry: the party Service
// built in InitModule and the chat_bind activation path share it (one
// process, one generation space — the same single-node scope as the
// party Manager itself).
var partySessions = newSessionRegistry()

// bindPartySession is the string-typed entry for callers that hold the
// legacy plain-string refs (chat_bind); it forwards to the registry.
func bindPartySession(user, ref, sessionID string) uint64 {
	return partySessions.Bind(user, party.CharRef(ref), sessionID)
}

// partyReconnectHook is the reconnect half of the party session
// lifecycle (M6-2C-NIGHT-02 T): set in InitModule when the party RPC
// surface is live, it drives Service.Reconnect on every successful
// chat_bind — a seat offlined by a presence gap comes back the moment
// its session rebinds (the exact inverse of newPresenceExpiryHook).
// nil = party features off (no parties can exist either).
var partyReconnectHook func(user, ref, sessionID string, gen uint64)

// sessionBind tracks one character's CURRENT generation and the single
// session it was issued to (at most one live session per character —
// every Bind replaces the issued map, which is what makes an earlier
// connection stale: its session id no longer maps to any generation).
type sessionBind struct {
	user   string
	gen    uint64
	issued map[string]uint64 // sessionID → generation issued to it
}

// sessionRegistry is THE trusted source of party session generations
// (M6-2C-NIGHT-02 J/K): a generation per character, advanced on every
// bind (login, takeover, character switch), with the generation ISSUED
// to the calling session recorded separately. An RPC's Actor carries the
// generation of ITS OWN session (sessionRegistry.ActorGen) — an old
// connection's session maps to nothing (0) or to an older generation and
// the guard refuses it, while the payload never carries a generation at
// all. Never the zone process generation, never the presence seq
// (PARTY_MIGRATION §15).
type sessionRegistry struct {
	mu      sync.Mutex
	current map[party.CharRef]uint64
	issued  map[party.CharRef]map[string]uint64
	userOf  map[party.CharRef]string
}

func newSessionRegistry() *sessionRegistry {
	return &sessionRegistry{
		current: map[party.CharRef]uint64{},
		issued:  map[party.CharRef]map[string]uint64{},
		userOf:  map[party.CharRef]string{},
	}
}

// Bind activates (or takes over) a session for the character and returns
// the NEW current generation. The issued map is replaced (not merged):
// only the calling session keeps a generation for this character, so
// every earlier connection becomes stale. Binding a character of an
// account that already has other bound characters invalidates them too
// (one account plays one character at a time).
func (r *sessionRegistry) Bind(user string, ref party.CharRef, sessionID string) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current == nil {
		r.current = map[party.CharRef]uint64{}
		r.issued = map[party.CharRef]map[string]uint64{}
		r.userOf = map[party.CharRef]string{}
	}
	for other := range r.current {
		if other != ref && user != "" && r.userOf[other] == user {
			r.current[other]++
			r.issued[other] = map[string]uint64{} // every session of the old char is stale
		}
	}
	r.current[ref]++
	if r.userOf[ref] == "" {
		r.userOf[ref] = user
	} else {
		r.userOf[ref] = user
	}
	r.issued[ref] = map[string]uint64{}
	if sessionID != "" {
		r.issued[ref][sessionID] = r.current[ref]
	}
	return r.current[ref]
}

// Gen is the CURRENT generation of the character (0 = never bound) — the
// directory view the guard compares against.
func (r *sessionRegistry) Gen(ref party.CharRef) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.current[ref]
}

// ActorGen is the generation ISSUED to THIS session for this character
// (0 = this session never bound the character — after any takeover that
// mismatches the current generation and the guard refuses the command).
func (r *sessionRegistry) ActorGen(ref party.CharRef, sessionID string) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.issued[ref][sessionID] // missing key →0 (stale session)
}

// User is the account that last bound the character ("" = none) — the
// expiry hook's Actor identity.
func (r *sessionRegistry) User(ref party.CharRef) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.userOf[ref]
}

// DirectoryDeps are the world queries behind the live directory, injected
// so tests script them and the wiring (K) supplies the real stores.
type DirectoryDeps struct {
	// Presence reports the zone instance a character is currently in
	// ("" = not in the world). Production: the freshness-checked chat
	// presence read (chatPresenceOf).
	Presence func(ref party.CharRef) (zone string, ok bool)
	// Owner resolves the persistent account binding of a character (the
	// charref index). An error is a query failure: Owned fails CLOSED.
	Owner func(user string, ref party.CharRef) (ok bool, err error)
	// Realm resolves existence and faction from the character record.
	Realm func(ref party.CharRef) (realm int, ok bool, err error)
	// Blocks is the ACCOUNT-level, DIRECTIONAL check ("a ignores b").
	// An error must surface — never read as "not blocked".
	Blocks func(a, b party.CharRef) (bool, error)
	// Name resolves the display name for wire messages.
	Name func(ref party.CharRef) string
}

// liveDirectory adapts the deps to partyapp.Directory.
type liveDirectory struct {
	sessions *sessionRegistry
	deps     DirectoryDeps
}

func newLiveDirectory(sessions *sessionRegistry, deps DirectoryDeps) *liveDirectory {
	return &liveDirectory{sessions: sessions, deps: deps}
}

func (d *liveDirectory) Owned(user string, ref party.CharRef) bool {
	ok, err := d.deps.Owner(user, ref)
	return err == nil && ok // fail closed: a failed lookup refuses
}

func (d *liveDirectory) InWorld(ref party.CharRef) (bool, error) {
	_, ok := d.deps.Presence(ref)
	return ok, nil // the presence table is in-memory: it cannot fail
}

func (d *liveDirectory) SessionGen(ref party.CharRef) uint64 {
	return d.sessions.Gen(ref)
}

func (d *liveDirectory) Zone(ref party.CharRef) string {
	zone, _ := d.deps.Presence(ref)
	return zone
}

func (d *liveDirectory) Realm(ref party.CharRef) (int, bool, error) {
	return d.deps.Realm(ref)
}

func (d *liveDirectory) Blocks(a, b party.CharRef) (bool, error) {
	return d.deps.Blocks(a, b)
}

func (d *liveDirectory) Name(ref party.CharRef) string {
	return d.deps.Name(ref)
}

// --- presence expiry → party offline ------------------------------------------

// newPresenceExpiryHook turns a presence-TTL expiry into a REAL offline of
// the party seat (their zone session is gone). The sweeper calls it with
// the refs it just dropped, OUTSIDE chatPresenceMu; here every ref is
// re-checked against the presence table right before the Offline call, so
// a record that was renewed — or a session that re-bound — between
// collection and delivery is never offlined (the previous instance's
// late report must not win the race). Uses the CURRENT session generation
// from the registry; characters we never bound are ignored.
func newPresenceExpiryHook(svc *partyapp.Service, sessions *sessionRegistry) func(refs []string) {
	return func(refs []string) {
		for _, ref := range refs {
			charRef := party.CharRef(ref)
			if chatPresenceOf(ref) != nil {
				continue // renewed meanwhile: not offline after all
			}
			user := sessions.User(charRef)
			if user == "" {
				continue // never bound through this registry
			}
			// Offline is a LIFECYCLE command: it accepts the current
			// generation and refuses only older ones (partyapp). A
			// non-party character answers ErrNotInParty in the Result —
			// expected and ignored.
			//
			// The request id is (generation, clock instant) — NOT a
			// fixed string and NOT a random one (M6-2C-03 §2.2): the
			// idempotency table keys on (character, this id), so the
			// SAME notification delivered twice at the same instant
			// dedups, a replay of an OLD round never collides with a
			// newer round's fingerprint (the fixed "presence-expiry"
			// id made round2 return ErrRequestConflict and never
			// offline), and a genuinely new round (new generation or
			// a later clock instant) executes. Tests advance the
			// injected party clock between rounds.
			gen := sessions.Gen(charRef)
			_, _ = svc.Offline(partyapp.Actor{User: user, Ref: charRef,
				Gen: gen}, "presence-expiry:"+strconv.FormatUint(gen, 10)+
				":"+strconv.FormatInt(svc.Now().UnixNano(), 10))
		}
	}
}

// newPresenceArrivalHook is the RECONNECT half of the presence
// lifecycle (M6-2C-03 §2.2): when a full roster (re-)introduces a
// character, a seat that a presence gap offlined comes back WITHOUT
// waiting for a chat_bind — a brief report gap must not leave a playing
// character grey until the next zone switch. Same discipline as the
// expiry hook: re-read the LIVE table first (a record that vanished
// again, or a character we never bound, is skipped), and the request id
// is (generation, clock instant) so duplicate deliveries dedup while a
// new round executes.
func newPresenceArrivalHook(svc *partyapp.Service, sessions *sessionRegistry) func(refs []string) {
	return func(refs []string) {
		for _, ref := range refs {
			charRef := party.CharRef(ref)
			if chatPresenceOf(ref) == nil {
				continue // gone again before we acted
			}
			user := sessions.User(charRef)
			if user == "" {
				continue // never bound through this registry
			}
			gen := sessions.Gen(charRef)
			// Reconnect is idempotent: an Active seat answers
			// ErrAlreadyOnline (harmless), a partyless character
			// ErrNotInParty — both ignored.
			_, _ = svc.Reconnect(partyapp.Actor{User: user, Ref: charRef,
				Gen: gen}, "presence-arrival:"+strconv.FormatUint(gen, 10)+
				":"+strconv.FormatInt(svc.Now().UnixNano(), 10))
		}
	}
}

// --- production wiring helpers -------------------------------------------------

// chatPresenceDeps builds the presence half of DirectoryDeps on the real
// chat presence table (freshness included: an expired record reads as
// "not in the world").
func chatPresenceDeps() func(party.CharRef) (string, bool) {
	return func(ref party.CharRef) (string, bool) {
		rec := chatPresenceOf(string(ref))
		if rec == nil {
			return "", false
		}
		return rec.ZoneID, true
	}
}

// storeDeps builds the store half of DirectoryDeps over the Nakama
// storage/social handles: ownership through the charref index, realm
// through the character record, directional account blocks through the
// social block index. ctx is the request context the RPC layer should
// refresh per call (M6-2C.2 threading); this default keeps the calls
// bounded to the local runtime.
func storeDeps(io storageIO, social socialIO) DirectoryDeps {
	ctx := context.Background()
	owner := func(user string, ref party.CharRef) (bool, error) {
		if user == "" || ref == "" {
			return false, nil
		}
		got, _, ok, err := ResolveCharRef(ctx, io, string(ref))
		if err != nil {
			return false, err
		}
		return ok && got == user, nil
	}
	realm := func(ref party.CharRef) (int, bool, error) {
		user, char, ok, err := ResolveCharRef(ctx, io, string(ref))
		if err != nil {
			return 0, false, err
		}
		if !ok {
			return 0, false, nil
		}
		// peekCharacter: a directory READ must never write/re-stamp
		st, found, err := peekCharacter(ctx, io, user, char)
		if err != nil {
			return 0, false, err
		}
		if !found || st == nil {
			return 0, false, nil
		}
		return st.Realm, true, nil
	}
	blocks := func(a, b party.CharRef) (bool, error) {
		ua, _, okA, err := ResolveCharRef(ctx, io, string(a))
		if err != nil {
			return false, err
		}
		ub, _, okB, err := ResolveCharRef(ctx, io, string(b))
		if err != nil {
			return false, err
		}
		if !okA || !okB {
			return false, nil // an unknown account cannot have blocked anyone
		}
		// directional: "a's account ignores b"
		return blocksContain(ctx, social, ua, ub)
	}
	name := func(ref party.CharRef) string {
		user, char, ok, err := ResolveCharRef(ctx, io, string(ref))
		if err != nil || !ok {
			return string(ref) // the wire falls back to the ref itself
		}
		st, found, err := peekCharacter(ctx, io, user, char)
		if err != nil || !found || st == nil || st.Name == "" {
			return string(ref)
		}
		return st.Name
	}
	return DirectoryDeps{
		Presence: chatPresenceDeps(),
		Owner:    owner,
		Realm:    realm,
		Blocks:   blocks,
		Name:     name,
	}
}
