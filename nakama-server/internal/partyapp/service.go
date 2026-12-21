// Package partyapp is the server-side command adapter (M6-2C.1e): the
// functions the future Nakama RPC handlers will call. It owns the
// business path — authenticated caller identity → character ownership
// and current session generation → presence/faction/block facts resolved
// OUTSIDE the core's critical section → party.Manager atomic operation →
// per-recipient messages built AFTER the lock is released.
//
// Scope honesty: this is a single-node, in-memory party model. A process
// restart dissolves every party (members get "not in a party" on their
// next snapshot); multi-instance deployment is unsupported until the
// state moves out of the process (PARTY_MIGRATION §6). Nothing here is
// registered in main.go — the RPC wiring is M6-2C.2, and no code from
// the unaccepted chat branch is used.
//
// Network pushes are replaced by PushSink: an in-memory receiver that
// records (recipients, payload) so tests can assert exactly who would
// receive what, over the partywire JSON protocol.
package partyapp

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partywire"
)

// Pre-core refusals: the party core never ran, so these are adapter
// faults, not party.ErrorCodes.
var (
	// ErrNotOwned: the session tries to act as a character it does not
	// own — always refused, before any fact is resolved.
	ErrNotOwned = errors.New("character not owned by this session")
	// ErrNotInWorld: a gameplay command from a character that is not
	// present (offline seats cannot invite or answer).
	ErrNotInWorld = errors.New("character not in the world")
	// ErrWrongSession: a session generation older than the directory's
	// current one (a late offline/reconnect notice from a dead session).
	ErrWrongSession = errors.New("stale session generation")
	// ErrNotInParty: a party-only operation (chat) from a character that
	// holds no membership.
	ErrNotInParty = errors.New("character is not in a party")
	// ErrDirectory: a world query (presence, realm, blocks) FAILED. The
	// command is refused before it can touch the Manager — a failure is
	// never interpreted as a negative fact (J).
	ErrDirectory = errors.New("directory query failed")
)

// Directory is the integration-facing dependency: everything the core
// needs from the outside world, resolved BEFORE the lock. The production
// implementation reads presence/storage; tests script an in-memory fake.
// Blocks is ACCOUNT-level (both directions), so it stays effective across
// a character switch on the same account.
type Directory interface {
	// Owned reports whether user's account owns ref.
	Owned(user string, ref party.CharRef) bool
	// InWorld reports whether the character is currently present. The
	// error channel separates a QUERY FAILURE from "not present": a
	// failure refuses the command (fail closed), it never reads as a
	// negative fact (M6-2C-NIGHT-02 J).
	InWorld(ref party.CharRef) (bool, error)
	// SessionGen is the last-seen session generation (0 = never seen).
	// Offline notices must not be older than this value.
	SessionGen(ref party.CharRef) uint64
	// Zone is the character's current zone instance.
	Zone(ref party.CharRef) string
	// Realm resolves existence and faction in one call (ok=false when
	// the character does not exist; err = the lookup itself failed).
	Realm(ref party.CharRef) (realm int, ok bool, err error)
	// Blocks reports whether a's account ignores b (account-level). A
	// query failure is an error — it must never be mistaken for
	// "not blocked" (that would leak a message past a block).
	Blocks(a, b party.CharRef) (bool, error)
	// Name resolves the display name for wire messages.
	Name(ref party.CharRef) string
}

// PushSink is the in-memory stand-in for the realtime stream.
type PushSink interface {
	// Send delivers payload to exactly these recipients (the transport
	// resolves users later; the adapter never fans out on its own).
	Send(recipients []party.CharRef, payload []byte)
}

// Actor is the authenticated caller: the session's user, the character
// it currently plays, and that session's generation.
type Actor struct {
	User string
	Ref  party.CharRef
	Gen  uint64
}

