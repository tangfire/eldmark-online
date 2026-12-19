package main

// J: the production directory and session lifecycle against the real
// Service — session takeover, same-account character switch, presence
// expiry driving a real offline, the late-renew race, the five-minute
// seat expiry, and query failures surfacing as ErrDirectory. The
// presence table used here IS the real chat presence map (the hook
// re-reads it through chatPresenceOf), so the wiring under test is the
// one production runs.

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partyapp"
)

type jClock struct{ t time.Time }

func (c *jClock) Now() time.Time          { return c.t }
func (c *jClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

// jPush records what the Service would send (the in-memory PushSink).
type jPush struct {
	mu   sync.Mutex
	sent int
	last []party.CharRef
}

func (p *jPush) Send(recips []party.CharRef, payload []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent++
	p.last = append([]party.CharRef(nil), recips...)
}

func (p *jPush) total() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sent
}

// jStores scripts the store half of DirectoryDeps (ownership, realm,
// directional blocks) with failure switches.
type jStores struct {
	mu       sync.Mutex
	owners   map[party.CharRef]string
	realms   map[party.CharRef]int
	blocked  map[[2]string]bool
	failBlk  bool
	failReal bool
}

func newJStores() *jStores {
	return &jStores{
		owners:  map[party.CharRef]string{},
		realms:  map[party.CharRef]int{},
		blocked: map[[2]string]bool{},
	}
}

func (s *jStores) own(ref party.CharRef, user string, realm int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.owners[ref] = user
	s.realms[ref] = realm
}

// seedChatPresence puts a FRESH record into the real chat presence table
// (the production read path) and cleans it up at test end.
func seedChatPresence(t *testing.T, ref, zone string) {
	t.Helper()
	chatPresenceMu.Lock()
	chatPresence[ref] = &chatPresenceRecord{ZoneID: zone, Renewed: time.Now()}
	chatPresenceMu.Unlock()
	t.Cleanup(func() {
		chatPresenceMu.Lock()
		delete(chatPresence, ref)
		chatPresenceMu.Unlock()
	})
}

func dropChatPresence(ref string) {
	chatPresenceMu.Lock()
	delete(chatPresence, ref)
	chatPresenceMu.Unlock()
}

// newJService wires a Service exactly like production will: session
// registry + live directory over the REAL chat presence table + scripted
// stores.
func newJService(t *testing.T) (*partyapp.Service, *sessionRegistry, *jStores, *jPush, *jClock) {
	t.Helper()
	clk := &jClock{t: time.Unix(1700000000, 0)}
	sessions := newSessionRegistry()
	stores := newJStores()
	deps := DirectoryDeps{
		Presence: chatPresenceDeps(),
		Owner: func(user string, ref party.CharRef) (bool, error) {
			stores.mu.Lock()
			defer stores.mu.Unlock()
			got, ok := stores.owners[ref]
			return ok && got == user, nil
		},
		Realm: func(ref party.CharRef) (int, bool, error) {
			stores.mu.Lock()
			defer stores.mu.Unlock()
			if stores.failReal {
				return 0, false, errors.New("injected realm failure")
			}
			r, ok := stores.realms[ref]
			return r, ok, nil
		},
		Blocks: func(a, b party.CharRef) (bool, error) {
			stores.mu.Lock()
			defer stores.mu.Unlock()
			if stores.failBlk {
				return false, errors.New("injected blocks failure")
			}
			return stores.blocked[[2]string{string(a), string(b)}], nil
		},
		Name: func(ref party.CharRef) string { return string(ref) },
	}
	dir := newLiveDirectory(sessions, deps)
	push := &jPush{}
	svc := partyapp.NewService(party.NewManager(clk), dir, push, clk)
	return svc, sessions, stores, push, clk
}

// jBind registers a character (owner + fresh presence) and binds its
// first session, returning the Actor.
func jBind(t *testing.T, sessions *sessionRegistry, stores *jStores,
	user string, ref party.CharRef, zone string) partyapp.Actor {
	t.Helper()
	stores.own(ref, user, 1)
	seedChatPresence(t, string(ref), zone)
	return partyapp.Actor{User: user, Ref: ref, Gen: sessions.Bind(user, ref, "sock-"+string(ref))}
}

