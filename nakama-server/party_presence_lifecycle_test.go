package main

// M6-2C-03 §2.2: the offline lifecycle end to end over the REAL
// presence paths — a full-roster removal drives the same offline as a
// TTL expiry, the arrival of a report restores a seat without a
// chat_bind, grace is measured on the injected party clock (299/300 s
// boundaries), the captain's seat succession survives a departure, a
// party switch across two departure rounds is never dedup-blocked, a
// replay of an old round never moves a newer round's deadline, a late
// old callback after a zone switch never offlines a re-entered player,
// and a chat-WS-only disconnect (game presence intact) keeps the seat.

import (
	"context"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-project-template/internal/party"
)

// registerPresenceHooks installs both presence consumers for one test
// and restores the previous ones (package vars are process-wide).
func registerPresenceHooks(t *testing.T, f *shareFixture) {
	t.Helper()
	prevExpiry := chatPresenceExpiredHook
	prevArrival := chatPresenceArrivalHook
	SetChatPresenceExpiredHook(newPresenceExpiryHook(f.svc, f.sessions))
	SetChatPresenceArrivalHook(newPresenceArrivalHook(f.svc, f.sessions))
	t.Cleanup(func() {
		SetChatPresenceExpiredHook(prevExpiry)
		SetChatPresenceArrivalHook(prevArrival)
	})
}

// bobSeat is Bob's seat inside the fixture's {alice, bob} party.
func bobSeat(t *testing.T, f *shareFixture) (inParty, online bool) {
	t.Helper()
	snap := f.svc.Manager().Snapshot(party.CharRef(f.bob.CharRef))
	if !snap.InParty {
		return false, false
	}
	for _, m := range snap.Party.Members {
		if m.CharRef == party.CharRef(f.bob.CharRef) {
			return true, m.Online
		}
	}
	return true, false
}

// A full-roster removal is a REAL departure: offlined immediately,
// surviving until exactly the grace deadline and cleaned at it.
func TestPresenceRosterDepartureGraceBoundaries(t *testing.T) {
	f := newShareFixture(t)
	registerPresenceHooks(t, f)

	// Bob drops out of the zone's full roster (the T-stage notify path:
	// delete under the lock, notify outside it).
	if !upsertChatPresence("z1", "127.0.0.1:1",
		[]string{f.alice.CharRef}, time.Now().Unix(), 1, 2) {
		t.Fatal("roster update rejected")
	}
	if chatPresenceOf(f.bob.CharRef) != nil {
		t.Fatal("Bob is still in the presence table")
	}
	if in, online := bobSeat(t, f); !in || online {
		t.Fatalf("after departure: in=%t online=%t, want offlined but seated", in, online)
	}

	//299 s: inside the grace window the seat survives
	f.clk.Advance(299 * time.Second)
	f.svc.Sweep()
	if in, online := bobSeat(t, f); !in || online {
		t.Fatalf("at299s: in=%t online=%t, want an offlined but seated member", in, online)
	}

	// exactly the300 s deadline: the lapsed seat is cleaned
	f.clk.Advance(time.Second)
	f.svc.Sweep()
	if in, _ := bobSeat(t, f); in {
		t.Fatal("at300s the lapsed seat still holds the party")
	}
}

