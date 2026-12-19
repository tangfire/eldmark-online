package main

// The offline end-to-end journey (M6-2C.1e): ONE fixed-clock simulation
// through the real party core, the partyapp adapter, the partywire
// protocol, the existing quest functions and the existing settlement
// path over fakeStore — the kill step consumes the shared golden vector
// the zone computed (testdata/kill_rewards_v1.json), which is the
// module boundary this scenario is allowed to cross.
//
// This is an OFFLINE SIMULATION: no sockets, no Nakama runtime, no Godot.
// It records every step chronologically (roster, pushes, reward state)
// and asserts the whole journey; it must never be presented as a live
// multiplayer test.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partyapp"
	"github.com/heroiclabs/nakama-project-template/internal/partywire"
)

type e2eClock struct{ t time.Time }

func (c *e2eClock) Now() time.Time          { return c.t }
func (c *e2eClock) Advance(d time.Duration) { c.t = c.t.Add(d) }
func (c *e2eClock) Unix() int64             { return c.t.Unix() }

// e2eDir: the scriptable directory (account-level blocks, generations).
type e2eDir struct {
	owner   map[party.CharRef]string
	inWorld map[party.CharRef]bool
	gen     map[party.CharRef]uint64
	zone    map[party.CharRef]string
	realm   map[party.CharRef]int
	names   map[party.CharRef]string
	blocks  map[[2]string]bool
}

func newE2EDir() *e2eDir {
	return &e2eDir{
		owner: map[party.CharRef]string{}, inWorld: map[party.CharRef]bool{},
		gen: map[party.CharRef]uint64{}, zone: map[party.CharRef]string{},
		realm: map[party.CharRef]int{}, names: map[party.CharRef]string{},
		blocks: map[[2]string]bool{},
	}
}

func (d *e2eDir) add(user string, ref party.CharRef, name string) {
	d.owner[ref] = user
	d.inWorld[ref] = true
	d.gen[ref] = 1
	d.zone[ref] = "inst-a"
	d.realm[ref] = 1
	d.names[ref] = name
}
func (d *e2eDir) Owned(user string, ref party.CharRef) bool {
	return d.owner[ref] == user
}
func (d *e2eDir) InWorld(ref party.CharRef) (bool, error) { return d.inWorld[ref], nil }
func (d *e2eDir) SessionGen(ref party.CharRef) uint64     { return d.gen[ref] }
func (d *e2eDir) Zone(ref party.CharRef) string           { return d.zone[ref] }
func (d *e2eDir) Realm(ref party.CharRef) (int, bool, error) {
	r, ok := d.realm[ref]
	return r, ok, nil
}
func (d *e2eDir) Blocks(a, b party.CharRef) (bool, error) {
	aa, aok := d.owner[a]
	bb, bok := d.owner[b]
	return aok && bok && d.blocks[[2]string{aa, bb}], nil
}
func (d *e2eDir) Name(ref party.CharRef) string { return d.names[ref] }

type e2ePush struct {
	log []string // "type→recip,recip"
}

func (p *e2ePush) Send(recips []party.CharRef, payload []byte) {
	env, err := partywire.DecodeEnvelope(payload)
	typ := "?"
	if err == nil {
		typ = env.Type
	}
	names := make([]string, 0, len(recips))
	for _, r := range recips {
		names = append(names, string(r))
	}
	p.log = append(p.log, typ+"→"+strings.Join(names, ","))
}

func (p *e2ePush) countTo(ref party.CharRef, typ string) int {
	n := 0
	for _, e := range p.log {
		if strings.HasPrefix(e, typ+"→") && strings.Contains(strings.SplitN(e, "→", 2)[1], string(ref)) {
			n++
		}
	}
	return n
}

func rosterOf(t *testing.T, svc *partyapp.Service, ref party.CharRef) string {
	t.Helper()
	snap := svc.Manager().Snapshot(ref)
	if !snap.InParty {
		return "-"
	}
	parts := make([]string, 0, len(snap.Party.Members))
	for _, m := range snap.Party.Members {
		p := string(m.CharRef)
		if !m.Online {
			p += "(off)"
		}
		parts = append(parts, p)
	}
	lead := string(snap.Party.Leader)
	return strings.Join(parts, "/") + " lead=" + lead + " rev=" +
		partywire.U64(snap.Party.Revision)
}