// Stats are the adapter's refusal counters (M6-2C-NIGHT-02 S): fixed
// reasons only — never a player id, never a message body — so a test can
// fault-inject and assert HOW a command was refused without leaking
// identity into metrics.
type Stats struct {
	NotOwned     uint64 // bound character belongs to another account
	NotInWorld   uint64 // presence says the character is absent
	WrongSession uint64 // stale/taken-over session generation (H1)
	Directory    uint64 // a directory lookup FAILED (fail closed, J)
	NotInParty   uint64 // a party-only command from a partyless actor
}

// Service wires a real party.Manager to the directory and the push sink.
type Service struct {
	mgr  *party.Manager
	dir  Directory
	push PushSink
	clk  party.Clock

	stNotOwned     atomic.Uint64
	stNotInWorld   atomic.Uint64
	stWrongSession atomic.Uint64
	stDirectory    atomic.Uint64
	stNotInParty   atomic.Uint64

	sweepMu    sync.Mutex
	sweepHooks []func(now time.Time) // periodic work on the ONE lifecycle
}

// Stats snapshots the refusal counters (lock-free read; bounded labels).
func (s *Service) Stats() Stats {
	return Stats{
		NotOwned:     s.stNotOwned.Load(),
		NotInWorld:   s.stNotInWorld.Load(),
		WrongSession: s.stWrongSession.Load(),
		Directory:    s.stDirectory.Load(),
		NotInParty:   s.stNotInParty.Load(),
	}
}

// refuse counts one refusal by its FIXED reason and returns the error
// unchanged, so every command path becomes observable with a single
// return-site wrap (no per-player labels, no payload logging).
func (s *Service) refuse(err error) error {
	switch err {
	case ErrNotOwned:
		s.stNotOwned.Add(1)
	case ErrNotInWorld:
		s.stNotInWorld.Add(1)
	case ErrWrongSession:
		s.stWrongSession.Add(1)
	case ErrDirectory:
		s.stDirectory.Add(1)
	case ErrNotInParty:
		s.stNotInParty.Add(1)
	}
	return err
}

// NewService builds the adapter (clock nil = the manager's real clock
// is not reachable here, so a clock is required for message TTLs).
func NewService(mgr *party.Manager, dir Directory, push PushSink, clk party.Clock) *Service {
	return &Service{mgr: mgr, dir: dir, push: push, clk: clk}
}

// Manager exposes the underlying core for the integration's ticker
// (Expire) and snapshots — deliberately narrow.
func (s *Service) Manager() *party.Manager { return s.mgr }

// PartyIDs and Party are the read-only roster access the2 Hz status
// builder needs (M6-2C-NIGHT-02 M).
func (s *Service) PartyIDs() []party.PartyID { return s.mgr.PartyIDs() }

// Party returns one party's snapshot by id (false = no such party).
func (s *Service) Party(pid party.PartyID) (party.PartySnapshot, bool) {
	return s.mgr.Party(pid)
}

// PartyOf returns the party of one character (the heartbeat roster sync
// and the share-offer membership check; false = partyless).
func (s *Service) PartyOf(ref party.CharRef) (party.PartySnapshot, bool) {
	return s.mgr.PartyOf(ref)
}

func (s *Service) owned(a Actor) error {
	if !s.dir.Owned(a.User, a.Ref) {
		return s.refuse(ErrNotOwned)
	}
	return nil
}

// guard is the uniform precondition of every GAMEPLAY command: the
// session owns the bound character, the character is present, and the
// session generation EQUALS the directory's current one. A stale
// connection (an older generation after a reconnect or takeover) may
// never act — M6-2C-NIGHT-02 H1. Actor.Gen is filled by the RPC layer
// from the trusted server-side session, never from a client payload.
func (s *Service) guard(a Actor) error {
	if err := s.owned(a); err != nil {
		return err
	}
	inWorld, err := s.dir.InWorld(a.Ref)
	if err != nil {
		return s.refuse(ErrDirectory)
	}
	if !inWorld {
		return s.refuse(ErrNotInWorld)
	}
	if a.Gen != s.dir.SessionGen(a.Ref) {
		return s.refuse(ErrWrongSession)
	}
	return nil
}

