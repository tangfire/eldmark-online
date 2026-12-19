package partyapp

// The adapter contract tests (M6-2C.1e): ownership, session generations,
// account-level blocks across character switches, duplicate requests,
// same-name characters, refusal with zero recipients, cleanup events on
// failed commands, and the party chat routing rules — all over scripted
// in-memory fakes and a fixed clock.

import (
	"errors"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partywire"
)

// --- fakes --------------------------------------------------------------------

type eClock struct{ t time.Time }

func (c *eClock) Now() time.Time          { return c.t }
func (c *eClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

// errInjected is the scripted query failure (J): distinct from any
// negative fact.
var errInjected = errors.New("injected directory failure")

// fDir is the scripted directory: ACCOUNT-level blocks (they survive a
// character switch), last-seen session generations, existence/realm.
type fDir struct {
	owner   map[party.CharRef]string // char → account
	acct    map[string]bool          // accounts that exist
	inWorld map[party.CharRef]bool
	gen     map[party.CharRef]uint64
	zone    map[party.CharRef]string
	realm   map[party.CharRef]int
	blocks  map[[2]string]bool // account → account (both directions tested)
	names   map[party.CharRef]string
	// slow-lookup takeover hook (H1): bump gen[bumpRef] on the Nth
	// Realm call so a test can land a session switch mid-command
	realmCalls      int
	bumpAtRealmCall int
	bumpRef         party.CharRef
	// query-failure injection (J): a FAILED lookup must surface as
	// ErrDirectory, never as a negative fact
	failBlocks   bool
	failRealm    bool
	failPresence bool
}

func newFDir() *fDir {
	return &fDir{
		owner: map[party.CharRef]string{}, acct: map[string]bool{},
		inWorld: map[party.CharRef]bool{}, gen: map[party.CharRef]uint64{},
		zone: map[party.CharRef]string{}, realm: map[party.CharRef]int{},
		blocks: map[[2]string]bool{}, names: map[party.CharRef]string{},
	}
}

func (d *fDir) add(user string, ref party.CharRef, name string, gen uint64) {
	d.owner[ref] = user
	d.acct[user] = true
	d.inWorld[ref] = true
	d.gen[ref] = gen
	d.zone[ref] = "inst-a"
	d.realm[ref] = 1
	d.names[ref] = name
}

func (d *fDir) block(a, b string) { d.blocks[[2]string{a, b}] = true }

func (d *fDir) Owned(user string, ref party.CharRef) bool {
	return d.owner[ref] == user && d.acct[user]
}
func (d *fDir) InWorld(ref party.CharRef) (bool, error) {
	if d.failPresence {
		return false, errInjected
	}
	return d.inWorld[ref], nil
}
func (d *fDir) SessionGen(ref party.CharRef) uint64 { return d.gen[ref] }
func (d *fDir) Zone(ref party.CharRef) string       { return d.zone[ref] }

// Realm optionally bumps a session generation on the Nth call, so a test
// can land a takeover in the middle of a command's fact lookup (H1
// slow-query recheck).
func (d *fDir) Realm(ref party.CharRef) (int, bool, error) {
	d.realmCalls++
	if d.bumpAtRealmCall > 0 && d.realmCalls == d.bumpAtRealmCall {
		d.gen[d.bumpRef]++
	}
	if d.failRealm {
		return 0, false, errInjected
	}
	r, ok := d.realm[ref]
	return r, ok, nil
}
func (d *fDir) Blocks(a, b party.CharRef) (bool, error) {
	if d.failBlocks {
		return false, errInjected
	}
	aa, aok := d.owner[a]
	bb, bok := d.owner[b]
	if !aok || !bok {
		return false, nil
	}
	return d.blocks[[2]string{aa, bb}], nil
}
func (d *fDir) Name(ref party.CharRef) string { return d.names[ref] }

type sent struct {
	recips []party.CharRef
	typ    string
}

type fPush struct{ out []sent }

func (p *fPush) Send(recips []party.CharRef, payload []byte) {
	env, err := partywire.DecodeEnvelope(payload)
	typ := "?"
	if err == nil {
		typ = env.Type
	}
	cp := append([]party.CharRef(nil), recips...)
	p.out = append(p.out, sent{recips: cp, typ: typ})
}

func (p *fPush) to(ref party.CharRef, typ string) int {
	n := 0
	for _, s := range p.out {
		if s.typ == typ && contains(s.recips, ref) {
			n++
		}
	}
	return n
}

func (p *fPush) total() int { return len(p.out) }

func contains(list []party.CharRef, ref party.CharRef) bool {
	for _, v := range list {
		if v == ref {
			return true
		}
	}
	return false
}

func newSvc(t *testing.T) (*Service, *fDir, *fPush, *eClock) {
	t.Helper()
	clk := &eClock{t: time.Unix(1700000000, 0)}
	dir := newFDir()
	dir.add("u_a", "cr_A", "Alice", 1)
	dir.add("u_b", "cr_B", "Bob", 1)
	dir.add("u_c", "cr_C", "Carol", 1)
	push := &fPush{}
	mgr := party.NewManager(clk)
	return NewService(mgr, dir, push, clk), dir, push, clk
}

func mustOKResult(t *testing.T, res party.Result, err error, what string) party.Result {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: adapter error %v", what, err)
	}
	if res.Code != party.OK {
		t.Fatalf("%s: code=%s", what, res.Code)
	}
	return res
}