// TestOfflinePartyJourney is the full fixed-clock simulation:
// A invites B → B accepts → A invites C → transfer to B → B switches
// zone (stays a member) → status frames out of order → B disconnects and
// reconnects at299 s → the party kills an NPC (golden vector: rewards +
// quest progress + replay) → A leaves and the party dissolves. The300 s
// expiry branch runs as its own sub-test.
func TestOfflinePartyJourney(t *testing.T) {
	ctx := context.Background()
	clk := &e2eClock{t: time.Unix(1700000000, 0)}
	mgr := party.NewManager(clk)
	dir := newE2EDir()
	dir.add("u_gold_alice", "cr_alice", "Alice") // identities of the golden vector
	dir.add("u_gold_bob", "cr_bob", "Bob")
	dir.add("u_carol", "cr_carol", "Carol")
	push := &e2ePush{}
	svc := partyapp.NewService(mgr, dir, push, clk)

	alice := partyapp.Actor{User: "u_gold_alice", Ref: "cr_alice", Gen: 1}
	bob := partyapp.Actor{User: "u_gold_bob", Ref: "cr_bob", Gen: 1}
	carol := partyapp.Actor{User: "u_carol", Ref: "cr_carol", Gen: 1}

	var journey []string
	journey = append(journey, "== offline party journey (fixed clock, no sockets) ==")

	//1. A invites B
	res, err := svc.Invite(alice, "cr_bob", "j-invite-bob")
	if err != nil || res.Code != party.OK {
		t.Fatalf("invite B: %s %v", res.Code, err)
	}
	if push.countTo("cr_bob", partywire.TypeInvitation) != 1 {
		t.Fatalf("bob did not get the invitation: %v", push.log)
	}
	journey = append(journey, "t+0 A invites B | "+push.log[len(push.log)-1])

	//2. B accepts
	invID := mgr.Snapshot("cr_bob").Invites[0].ID
	res, err = svc.Respond(bob, "cr_alice", invID, true, "j-accept-bob")
	if err != nil || res.Code != party.OK {
		t.Fatalf("accept: %s %v", res.Code, err)
	}
	if push.countTo("cr_alice", partywire.TypeMemberJoined) != 1 ||
		push.countTo("cr_bob", partywire.TypeMemberJoined) != 1 {
		t.Fatalf("join pushes: %v", push.log)
	}
	journey = append(journey, "t+1 B accepts | roster="+rosterOf(t, svc, "cr_alice"))

	//3. A invites C (C never answers in this journey)
	if res, err = svc.Invite(alice, "cr_carol", "j-invite-carol"); err != nil || res.Code != party.OK {
		t.Fatalf("invite C: %s %v", res.Code, err)
	}
	journey = append(journey, "t+2 A invites C | pending="+
		partywire.U64(uint64(len(mgr.Snapshot("cr_carol").Invites))))
	// C holds an invitation but NO membership: she cannot use the party
	// channel and her invite is not a roster entry
	if _, err := svc.PartyChat(carol, "anyone?"); err != partyapp.ErrNotInParty {
		t.Fatalf("invited-but-not-joined chat: err = %v, want ErrNotInParty", err)
	}

	//4. transfer the captaincy to B
	pid := mgr.Snapshot("cr_alice").Party.ID
	if res, err = svc.TransferLeader(alice, "cr_bob", pid, "j-transfer"); err != nil || res.Code != party.OK {
		t.Fatalf("transfer: %s %v", res.Code, err)
	}
	if mgr.Snapshot("cr_alice").Party.Leader != "cr_bob" {
		t.Fatal("bob is not the captain")
	}
	journey = append(journey, "t+3 A transfers to B | "+rosterOf(t, svc, "cr_alice"))

	//5. B switches zone: membership untouched, his status frames move to
	// the new instance and are marked stale until he returns
	if res, err = svc.ZoneSwitch(bob); err != nil || res.Code != party.OK {
		t.Fatalf("zone switch: %s %v", res.Code, err)
	}
	dir.zone["cr_bob"] = "inst-b"
	if !mgr.Snapshot("cr_bob").InParty {
		t.Fatal("the zone switch removed B")
	}
	journey = append(journey, "t+4 B zone-switches to inst-b | still member, status stale")

	//6. status frames, deliberately out of order (receiver reference);
	// the receiver first gets the roster (a status for an unknown party
	// requests a snapshot instead of being applied blind)
	rcv := partywire.NewReceiver()
	snapA := mgr.Snapshot("cr_alice")
	rosterWire, _ := partywire.Marshal(partywire.Roster(pid, snapA.Party.Revision,
		snapA.Party.Leader, snapA.Party.Members,
		map[party.CharRef]string{"cr_alice": "Alice", "cr_bob": "Bob"}))
	if out, _ := rcv.Apply(rosterWire); out != partywire.Applied {
		t.Fatalf("roster into the receiver = %v", out)
	}
	frame := func(seq uint64, zone string, stale bool) partywire.Outcome {
		wire, _ := partywire.Marshal(partywire.PartyStatus{
			Type: partywire.TypeStatus, PartyID: partywire.U64(uint64(pid)), Seq: partywire.U64(seq),
			Members: []partywire.StatusMember{
				{Ref: "cr_alice", HealthQ: 255, Zone: "inst-a", Online: true},
				{Ref: "cr_bob", HealthQ: 180, Zone: zone, Online: true, Stale: stale},
			},
		})
		out, _ := rcv.Apply(wire)
		return out
	}
	if got := frame(7, "inst-b", true); got != partywire.Applied {
		t.Fatalf("frame7 = %v", got)
	}
	if got := frame(5, "inst-a", false); got != partywire.Dropped {
		t.Fatalf("stale frame5 = %v, want dropped", got)
	}
	journey = append(journey, "t+5 status sync: seq7 applied, seq5 (out of order) dropped")

	//7. B disconnects for real and reconnects at299 s (grace keeps him)
	dir.inWorld["cr_bob"] = false
	if res, err = svc.Offline(bob, "j-offline"); err != nil || res.Code != party.OK {
		t.Fatalf("offline: %s %v", res.Code, err)
	}
	clk.Advance(299 * time.Second)
	dir.inWorld["cr_bob"] = true
	bob2 := partyapp.Actor{User: "u_gold_bob", Ref: "cr_bob", Gen: 2}
	dir.gen["cr_bob"] = 2
	if res, err = svc.Reconnect(bob2, "j-reconnect"); err != nil || res.Code != party.OK {
		t.Fatalf("reconnect at299s: %s %v", res.Code, err)
	}
	if !mgr.Snapshot("cr_bob").InParty || !mgr.Snapshot("cr_bob").Party.Members[1].Online {
		t.Fatal("B lost his seat during the grace")
	}
	journey = append(journey, "t+303 B offline299s then reconnects | "+rosterOf(t, svc, "cr_alice"))

	//8. the joint NPC kill: consume the shared golden vector (the zone
	// computed eligibility; here Nakama settles it through the EXISTING
	// functions) — rewards, quest progress, replay
	vec := loadKillVector(t)
	store := newFakeStore()
	for _, m := range vec.Members {
		if _, err := readCharacter(ctx, store, m.UserID, m.CharacterID, true); err != nil {
			t.Fatal(err)
		}
	}
	rewardState := func() string {
		parts := make([]string, 0, len(vec.Members))
		for _, m := range vec.Members {
			st, err := readCharacter(ctx, store, m.UserID, m.CharacterID, false)
			if err != nil {
				t.Fatal(err)
			}
			parts = append(parts, m.CharacterID+":xp="+
				partywire.U64(uint64(st.XP))+"/gold="+partywire.U64(uint64(st.Gold)))
		}
		return strings.Join(parts, " ")
	}
	for _, g := range vec.Grants {
		if ok, err := settleOne(ctx, store, g); err != nil || !ok {
			t.Fatalf("settle %s: ok=%v err=%v", g.GrantID, ok, err)
		}
	}
	journey = append(journey, "t+304 kill settled (golden vector) | "+rewardState())

	// quest progress: both recipients hold the daily, the kill advances
	// each exactly once, the replay advances nobody
	def, _ := questDef("daily_patrol")
	for _, m := range vec.Members {
		if _, err := mutateCharacter(ctx, store, m.UserID, m.CharacterID, false,
			func(s *CharacterState) error {
				s.Quests.resetExpiredDaily(clk.Unix())
				return s.Quests.Accept(def, clk.Unix())
			}); err != nil {
			t.Fatal(err)
		}
	}
	applyKillEvent := func() int {
		advanced := 0
		for _, sub := range vec.Event.Participants {
			_, err := mutateCharacter(ctx, store, sub.UserID, sub.CharacterID, false,
				func(s *CharacterState) error {
					var ch []QuestAdvance
					if s.Quests.ApplyEvent(vec.Event.EventID, vec.Event.Type,
						vec.Event.Target, clk.Unix(), &ch) {
						advanced += len(ch)
					}
					return nil
				})
			if err != nil {
				t.Fatal(err)
			}
		}
		return advanced
	}
	if got := applyKillEvent(); got != len(vec.Event.Participants) {
		t.Fatalf("first delivery advanced %d objectives, want %d", got, len(vec.Event.Participants))
	}
	if got := applyKillEvent(); got != 0 {
		t.Fatalf("replay advanced %d objectives, want0", got)
	}
	// reward replay: every grant is a duplicate, totals unchanged
	for _, g := range vec.Grants {
		if ok, err := settleOne(ctx, store, g); err != nil || ok {
			t.Fatalf("reward replay applied=%v err=%v, want duplicate", ok, err)
		}
	}
	journey = append(journey, "t+305 quest progress1/2 each, replay adds nothing | "+rewardState())
	// Carol was never eligible: no reward line exists for her at all
	for _, m := range vec.Members {
		if m.CharRef == "cr_carol" {
			t.Fatal("carol must not be a recipient of this kill")
		}
	}

	//9. A leaves: with B alone the party dissolves, and A's pending
	// invitation to C dies with the membership
	if res, err = svc.Leave(alice, pid, "j-leave"); err != nil || res.Code != party.OK {
		t.Fatalf("leave: %s %v", res.Code, err)
	}
	if mgr.Snapshot("cr_alice").InParty || mgr.Snapshot("cr_bob").InParty {
		t.Fatal("the party survived with one member")
	}
	if push.countTo("cr_carol", partywire.TypeInvitationCancelled) != 1 {
		t.Fatalf("carol's invitation was not cancelled: %v", push.log)
	}
	journey = append(journey, "t+306 A leaves → party dissolves, C's invite cancelled | final=-")

	for _, line := range journey {
		t.Log(line)
	}
}