// recheckGen runs AFTER the (possibly slow) fact queries: a session
// takeover that lands while the caller was reading storage invalidates
// the command before it can touch the Manager ("slow query, then
// re-verify" — the old connection must not change party state).
func (s *Service) recheckGen(a Actor) error {
	if a.Gen != s.dir.SessionGen(a.Ref) {
		return s.refuse(ErrWrongSession)
	}
	return nil
}

// deliver pushes the result's events AFTER the unlock (the core built
// them inside the critical section; the adapter never sends while the
// lock is held). Failed commands still carry their lazy-cleanup events
// (M6-2C1A A) and those are delivered too — but a plain refusal without
// cleanup reaches nobody. Roster-changing events are followed by the
// per-recipient roster (each recipient's OWN view: a leaver receives the
// empty roster, the remaining members the full one).
func (s *Service) deliver(a Actor, res party.Result) {
	names := map[party.CharRef]string{}
	learn := func(refs ...party.CharRef) {
		for _, ref := range refs {
			if ref != "" {
				if _, ok := names[ref]; !ok {
					names[ref] = s.dir.Name(ref)
				}
			}
		}
	}
	for _, ev := range res.Events {
		learn(ev.Inviter, ev.Target, ev.Subject, ev.NewLeader)
		// An invitation's countdown comes from its CREATION deadline: a
		// delayed push must not hand out a fresh60 s (M6-2C-NIGHT-02 H3).
		// If the invitation is already gone (cancelled/consumed while
		// this push waited), the message is skipped — the receiver's
		// retired-id set is the second layer.
		ttl := time.Duration(party.InviteTTL)
		if ev.Kind == party.EventInviteCreated {
			exp, found := s.inviteDeadline(ev.InviteID, ev.Target)
			if !found {
				continue
			}
			ttl = exp.Sub(s.clk.Now())
		}
		msg, ok := partywire.Event(ev, names, ttl, s.clk.Now())
		if !ok {
			continue
		}
		wire, err := partywire.Marshal(msg)
		if err != nil {
			continue
		}
		s.push.Send(ev.Recipients, wire)
		if !rostered(ev.Kind) {
			continue
		}
		for _, r := range ev.Recipients {
			roster := s.rosterMessage(r, ev.PartyID)
			if rw, err := partywire.Marshal(roster); err == nil {
				s.push.Send([]party.CharRef{r}, rw)
			}
		}
		// A leave does not address the leaver themselves (they are gone
		// from the roster) — but their client still needs the
		// authoritative empty roster to drop the old one (H2: the
		// leaver's clear must exist and apply on the receiver).
		if ev.Kind == party.EventMemberLeft && ev.Subject != "" &&
			!containsCharRef(ev.Recipients, ev.Subject) {
			roster := s.rosterMessage(ev.Subject, ev.PartyID)
			if rw, err := partywire.Marshal(roster); err == nil {
				s.push.Send([]party.CharRef{ev.Subject}, rw)
			}
		}
	}
}

// inviteDeadline looks up the creation deadline of an invitation in the
// target's current view (post-command state, outside the core lock).
func (s *Service) inviteDeadline(id party.InviteID, target party.CharRef) (time.Time, bool) {
	snap := s.mgr.Snapshot(target)
	for _, inv := range snap.Invites {
		if inv.ID == id {
			return inv.ExpiresAt, true
		}
	}
	return time.Time{}, false
}

// containsCharRef reports whether ref is in the list.
func containsCharRef(list []party.CharRef, ref party.CharRef) bool {
	for _, r := range list {
		if r == ref {
			return true
		}
	}
	return false
}

func rostered(k party.EventKind) bool {
	switch k {
	case party.EventMemberJoined, party.EventMemberLeft,
		party.EventLeaderChanged, party.EventPartyDisbanded:
		return true
	}
	return false
}