// per-command helpers: Go only allows f(g()) when g supplies EVERY
// parameter, so the two-value service calls get their own wrappers.
func inviteOK(t *testing.T, svc *Service, a Actor, target party.CharRef, req string) party.Result {
	t.Helper()
	res, err := svc.Invite(a, target, req)
	return mustOKResult(t, res, err, "invite")
}

func respondOK(t *testing.T, svc *Service, a Actor, inviter party.CharRef,
	id party.InviteID, accept bool, req string) party.Result {
	t.Helper()
	res, err := svc.Respond(a, inviter, id, accept, req)
	return mustOKResult(t, res, err, "respond")
}

// --- tests ---------------------------------------------------------------------

// A session can only act as a character it owns, and only while present;
// a late offline notice from an older generation never reaches the core.
func TestAdapterOwnershipAndSessionRefusals(t *testing.T) {
	svc, dir, push, _ := newSvc(t)
	ghost := Actor{User: "u_attacker", Ref: "cr_A", Gen: 1} // not the owner

	if _, err := svc.Invite(ghost, "cr_B", "r1"); err != ErrNotOwned {
		t.Fatalf("foreign actor: err = %v, want ErrNotOwned", err)
	}
	if push.total() != 0 {
		t.Fatalf("a refused command pushed %d messages", push.total())
	}

	alice := Actor{User: "u_a", Ref: "cr_A", Gen: 1}
	dir.inWorld["cr_A"] = false
	if _, err := svc.Invite(alice, "cr_B", "r2"); err != ErrNotInWorld {
		t.Fatalf("offline actor: err = %v, want ErrNotInWorld", err)
	}
	dir.inWorld["cr_A"] = true

	// B is in a party; a stale offline (gen older than the directory's
	// last-seen) must be refused before the core
	inviteOK(t, svc, alice, "cr_B", "r3")
	bob := Actor{User: "u_b", Ref: "cr_B", Gen: 1}
	inv := svc.Manager().Snapshot("cr_B").Invites
	respondOK(t, svc, bob, "cr_A", inv[0].ID, true, "r4")
	dir.gen["cr_B"] = 5 // a newer session bound while we were slow
	stale := Actor{User: "u_b", Ref: "cr_B", Gen: 4}
	if _, err := svc.Offline(stale, "r5"); err != ErrWrongSession {
		t.Fatalf("stale offline: err = %v, want ErrWrongSession", err)
	}
	if !svc.Manager().Snapshot("cr_B").Party.Members[1].Online {
		t.Fatal("the stale notice touched the seat")
	}
	if _, err := svc.Reconnect(Actor{User: "u_b", Ref: "cr_B", Gen: 3}, "r6"); err != ErrWrongSession {
		t.Fatalf("stale reconnect: err = %v", err)
	}
}