// The captain departs: the seat is swept at the deadline and the
// senior survivor inherits the captaincy (the party must NOT dissolve
// while two members remain).
func TestPresenceCaptainSuccessionAfterDeparture(t *testing.T) {
	f := newShareFixture(t)
	registerPresenceHooks(t, f)

	// a third member joins so the party survives its captain
	carol := makeChar(t, context.Background(), f.store, "u-carol", "char-carol", "Carol", 1)
	if !upsertChatPresence("z1", "127.0.0.1:1",
		[]string{f.alice.CharRef, f.bob.CharRef, carol.CharRef}, time.Now().Unix(), 1, 2) {
		t.Fatal("roster update rejected")
	}
	f.stream.members = append(f.stream.members,
		testPresence{uid: "u-carol", sid: "sock-carol", status: carol.CharRef})
	f.sessions.Bind("u-carol", party.CharRef(carol.CharRef), "sock-carol")
	mustRPC(t, f.partyRPCFixture, rpcIDPartyInvite, "u-alice", "sock-alice",
		`{"actor_ref":"`+f.alice.CharRef+`","target_ref":"`+carol.CharRef+`","request_id":"i-cap"}`)
	mustRPC(t, f.partyRPCFixture, rpcIDPartyRespond, "u-carol", "sock-carol",
		`{"actor_ref":"`+carol.CharRef+`","target_ref":"`+f.alice.CharRef+`","invite_id":"2","accept":true,"request_id":"r-cap"}`)

	snap := f.svc.Manager().Snapshot(party.CharRef(f.alice.CharRef))
	if !snap.InParty || snap.Party.Leader != party.CharRef(f.alice.CharRef) {
		t.Fatalf("setup: alice must lead the3-member party, got %+v", snap.Party)
	}

	// the captain leaves the zone roster
	if !upsertChatPresence("z1", "127.0.0.1:1",
		[]string{f.bob.CharRef, carol.CharRef}, time.Now().Unix(), 1, 3) {
		t.Fatal("roster update rejected")
	}
	capSnap := f.svc.Manager().Snapshot(party.CharRef(f.alice.CharRef))
	if !capSnap.InParty {
		t.Fatal("the captain's party vanished instead of offlining the seat")
	}
	for _, m := range capSnap.Party.Members {
		if m.CharRef == party.CharRef(f.alice.CharRef) && m.Online {
			t.Fatal("the departed captain is still marked online")
		}
	}

	// at the deadline the captain's seat is swept — succession, not dissolution
	f.clk.Advance(party.OfflineGrace + time.Second)
	f.svc.Sweep()
	after := f.svc.Manager().Snapshot(party.CharRef(f.bob.CharRef))
	if !after.InParty {
		t.Fatal("the party dissolved although two members remain")
	}
	if after.Party.Leader != party.CharRef(f.bob.CharRef) {
		t.Fatalf("leader=%s, want the senior survivor bob", after.Party.Leader)
	}
	if len(after.Party.Members) != 2 {
		t.Fatalf("members=%d, want2 (captain swept)", len(after.Party.Members))
	}
	for _, m := range after.Party.Members {
		if m.CharRef == party.CharRef(f.alice.CharRef) {
			t.Fatal("the departed captain still holds a seat")
		}
	}
}

// Two departure rounds across a party switch: the second round must
// execute (the old fixed request id made it a dedup conflict) and the
// cleanup applies to the seat in the CURRENT party.
func TestPresenceDepartureAcrossPartySwitch(t *testing.T) {
	f := newShareFixture(t)
	registerPresenceHooks(t, f)
	bob := party.CharRef(f.bob.CharRef)

	// round1: Bob departs → offlined inside {alice, bob}
	if !upsertChatPresence("z1", "127.0.0.1:1",
		[]string{f.alice.CharRef}, time.Now().Unix(), 1, 2) {
		t.Fatal("round1 roster update rejected")
	}
	if in, online := bobSeat(t, f); !in || online {
		t.Fatalf("round1: in=%t online=%t", in, online)
	}

	// reports resume: the arrival restores the seat WITHOUT a chat_bind
	// (same session generation — the arrival hook is the reconnect)
	if !upsertChatPresence("z1", "127.0.0.1:1",
		[]string{f.alice.CharRef, f.bob.CharRef}, time.Now().Unix(), 1, 3) {
		t.Fatal("round1 restore roster rejected")
	}
	if in, online := bobSeat(t, f); !in || !online {
		t.Fatalf("after arrival: in=%t online=%t, want an active seat", in, online)
	}

	// Bob switches parties: leaves {alice, bob} (it dissolves) and
	// forms ANOTHER party with Carol.
	if _, code, msg := f.call(t, rpcIDPartyLeave, "u-bob", "sock-bob",
		`{"actor_ref":"`+f.bob.CharRef+`","request_id":"sw-leave"}`); code != 0 {
		t.Fatalf("leave: %d %s", code, msg)
	}
	carol := makeChar(t, context.Background(), f.store, "u-carol", "char-carol", "Carol", 1)
	upsertChatPresence("z1", "127.0.0.1:1",
		[]string{f.alice.CharRef, f.bob.CharRef, carol.CharRef}, time.Now().Unix(), 1, 4)
	f.stream.members = append(f.stream.members,
		testPresence{uid: "u-carol", sid: "sock-carol", status: carol.CharRef})
	f.sessions.Bind("u-carol", party.CharRef(carol.CharRef), "sock-carol")
	mustRPC(t, f.partyRPCFixture, rpcIDPartyInvite, "u-bob", "sock-bob",
		`{"actor_ref":"`+f.bob.CharRef+`","target_ref":"`+carol.CharRef+`","request_id":"sw-inv"}`)
	mustRPC(t, f.partyRPCFixture, rpcIDPartyRespond, "u-carol", "sock-carol",
		`{"actor_ref":"`+carol.CharRef+`","target_ref":"`+f.bob.CharRef+`","invite_id":"2","accept":true,"request_id":"sw-acc"}`)
	next := f.svc.Manager().Snapshot(bob)
	if !next.InParty || next.Party.Leader != bob {
		t.Fatalf("switch setup: %+v", next.Party)
	}

	// round2 (later clock instant, SAME generation): Bob departs again
	f.clk.Advance(5 * time.Second)
	if !upsertChatPresence("z1", "127.0.0.1:1",
		[]string{f.alice.CharRef, carol.CharRef}, time.Now().Unix(), 1, 5) {
		t.Fatal("round2 roster update rejected")
	}
	if in, online := bobSeat2(t, f, bob); !in || online {
		t.Fatalf("round2: in=%t online=%t — the second departure must execute", in, online)
	}

	// the grace of round2 expires: the seat in the CURRENT party is
	// cleaned (the old party is long gone)
	f.clk.Advance(party.OfflineGrace + time.Second)
	f.svc.Sweep()
	if f.svc.Manager().Snapshot(bob).InParty {
		t.Fatal("round2's lapsed seat still holds the new party")
	}
	if f.svc.Manager().Snapshot(party.CharRef(carol.CharRef)).InParty {
		t.Fatal("the new party should dissolve with its last seat swept")
	}
}