// rosterMessage builds the roster from THIS recipient's view: a member
// sees the party, a leaver/kicked sees the empty roster (the original's
// "no party" message).
func (s *Service) rosterMessage(recipient party.CharRef, pid party.PartyID) partywire.PartyRoster {
	snap := s.mgr.Snapshot(recipient)
	if !snap.InParty || snap.Party == nil {
		return partywire.PartyRoster{
			Type: partywire.TypeRoster, PartyID: partywire.U64(uint64(pid)),
			Revision: "0", Leader: "",
			// explicit empty array: a nil slice would marshal as
			// "members":null and break JSON reducers on the client
			// (M6-2C-NIGHT-02 T — the leaver's terminal clear)
			Members: []partywire.RosterMember{},
		}
	}
	names := make(map[party.CharRef]string, len(snap.Party.Members))
	for _, m := range snap.Party.Members {
		names[m.CharRef] = s.dir.Name(m.CharRef)
	}
	return partywire.Roster(snap.Party.ID, snap.Party.Revision, snap.Party.Leader,
		snap.Party.Members, names)
}

// --- commands ------------------------------------------------------------------

// Invite sends an invitation after resolving every world fact outside
// the lock (existence, presence, realm, both block directions).
func (s *Service) Invite(a Actor, target party.CharRef, requestID string) (party.Result, error) {
	if err := s.guard(a); err != nil {
		return party.Result{}, err
	}
	tRealm, tExists, err := s.dir.Realm(target)
	if err != nil {
		return party.Result{}, s.refuse(ErrDirectory)
	}
	iRealm, iExists, err := s.dir.Realm(a.Ref)
	if err != nil {
		return party.Result{}, s.refuse(ErrDirectory)
	}
	if !iExists {
		return party.Result{}, s.refuse(ErrNotInWorld) // vanished mid-call
	}
	targetInWorld, err := s.dir.InWorld(target)
	if err != nil {
		return party.Result{}, s.refuse(ErrDirectory)
	}
	targetBlocks, err := s.dir.Blocks(target, a.Ref)
	if err != nil {
		return party.Result{}, s.refuse(ErrDirectory) // never "not blocked"
	}
	inviterBlocks, err := s.dir.Blocks(a.Ref, target)
	if err != nil {
		return party.Result{}, s.refuse(ErrDirectory)
	}
	if err := s.recheckGen(a); err != nil {
		return party.Result{}, err // the session switched during the lookup
	}
	f := party.InviteFacts{
		TargetExists:        tExists,
		TargetInWorld:       tExists && targetInWorld,
		TargetRealm:         tRealm,
		InviterRealm:        iRealm,
		TargetBlocksInviter: targetBlocks,
		InviterBlocksTarget: inviterBlocks,
	}
	res := s.mgr.Invite(a.Ref, target, f, requestID)
	s.deliver(a, res)
	return res, nil
}

// Respond accepts or declines the invitation named by inviteID.
func (s *Service) Respond(a Actor, inviter party.CharRef, inviteID party.InviteID,
	accept bool, requestID string) (party.Result, error) {
	if err := s.guard(a); err != nil {
		return party.Result{}, err
	}
	// Prompt contract (M6-2C-03 §2.1): a response MAY omit the inviter
	// — it is derived from the invitation itself (which must be
	// addressed to THIS character). An EXPLICIT target_ref still wins
	// and is validated: a contradiction is refused by the core as
	// ErrNoInvitation (the negative case).
	if inviter == "" {
		inviter, _ = s.mgr.InviteInviter(a.Ref, inviteID)
	}
	aRealm, aExists, err := s.dir.Realm(a.Ref)
	if err != nil {
		return party.Result{}, s.refuse(ErrDirectory)
	}
	if !aExists {
		return party.Result{}, s.refuse(ErrNotOwned)
	}
	// Facts are resolved only when the inviter is known; a failed
	// derivation means "no such invitation for this actor" and the
	// core answers ErrNoInvitation without consulting them (an empty
	// inviter must never be looked up as a world fact).
	var f party.RespondFacts
	if inviter != "" {
		iRealm, iExists, err := s.dir.Realm(inviter)
		if err != nil {
			return party.Result{}, s.refuse(ErrDirectory)
		}
		inviterInWorld, err := s.dir.InWorld(inviter)
		if err != nil {
			return party.Result{}, s.refuse(ErrDirectory)
		}
		actorBlocks, err := s.dir.Blocks(a.Ref, inviter)
		if err != nil {
			return party.Result{}, s.refuse(ErrDirectory)
		}
		inviterBlocks, err := s.dir.Blocks(inviter, a.Ref)
		if err != nil {
			return party.Result{}, s.refuse(ErrDirectory)
		}
		f = party.RespondFacts{
			InviterExists:      iExists,
			InviterInWorld:     iExists && inviterInWorld,
			ActorRealm:         aRealm,
			InviterRealm:       iRealm,
			ActorBlocksInviter: actorBlocks,
			InviterBlocksActor: inviterBlocks,
		}
	}
	if err := s.recheckGen(a); err != nil {
		return party.Result{}, err // the session switched during the lookup
	}
	res := s.mgr.Respond(a.Ref, inviter, inviteID, accept, f, requestID)
	s.deliver(a, res)
	return res, nil
}