// The registry advances generations on login, takeover and every
// same-account character switch — old Actors go stale, the current one
// stays valid.
func TestSessionRegistryLifecycle(t *testing.T) {
	r := newSessionRegistry()
	if g := r.Bind("u1", "cr_A", "s1"); g != 1 {
		t.Fatalf("first bind = %d, want1", g)
	}
	if g := r.Bind("u1", "cr_A", "s1"); g != 2 {
		t.Fatalf("takeover = %d, want2", g)
	}
	// the account switches characters: BOTH the new character binds and
	// the previous one is invalidated
	if g := r.Bind("u1", "cr_B", "s1"); g != 1 {
		t.Fatalf("switch to B = %d, want1", g)
	}
	if g := r.Gen("cr_A"); g != 3 {
		t.Fatalf("A after the switch = %d, want3 (invalidated)", g)
	}
	// switching back invalidates B and gives A yet another generation
	if g := r.Bind("u1", "cr_A", "s1"); g != 4 {
		t.Fatalf("switch back to A = %d, want4", g)
	}
	if r.Gen("cr_B") != 2 {
		t.Fatalf("B after switch-back = %d, want2 (invalidated)", r.Gen("cr_B"))
	}
	if r.User("cr_A") != "u1" || r.User("cr_none") != "" {
		t.Fatal("user binding wrong")
	}
	// another account is independent
	if g := r.Bind("u2", "cr_C", "s2"); g != 1 {
		t.Fatalf("other account = %d, want1", g)
	}
}

// A takeover makes the OLD connection's Actor stale: its commands are
// refused through the production registry, the new generation works.
func TestLiveDirectoryTakeoverRefusesOldSession(t *testing.T) {
	svc, sessions, stores, push, _ := newJService(t)
	a := jBind(t, sessions, stores, "u_a", "cr_A", "z1")
	b := jBind(t, sessions, stores, "u_b", "cr_B", "z1")

	inv, err := svc.Invite(a, b.Ref, "i1")
	if err != nil || inv.Code != party.OK {
		t.Fatalf("invite: %v %v", inv.Code, err)
	}
	acc, err := svc.Respond(b, a.Ref, inv.InviteID, true, "r1")
	if err != nil || acc.Code != party.OK {
		t.Fatalf("accept: %v %v", acc.Code, err)
	}
	pid := acc.PartyID

	// takeover on A's account: the old gen1 Actor may not kick anymore
	newGen := sessions.Bind("u_a", "cr_A", "sock-a")
	if newGen <= a.Gen {
		t.Fatalf("takeover did not advance: %d <= %d", newGen, a.Gen)
	}
	before := push.total()
	res, err := svc.Kick(a, b.Ref, pid, "old-connection")
	if err != partyapp.ErrWrongSession {
		t.Fatalf("old connection kick: err = %v, want ErrWrongSession", err)
	}
	if push.total() != before {
		t.Fatalf("the refused kick pushed %d messages", push.total()-before)
	}
	if !svc.Manager().Snapshot(b.Ref).InParty {
		t.Fatal("the old connection kicked the teammate")
	}

	// the NEW generation performs the same command (positive control)
	fresh := partyapp.Actor{User: "u_a", Ref: "cr_A", Gen: newGen}
	res, err = svc.Kick(fresh, b.Ref, pid, "new-connection")
	if err != nil || res.Code != party.OK {
		t.Fatalf("new session kick: %v %v", res.Code, err)
	}
	if svc.Manager().Snapshot(b.Ref).InParty {
		t.Fatal("the new session's kick did not apply")
	}
}

// Same-account character switch: the previous character's Actor goes
// stale (its generation was invalidated by the switch).
func TestLiveDirectoryCharacterSwitchInvalidatesOldActor(t *testing.T) {
	svc, sessions, stores, _, _ := newJService(t)
	a1 := jBind(t, sessions, stores, "u_a", "cr_A1", "z1")
	mate := jBind(t, sessions, stores, "u_b", "cr_B", "z1")
	inv, err := svc.Invite(a1, mate.Ref, "i")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Respond(mate, a1.Ref, inv.InviteID, true, "r"); err != nil {
		t.Fatal(err)
	}

	// the same account logs in its OTHER character: cr_A1's old Actor
	// (gen1) must be stale even though cr_A1's own presence is unchanged
	sessions.Bind("u_a", "cr_A1x", "sock-a") // (invalidates cr_A1: gen1 →2)
	stale := partyapp.Actor{User: "u_a", Ref: "cr_A1", Gen: a1.Gen}
	if _, err := svc.Leave(stale, 0, "old-char"); err != partyapp.ErrWrongSession {
		t.Fatalf("old character leave: err = %v, want ErrWrongSession", err)
	}
	if !svc.Manager().Snapshot(mate.Ref).InParty {
		t.Fatal("the stale character left the party")
	}
	// the current generation of cr_A1 still works
	fresh := partyapp.Actor{User: "u_a", Ref: "cr_A1", Gen: sessions.Gen("cr_A1")}
	if _, err := svc.Leave(fresh, 0, "fresh"); err != nil {
		t.Fatalf("fresh actor leave: %v", err)
	}
}