// bobSeat2 is bobSeat for an arbitrary party membership check.
func bobSeat2(t *testing.T, f *shareFixture, bob party.CharRef) (inParty, online bool) {
	t.Helper()
	snap := f.svc.Manager().Snapshot(bob)
	if !snap.InParty {
		return false, false
	}
	for _, m := range snap.Party.Members {
		if m.CharRef == bob {
			return true, m.Online
		}
	}
	return true, false
}

// Same generation, two disconnect rounds: both must offline, and a
// REPLAY of the first round's notification (the clock wound back to its
// instant — the idempotency table still holds it) must not move the
// second round's deadline.
func TestPresenceSameGenRepeatDisconnectDeadline(t *testing.T) {
	f := newShareFixture(t)
	registerPresenceHooks(t, f)
	bob := f.bob.CharRef
	gen := f.sessions.Gen(party.CharRef(bob))

	// round1 at T0
	if !upsertChatPresence("z1", "127.0.0.1:1",
		[]string{f.alice.CharRef}, time.Now().Unix(), 1, 2) {
		t.Fatal("round1 rejected")
	}
	if in, online := bobSeat(t, f); !in || online {
		t.Fatalf("round1: in=%t online=%t", in, online)
	}

	// arrival restores the seat WITHOUT a rebind: same generation
	if !upsertChatPresence("z1", "127.0.0.1:1",
		[]string{f.alice.CharRef, f.bob.CharRef}, time.Now().Unix(), 1, 3) {
		t.Fatal("restore rejected")
	}
	if got := f.sessions.Gen(party.CharRef(bob)); got != gen {
		t.Fatalf("generation moved %d → %d without a bind", gen, got)
	}
	if in, online := bobSeat(t, f); !in || !online {
		t.Fatalf("after arrival: in=%t online=%t", in, online)
	}

	// round2 at T0+5 (same generation — must NOT be a dedup conflict)
	f.clk.Advance(5 * time.Second)
	if !upsertChatPresence("z1", "127.0.0.1:1",
		[]string{f.alice.CharRef}, time.Now().Unix(), 1, 4) {
		t.Fatal("round2 rejected")
	}
	if in, online := bobSeat(t, f); !in || online {
		t.Fatalf("round2: in=%t online=%t — same-gen repeat must execute", in, online)
	}

	// REPLAY of round1: wind the clock back to T0 and deliver the
	// notification again — the idempotency table serves the original
	// result and changes NOTHING of round2's state.
	t0 := f.clk.Now().Add(-5 * time.Second)
	_ = t0
	f.clk.Advance(-5 * time.Second) // back to T0
	newPresenceExpiryHook(f.svc, f.sessions)([]string{string(bob)})
	if in, online := bobSeat(t, f); !in || online {
		t.Fatalf("after round1 replay: in=%t online=%t — the replay must not revive the seat", in, online)
	}

	// round1's deadline (T0+300) passes; round2's (T0+305) still holds
	f.clk.Advance(301 * time.Second) // now T0+301
	f.svc.Sweep()
	if in, _ := bobSeat(t, f); !in {
		t.Fatal("round1's deadline removed round2's seat — the replay moved the deadline")
	}
	// round2's own deadline (T0+305) expires → cleaned
	f.clk.Advance(5 * time.Second) // T0+306
	f.svc.Sweep()
	if in, _ := bobSeat(t, f); in {
		t.Fatal("round2's lapsed seat was never cleaned")
	}
}