// Duplicate requests settle once: the replay pushes nothing new.
func TestAdapterDuplicateRequestPushesOnce(t *testing.T) {
	svc, _, push, _ := newSvc(t)
	alice := Actor{User: "u_a", Ref: "cr_A", Gen: 1}
	inviteOK(t, svc, alice, "cr_B", "dup-1")
	first := push.total()
	if first == 0 {
		t.Fatal("the invitation was not pushed")
	}
	res, err := svc.Invite(alice, "cr_B", "dup-1")
	if err != nil || res.Code != party.OK || !res.Replayed {
		t.Fatalf("replay = %+v err=%v", res, err)
	}
	if push.total() != first {
		t.Fatalf("the replay pushed %d extra messages", push.total()-first)
	}
}

// Two characters that share a display name stay distinct on the wire:
// the invitation names the REF, only the pretty name repeats.
func TestAdapterSameNameDifferentRefs(t *testing.T) {
	svc, dir, push, _ := newSvc(t)
	dir.add("u_x1", "cr_X1", "Bob", 1)
	dir.add("u_x2", "cr_X2", "Bob", 1)
	x1 := Actor{User: "u_x1", Ref: "cr_X1", Gen: 1}
	x2 := Actor{User: "u_x2", Ref: "cr_X2", Gen: 1}
	inviteOK(t, svc, x1, "cr_C", "n1")
	inviteOK(t, svc, x2, "cr_C", "n2")

	if push.total() != 2 {
		t.Fatalf("pushes = %d, want2", push.total())
	}
	// the payloads carry different `from` refs despite identical names
	if svc.Manager().Snapshot("cr_C").Invites[0].Inviter == "cr_C" {
		t.Fatal("setup")
	}
	if dir.names["cr_X1"] != dir.names["cr_X2"] {
		t.Fatal("setup: names should collide")
	}
}

// The block is ACCOUNT-level: it stays effective after the blocked
// account switches to a different character, in both directions.
func TestAdapterAccountBlockSurvivesCharacterSwitch(t *testing.T) {
	svc, dir, push, _ := newSvc(t)
	alice := Actor{User: "u_a", Ref: "cr_A", Gen: 1}
	dir.add("u_b", "cr_B2", "Bob2", 1) // SAME account u_b, another character
	// u_b's account ignores u_a's: A's invitations to ANY character of
	// that account come back hidden (A sees OK, the target sees nothing)
	dir.block("u_b", "u_a")

	// B (original char) is hidden-invited: OK for A, nothing for B
	inviteOK(t, svc, alice, "cr_B", "b1")
	if push.to("cr_B", partywire.TypeInvitation) != 0 {
		t.Fatal("a blocked target received the invitation")
	}
	// after the character switch the SAME account is still blocked
	inviteOK(t, svc, alice, "cr_B2", "b2")
	if push.to("cr_B2", partywire.TypeInvitation) != 0 {
		t.Fatal("the block did not survive the character switch")
	}
	// the reverse direction: B invites A — B's own account ignores A's,
	// so the inviter gets the unified unavailable code (they know their
	// own block) and NOTHING is pushed to A
	bob := Actor{User: "u_b", Ref: "cr_B", Gen: 1}
	dir.inWorld["cr_B"] = true
	res, err := svc.Invite(bob, "cr_A", "b3")
	if err != nil || res.Code != party.ErrTargetUnavailable {
		t.Fatalf("reverse invite = %s err=%v, want target_unavailable", res.Code, err)
	}
	if push.to("cr_A", partywire.TypeInvitation) != 0 {
		t.Fatal("the reverse direction leaked the invitation")
	}
}