// Leave leaves the actor's party, optionally bound to the party id the
// client displayed (a late button from a dead membership is refused).
func (s *Service) Leave(a Actor, expectParty party.PartyID, requestID string) (party.Result, error) {
	if err := s.guard(a); err != nil {
		return party.Result{}, err
	}
	res := s.mgr.Leave(a.Ref, expectParty, requestID)
	s.deliver(a, res)
	return res, nil
}

// Kick removes target from the actor's party (captain only, in core).
func (s *Service) Kick(a Actor, target party.CharRef, expectParty party.PartyID,
	requestID string) (party.Result, error) {
	if err := s.guard(a); err != nil {
		return party.Result{}, err
	}
	res := s.mgr.Kick(a.Ref, target, expectParty, requestID)
	s.deliver(a, res)
	return res, nil
}

// TransferLeader hands the captaincy over (captain only, in core).
func (s *Service) TransferLeader(a Actor, target party.CharRef, expectParty party.PartyID,
	requestID string) (party.Result, error) {
	if err := s.guard(a); err != nil {
		return party.Result{}, err
	}
	res := s.mgr.TransferLeader(a.Ref, target, expectParty, requestID)
	s.deliver(a, res)
	return res, nil
}

// ZoneSwitch is the explicit no-op: a zone change never leaves the party
// (SOC-22) and pushes nothing.
func (s *Service) ZoneSwitch(a Actor) (party.Result, error) {
	if err := s.guard(a); err != nil {
		return party.Result{}, err
	}
	return s.mgr.OnZoneSwitch(a.Ref), nil
}

// Offline records a real disconnect. LIFECYCLE command (M6-2C-NIGHT-02
// H1): it deliberately does NOT require presence or generation equality —
// the actor is going offline — but a notice from a generation OLDER than
// the directory's current one is refused before it can touch the core
// (a newer generation may lead the directory: the offline notice of the
// session presence has not registered yet).
func (s *Service) Offline(a Actor, requestID string) (party.Result, error) {
	if err := s.owned(a); err != nil {
		return party.Result{}, err
	}
	if a.Gen < s.dir.SessionGen(a.Ref) {
		return party.Result{}, s.refuse(ErrWrongSession)
	}
	res := s.mgr.OnOffline(a.Ref, a.Gen, requestID)
	s.deliver(a, res)
	return res, nil
}

// Reconnect restores a member from the grace period (same generation
// discipline as Offline).
func (s *Service) Reconnect(a Actor, requestID string) (party.Result, error) {
	if err := s.owned(a); err != nil {
		return party.Result{}, err
	}
	if a.Gen < s.dir.SessionGen(a.Ref) {
		return party.Result{}, s.refuse(ErrWrongSession)
	}
	res := s.mgr.OnReconnect(a.Ref, a.Gen, requestID)
	s.deliver(a, res)
	return res, nil
}