// The presence-TTL expiry drives a REAL offline through the hook, the
// late-renew race never offlines a reappeared character, and the seat
// expires after the five-minute grace.
func TestPresenceExpiryDrivesOffline(t *testing.T) {
	svc, sessions, stores, push, clk := newJService(t)
	a := jBind(t, sessions, stores, "u_a", "cr_A", "z1")
	b := jBind(t, sessions, stores, "u_b", "cr_B", "z1")
	inv, err := svc.Invite(a, b.Ref, "i")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Respond(b, a.Ref, inv.InviteID, true, "r"); err != nil {
		t.Fatal(err)
	}
	hook := newPresenceExpiryHook(svc, sessions)

	// B's zone session dies: presence expires (the sweeper drops the
	// record and hands the ref to the hook) → the seat goes offline
	dropChatPresence(string(b.Ref))
	hook([]string{string(b.Ref)})
	snap := svc.Manager().Snapshot(b.Ref)
	if !snap.InParty {
		t.Fatal("the expiry removed the member instead of offlining the seat")
	}
	if snap.Party.Members[1].Online {
		t.Fatal("the seat is still marked online after the presence expiry")
	}
	if push.total() == 0 {
		t.Fatal("the offline was not pushed to the remaining member")
	}

	// the five-minute grace: the seat survives until the deadline, then
	// the sweep dissolves the two-member party
	clk.Advance(299 * time.Second)
	svc.Manager().Expire()
	if !svc.Manager().Snapshot("cr_A").InParty {
		t.Fatal("the seat expired before its deadline")
	}
	clk.Advance(time.Second)
	svc.Manager().Expire()
	if svc.Manager().Snapshot("cr_A").InParty {
		t.Fatal("the lapsed seat still holds the party together")
	}
}

// The late-report race: A's presence record is collected by the sweeper
// but renewed before the hook runs — the hook must NOT offline him (the
// previous instance's late report never wins). A never-bound character
// is ignored entirely.
func TestPresenceExpiryLateRenewSkipsOffline(t *testing.T) {
	svc, sessions, stores, _, _ := newJService(t)
	a := jBind(t, sessions, stores, "u_a", "cr_A", "z1")
	mate := jBind(t, sessions, stores, "u_b", "cr_B", "z1")
	inv, err := svc.Invite(a, mate.Ref, "i")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Respond(mate, a.Ref, inv.InviteID, true, "r"); err != nil {
		t.Fatal(err)
	}
	hook := newPresenceExpiryHook(svc, sessions)

	// collected as expired… then the zone renews the record before the
	// hook delivers (a rebind raced the sweeper)
	dropChatPresence(string(a.Ref))
	seedChatPresence(t, string(a.Ref), "z1") // renewed: fresh again
	hook([]string{string(a.Ref), "cr_never_bound"})

	snap := svc.Manager().Snapshot(a.Ref)
	if !snap.InParty || !snap.Party.Members[0].Online {
		t.Fatalf("a renewed presence was offlined: %+v", snap)
	}
	if svc.Manager().Snapshot("cr_never_bound").InParty {
		t.Fatal("an unbound character gained party state")
	}
}

// A failed store query through the LIVE directory surfaces as
// ErrDirectory (fail closed), never as a negative fact.
func TestLiveDirectoryQueryFailures(t *testing.T) {
	svc, sessions, stores, _, _ := newJService(t)
	a := jBind(t, sessions, stores, "u_a", "cr_A", "z1")
	_ = jBind(t, sessions, stores, "u_b", "cr_B", "z1")

	stores.mu.Lock()
	stores.failBlk = true
	stores.mu.Unlock()
	if _, err := svc.Invite(a, "cr_B", "f1"); err != partyapp.ErrDirectory {
		t.Fatalf("blocks failure: err = %v, want ErrDirectory", err)
	}
	if len(svc.Manager().Snapshot("cr_B").Invites) != 0 {
		t.Fatal("a failed blocks query still created an invitation")
	}

	stores.mu.Lock()
	stores.failBlk = false
	stores.failReal = true
	stores.mu.Unlock()
	if _, err := svc.Invite(a, "cr_B", "f2"); err != partyapp.ErrDirectory {
		t.Fatalf("realm failure: err = %v, want ErrDirectory", err)
	}
}