// The300 s branch: a seat that never reconnects is swept as a departure
// and the two-member party dissolves with exactly one removal.
func TestOfflineJourneyExpiryBranch(t *testing.T) {
	clk := &e2eClock{t: time.Unix(1700000000, 0)}
	mgr := party.NewManager(clk)
	dir := newE2EDir()
	dir.add("u_gold_alice", "cr_alice", "Alice")
	dir.add("u_gold_bob", "cr_bob", "Bob")
	push := &e2ePush{}
	svc := partyapp.NewService(mgr, dir, push, clk)
	alice := partyapp.Actor{User: "u_gold_alice", Ref: "cr_alice", Gen: 1}
	bob := partyapp.Actor{User: "u_gold_bob", Ref: "cr_bob", Gen: 1}

	if _, err := svc.Invite(alice, "cr_bob", "x1"); err != nil {
		t.Fatal(err)
	}
	inv := mgr.Snapshot("cr_bob").Invites[0].ID
	if _, err := svc.Respond(bob, "cr_alice", inv, true, "x2"); err != nil {
		t.Fatal(err)
	}
	dir.inWorld["cr_bob"] = false
	if _, err := svc.Offline(bob, "x3"); err != nil {
		t.Fatal(err)
	}
	clk.Advance(300 * time.Second)
	evs := mgr.Expire()
	if countEventKinds(evs, party.EventMemberLeft) != 1 ||
		countEventKinds(evs, party.EventPartyDisbanded) != 1 {
		t.Fatalf("expiry events = %+v, want one removal and one dissolution", evs)
	}
	if mgr.Snapshot("cr_bob").InParty || mgr.Snapshot("cr_alice").InParty {
		t.Fatal("the lapsed seat still holds the party together")
	}
	t.Logf("expiry branch: %d events, both partyless", len(evs))
}

func countEventKinds(evs []party.Event, kind party.EventKind) int {
	n := 0
	for _, ev := range evs {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}