// Snapshot is the reconnect pull: the core's read-only view plus the
// wire message for the caller (no events — a read pushes nothing).
func (s *Service) Snapshot(a Actor) (party.Snapshot, partywire.PartySnapshot, error) {
	if err := s.guard(a); err != nil {
		return party.Snapshot{}, partywire.PartySnapshot{}, err
	}
	snap := s.mgr.Snapshot(a.Ref)
	names := make(map[party.CharRef]string, len(snap.Invites))
	if snap.InParty && snap.Party != nil {
		for _, m := range snap.Party.Members {
			names[m.CharRef] = s.dir.Name(m.CharRef)
		}
	}
	// Pending invitations belong to partyless characters too: their
	// inviter's display name must resolve here as well (M6-2C-06 §2.4 —
	// the old map only held party members, so the snapshot fell back to
	// the raw CharRef for every pending invitation).
	for _, inv := range snap.Invites {
		if inv.Inviter != "" {
			if _, ok := names[inv.Inviter]; !ok {
				names[inv.Inviter] = s.dir.Name(inv.Inviter)
			}
		}
	}
	wire := partywire.Snapshot(snap, names, nil, 0, s.clk.Now())
	return snap, wire, nil
}

// PartyChatRecipients resolves the OTHER members who may receive one
// line from actor: membership straight from the core snapshot, then the
// account-level block filter in BOTH directions (friend and teammate are
// independent relations — a block hides the line even between party
// members; M6-2C-NIGHT-02 L).
//
// It ROUTES ONLY: chat_send is the single delivery path (sanitize, rate,
// request_id dedup, binding index, unified message id, explicit
// StreamSend) — this function never pushes, so the two layers can never
// double-send. Callers re-resolve right before delivery: a membership
// change during a slow query then simply drops the departed member from
// the fresh list.
func (s *Service) PartyChatRecipients(a Actor) ([]party.CharRef, error) {
	if err := s.guard(a); err != nil {
		return nil, err
	}
	snap := s.mgr.Snapshot(a.Ref)
	if !snap.InParty {
		return nil, s.refuse(ErrNotInParty)
	}
	var recips []party.CharRef
	for _, m := range snap.Party.Members {
		if m.CharRef == a.Ref {
			continue
		}
		ab, err := s.dir.Blocks(a.Ref, m.CharRef)
		if err != nil {
			return nil, s.refuse(ErrDirectory) // never means "unblocked"
		}
		ba, err := s.dir.Blocks(m.CharRef, a.Ref)
		if err != nil {
			return nil, s.refuse(ErrDirectory)
		}
		if ab || ba {
			continue // account-level block wins over membership
		}
		recips = append(recips, m.CharRef)
	}
	return recips, nil
}

// Sweep runs the periodic expiry (Manager.Expire) and delivers the
// cleanup events through the SAME post-unlock path as command results
// (M6-2C-NIGHT-02 K): invitation cancellations, offline removals,
// successions and dissolutions produced by the ticker reach their
// recipients exactly like the ones a lazy command cleanup produces —
// nothing is lost wherever the expiry came from. Returns the events for
// observability.
func (s *Service) Sweep() []party.Event {
	evs := s.mgr.Expire()
	if len(evs) > 0 {
		s.deliver(Actor{}, party.Result{Code: party.OK, Events: evs})
	}
	// hooks share this single lifecycle (e.g. quest share offer expiry):
	// registered once at wiring, run after the core's own expiry.
	s.sweepMu.Lock()
	hooks := append([]func(now time.Time){}, s.sweepHooks...)
	s.sweepMu.Unlock()
	for _, fn := range hooks {
		fn(s.clk.Now())
	}
	return evs
}

// AddSweepHook registers periodic work onto the ONE sweep driver (call
// once at wiring, before the ticker starts).
func (s *Service) AddSweepHook(fn func(now time.Time)) {
	s.sweepMu.Lock()
	s.sweepHooks = append(s.sweepHooks, fn)
	s.sweepMu.Unlock()
}

// Now exposes the adapter clock (tests and TTL math).
func (s *Service) Now() time.Time { return s.clk.Now() }