// A departure callback that arrives AFTER the character already switched
// zones must be skipped by the live-table re-check: a normal zone
// switch is never kicked or greyed by a late old-zone notification.
func TestPresenceLateDepartureCallbackAfterZoneSwitch(t *testing.T) {
	f := newShareFixture(t)
	registerPresenceHooks(t, f)
	bob := f.bob.CharRef

	// Bob genuinely left z1 (the notify path offlines him)
	if !upsertChatPresence("z1", "127.0.0.1:1",
		[]string{f.alice.CharRef}, time.Now().Unix(), 1, 2) {
		t.Fatal("z1 roster update rejected")
	}
	if in, online := bobSeat(t, f); !in || online {
		t.Fatalf("z1 departure: in=%t online=%t", in, online)
	}

	// …and reappeared on z2 (authorized takeover) before the old
	// callback could run — the arrival hook already restored the seat
	markChatCharAuth(bob, "z2")
	if !upsertChatPresence("z2", "127.0.0.1:2",
		[]string{bob}, time.Now().Unix(), 1, 1) || chatPresenceOf(bob).ZoneID != "z2" {
		t.Fatal("z2 takeover failed")
	}
	if in, online := bobSeat(t, f); !in || !online {
		t.Fatalf("after switch: in=%t online=%t, want an active seat", in, online)
	}

	// the OLD z1 departure callback arrives late: the live table says
	// Bob is present on z2 → skip, never offline
	newPresenceExpiryHook(f.svc, f.sessions)([]string{string(bob)})
	if in, online := bobSeat(t, f); !in || !online {
		t.Fatalf("late old callback offlined the seat: in=%t online=%t", in, online)
	}
}

// A brief report gap (the TTL sweeper dropped the record) self-heals:
// when reports resume the arrival restores the seat — no chat_bind, no
// grey player while they are actually in the world.
func TestPresenceBriefGapSelfHeals(t *testing.T) {
	f := newShareFixture(t)
	registerPresenceHooks(t, f)
	bob := f.bob.CharRef

	// the sweeper's view: the record aged out during a report gap
	dropChatPresence(string(bob))
	newPresenceExpiryHook(f.svc, f.sessions)([]string{string(bob)})
	if in, online := bobSeat(t, f); !in || online {
		t.Fatalf("gap expiry: in=%t online=%t", in, online)
	}

	// reports resume → arrival → active again, WITHOUT a chat_bind
	if !upsertChatPresence("z1", "127.0.0.1:1",
		[]string{f.alice.CharRef, f.bob.CharRef}, time.Now().Unix(), 1, 2) {
		t.Fatal("recovery roster rejected")
	}
	if in, online := bobSeat(t, f); !in || !online {
		t.Fatalf("after resumed reports: in=%t online=%t, want self-healed", in, online)
	}
}

// Only the chat WebSocket died while the game presence stays: no
// lifecycle event may fire — the seat remains active through any
// (stale) expiry notification and a sweep.
func TestPresenceChatWSSonlyDisconnectKeepsSeat(t *testing.T) {
	f := newShareFixture(t)
	registerPresenceHooks(t, f)

	f.clk.Advance(party.OfflineGrace * 2)
	// a stale collection delivers Bob's ref although his presence is fresh
	newPresenceExpiryHook(f.svc, f.sessions)([]string{f.bob.CharRef})
	f.svc.Sweep()

	if in, online := bobSeat(t, f); !in || !online {
		t.Fatalf("chat-WS-only disconnect: in=%t online=%t, want the seat kept", in, online)
	}
}