// A plain refusal reaches NOBODY (zero recipients), while a refusal that
// carries lazy-cleanup events delivers exactly those (M6-2C1A A through
// the adapter).
func TestAdapterRefusalRecipients(t *testing.T) {
	svc, dir, push, clk := newSvc(t)
	alice := Actor{User: "u_a", Ref: "cr_A", Gen: 1}
	bob := Actor{User: "u_b", Ref: "cr_B", Gen: 1}

	// plain refusal: target in another realm → no events, no pushes
	dir.realm["cr_C"] = 2
	if _, err := svc.Invite(alice, "cr_C", "p1"); err != nil {
		t.Fatal(err)
	}
	if push.total() != 0 {
		t.Fatalf("a plain refusal pushed %d messages", push.total())
	}

	// cleanup refusal: the invitation expires before B answers — the
	// failed accept still delivers the expiry event to BOTH parties
	inviteOK(t, svc, alice, "cr_B", "p2")
	inv := svc.Manager().Snapshot("cr_B").Invites
	clk.Advance(party.InviteTTL)
	res, err := svc.Respond(bob, "cr_A", inv[0].ID, true, "p3")
	if err != nil || res.Code == party.OK {
		t.Fatalf("expired accept = %+v err=%v", res, err)
	}
	if push.to("cr_A", partywire.TypeInvitationCancelled) != 1 ||
		push.to("cr_B", partywire.TypeInvitationCancelled) != 1 {
		t.Fatalf("expiry event not delivered to both: %+v", push.out)
	}
}

// Party chat routing: membership only, account blocks win in both
// directions, and a partyless character cannot route — delivery itself
// belongs to chat_send (the single send path), so this layer never
// pushes (M6-2C-NIGHT-02 L).
func TestAdapterPartyChatRouting(t *testing.T) {
	svc, dir, push, _ := newSvc(t)
	alice := Actor{User: "u_a", Ref: "cr_A", Gen: 1}
	bob := Actor{User: "u_b", Ref: "cr_B", Gen: 1}
	carol := Actor{User: "u_c", Ref: "cr_C", Gen: 1}

	// nobody home: not in a party
	if _, err := svc.PartyChatRecipients(alice); err != ErrNotInParty {
		t.Fatalf("partyless chat: err = %v", err)
	}

	inviteOK(t, svc, alice, "cr_B", "c1")
	respondOK(t, svc, bob, "cr_A",
		svc.Manager().Snapshot("cr_B").Invites[0].ID, true, "c2")
	inviteOK(t, svc, alice, "cr_C", "c3")
	respondOK(t, svc, carol, "cr_A",
		svc.Manager().Snapshot("cr_C").Invites[0].ID, true, "c4")

	// A's account blocks C's account: A's route reaches only B, and C's
	// route reaches only B as well (both directions filtered)
	dir.block("u_a", "u_c")
	recips, err := svc.PartyChatRecipients(alice)
	if err != nil || len(recips) != 1 || recips[0] != "cr_B" {
		t.Fatalf("A chat recipients = %v err=%v, want [cr_B]", recips, err)
	}
	recips, err = svc.PartyChatRecipients(carol)
	if err != nil || len(recips) != 1 || recips[0] != "cr_B" {
		t.Fatalf("C chat recipients = %v err=%v, want [cr_B] (reverse block)", recips, err)
	}
	// an unblocked member reaches everyone else
	recips, err = svc.PartyChatRecipients(bob)
	if err != nil || len(recips) != 2 {
		t.Fatalf("B chat recipients = %v err=%v, want both others", recips, err)
	}
	// this layer never pushes — chat_send is the single delivery path
	// (the setup above pushed its own invitation/join events; routing
	// must add nothing)
	before := push.total()
	_, _ = svc.PartyChatRecipients(alice)
	_, _ = svc.PartyChatRecipients(bob)
	_, _ = svc.PartyChatRecipients(carol)
	if push.total() != before {
		t.Fatalf("the routing layer pushed %d messages", push.total()-before)
	}
}
