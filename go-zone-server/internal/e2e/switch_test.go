package e2e

// M6-1 dual-zone handoff over real UDP: two zone instances (vado_gris_a /
// vado_gris_b) on different ports, a client moving A → B with the required
// order (AUTH B → WELCOME/SPAWN → LEAVE A), plus the failure matrix:
// old-ticket replay, duplicate switch, target full, old zone dying after
// the switch. Capacity/tick state of both zones is recorded via /status-
// equivalent metrics snapshots at the end of each test.

import (
	"testing"
	"time"

	"github.com/tangfire/tickfire/protocol"
)

// joinAt joins a fixture expecting a specific zone id in the WELCOME
// (chain_test's join pins "vado_gris").
func joinAt(t *testing.T, fx *zoneFixture, zoneID, characterID, name string) (*bot, protocol.Welcome, protocol.Snapshot, uint16) {
	t.Helper()
	b := newBot(t, fx.addr)
	exp := time.Now().Add(30 * time.Second).Unix()
	if err := b.auth(ticket(t, characterID, name, zoneID, exp)); err != nil {
		t.Fatal(err)
	}
	w, err := b.waitWelcome(2 * time.Second)
	if err != nil {
		t.Fatalf("%s welcome: %v", name, err)
	}
	if w.ZoneID != zoneID || w.SimVersion != protocol.SimVersion {
		t.Fatalf("%s welcome fields wrong: %+v", name, w)
	}
	if err := b.ready(); err != nil {
		t.Fatal(err)
	}
	spawn, err := b.waitSpawnNamed(name, 2*time.Second)
	if err != nil {
		t.Fatalf("%s spawn: %v", name, err)
	}
	snap, err := b.waitSnapshotAfter(0, 2*time.Second)
	if err != nil {
		t.Fatalf("%s snapshot: %v", name, err)
	}
	return b, w, snap, spawn.Target
}

// zoneStatus records the observability snapshot requirement8 asks for:
// tick, sessions and capacity of one zone.
func zoneStatus(fx *zoneFixture) (tick uint32, sessions, max int) {
	rep := fx.metrics.Snapshot(time.Second / 60)
	return fx.actor.CurrentTick(), rep.Sessions, 64
}

// TestZoneSwitchHandoff is the happy path: join A (with an observer that
// watches the LEAVE), AUTH B with a fresh one-time ticket, spawn there,
// then LEAVE A — the observer must see the DESPAWN and A's session count
// must drop while B keeps serving.
func TestZoneSwitchHandoff(t *testing.T) {
	zoneA := startZoneID(t, "vado_gris_a")
	zoneB := startZoneID(t, "vado_gris_b")

	// Observer stays on A for the whole test.
	obs, _, _, _ := joinAt(t, zoneA, "vado_gris_a", "obs-1", "Observer")

	// The switcher joins A first (same character id as on B later).
	atk, _, snapA, atkNet := joinAt(t, zoneA, "vado_gris_a", "atk-1", "Switcher")
	if snapA.Own.X != 0 {
		t.Fatalf("spawn x on A = %f", snapA.Own.X)
	}

	// One-time ticket for B (what join_zone would have issued).
	ticketB := ticket(t, "atk-1", "Switcher", "vado_gris_b", time.Now().Add(30*time.Second).Unix())
	b2 := newBot(t, zoneB.addr)
	if err := b2.auth(ticketB); err != nil {
		t.Fatal(err)
	}
	w, err := b2.waitWelcome(2 * time.Second)
	if err != nil {
		t.Fatalf("welcome on B: %v", err)
	}
	if w.ZoneID != "vado_gris_b" {
		t.Fatalf("welcome zone = %q want vado_gris_b", w.ZoneID)
	}
	if err := b2.ready(); err != nil {
		t.Fatal(err)
	}
	if _, err := b2.waitSpawnNamed("Switcher", 2*time.Second); err != nil {
		t.Fatalf("spawn on B: %v", err)
	}
	if _, err := b2.waitSnapshotAfter(0, 2*time.Second); err != nil {
		t.Fatalf("snapshot on B: %v", err)
	}

	// NEW session is up → now LEAVE the old zone (requirement4's order).
	if err := atk.leave(); err != nil {
		t.Fatal(err)
	}
	// The observer on A must see the DESPAWN (the old zone released the
	// entity: no duplicate character across zones after the handoff).
	if _, err := obs.waitEvent(protocol.EventDespawn, atkNet, 3*time.Second); err != nil {
		t.Fatalf("observer never saw the switcher's despawn: %v", err)
	}
	// The switcher keeps working on B: input → snapshot.
	if err := b2.inputBatch(uint32(snapA.ServerTick)+8, []protocol.Input{
		{Tick: uint32(snapA.ServerTick) + 8, MoveY: 1},
	}); err != nil {
		t.Fatalf("input on B: %v", err)
	}
	if _, err := b2.waitSnapshotAfter(1, 2*time.Second); err != nil {
		t.Fatalf("no snapshot after input on B: %v", err)
	}

	tickA, sessA, maxA := zoneStatus(zoneA)
	tickB, sessB, maxB := zoneStatus(zoneB)
	t.Logf("zone_a tick=%d sessions=%d/%d  zone_b tick=%d sessions=%d/%d",
		tickA, sessA, maxA, tickB, sessB, maxB)
	if sessA != 1 {
		t.Fatalf("zone A sessions after LEAVE = %d, want 1 (observer)", sessA)
	}
	if sessB != 1 {
		t.Fatalf("zone B sessions = %d, want 1", sessB)
	}
	if tickA == 0 || tickB == 0 {
		t.Fatalf("both zones must be ticking: a=%d b=%d", tickA, tickB)
	}

	// Duplicate switch: the same character connects to B again with a fresh
	// ticket → the old B session is evicted, never two entities.
	ticketB2 := ticket(t, "atk-1", "Switcher", "vado_gris_b", time.Now().Add(30*time.Second).Unix())
	b3 := newBot(t, zoneB.addr)
	if err := b3.auth(ticketB2); err != nil {
		t.Fatal(err)
	}
	if _, err := b3.waitWelcome(2 * time.Second); err != nil {
		t.Fatalf("duplicate switch welcome: %v", err)
	}
	if err := b3.ready(); err != nil {
		t.Fatal(err)
	}
	if _, err := b3.waitSpawnNamed("Switcher", 2*time.Second); err != nil {
		t.Fatalf("duplicate switch spawn: %v", err)
	}
	// Give the eviction a moment, then B must report exactly one session.
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, sess, _ := zoneStatus(zoneB)
		if sess == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("zone B sessions after duplicate switch = %d, want 1", sess)
		}
		time.Sleep(50 * time.Millisecond)
	}
	b3.close()
	b2.close()
	atk.close()
	obs.close()
}

// TestZoneSwitchTicketReplayAndWrongZone: the one-time ticket dies with its
// first use, and a ticket minted for A is worthless on B (and vice versa).
func TestZoneSwitchTicketReplayAndWrongZone(t *testing.T) {
	zoneA := startZoneID(t, "vado_gris_a")
	zoneB := startZoneID(t, "vado_gris_b")

	// A ticket for A used on A: first use succeeds.
	ticketA := ticket(t, "r1", "Replayer", "vado_gris_a", time.Now().Add(30*time.Second).Unix())
	first := newBot(t, zoneA.addr)
	if err := first.auth(ticketA); err != nil {
		t.Fatal(err)
	}
	if _, err := first.waitWelcome(2 * time.Second); err != nil {
		t.Fatalf("first use: %v", err)
	}
	// Replay of the SAME ticket from another socket → rejected (nonce).
	replay := newBot(t, zoneA.addr)
	if err := replay.auth(ticketA); err != nil {
		t.Fatal(err)
	}
	rej, err := replay.waitReject(2 * time.Second)
	if err != nil {
		t.Fatalf("replayed ticket was accepted: %v", err)
	}
	t.Logf("replay rejected with code=%d reason=%s", rej.Code, rej.Reason)

	// A ticket minted for A presented to B → wrong zone.
	wrongZone := newBot(t, zoneB.addr)
	if err := wrongZone.auth(ticketA); err != nil {
		t.Fatal(err)
	}
	if _, err := wrongZone.waitReject(2 * time.Second); err != nil {
		t.Fatalf("wrong-zone ticket accepted by B: %v", err)
	}
	first.close()
	replay.close()
	wrongZone.close()
}

// TestZoneSwitchTargetFull: the target zone refuses once it is at its
// session cap — the client gets a REJECT, not a half-open session.
func TestZoneSwitchTargetFull(t *testing.T) {
	full := startZoneNamed(t, "vado_gris_full", nil, 1)

	// Occupy the only slot.
	seat := newBot(t, full.addr)
	if err := seat.auth(ticket(t, "seat", "Seat", "vado_gris_full", time.Now().Add(30*time.Second).Unix())); err != nil {
		t.Fatal(err)
	}
	if _, err := seat.waitWelcome(2 * time.Second); err != nil {
		t.Fatalf("seating the first client: %v", err)
	}

	// Second client tries to switch in → REJECT full.
	late := newBot(t, full.addr)
	if err := late.auth(ticket(t, "late", "Late", "vado_gris_full", time.Now().Add(30*time.Second).Unix())); err != nil {
		t.Fatal(err)
	}
	rej, err := late.waitReject(2 * time.Second)
	if err != nil {
		t.Fatalf("full zone accepted a second client: %v", err)
	}
	t.Logf("full-zone reject code=%d reason=%s", rej.Code, rej.Reason)

	_, sess, max := zoneStatus(full)
	t.Logf("full zone tick-capacity sessions=%d/%d", sess, max)
	if sess > 1 {
		t.Fatalf("full zone holds %d sessions, cap is 1", sess)
	}
	seat.close()
	late.close()
}

// TestZoneSwitchOldZoneDies: after the handoff the old zone going away
// must not disturb the session on the new zone (requirement6: no state
// lives in the old zone anymore).
func TestZoneSwitchOldZoneDies(t *testing.T) {
	zoneA := startZoneID(t, "vado_gris_a")
	zoneB := startZoneID(t, "vado_gris_b")

	atk, _, snap, _ := joinAt(t, zoneA, "vado_gris_a", "atk-2", "Switcher")
	// Switch to B.
	b2 := newBot(t, zoneB.addr)
	if err := b2.auth(ticket(t, "atk-2", "Switcher", "vado_gris_b", time.Now().Add(30*time.Second).Unix())); err != nil {
		t.Fatal(err)
	}
	if _, err := b2.waitWelcome(2 * time.Second); err != nil {
		t.Fatal(err)
	}
	if err := b2.ready(); err != nil {
		t.Fatal(err)
	}
	if _, err := b2.waitSpawnNamed("Switcher", 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := atk.leave(); err != nil {
		t.Fatal(err)
	}

	// Kill the OLD zone outright (no clean shutdown from its peer's view).
	zoneA.stop()
	time.Sleep(100 * time.Millisecond)

	// The B session keeps working: input → snapshot.
	tick := uint32(snap.ServerTick) + 16
	if err := b2.inputBatch(tick, []protocol.Input{{Tick: tick, MoveY: 1}}); err != nil {
		t.Fatalf("input after old zone died: %v", err)
	}
	if _, err := b2.waitSnapshotAfter(1, 2*time.Second); err != nil {
		t.Fatalf("B stopped serving after A died: %v", err)
	}
	_, sessB, _ := zoneStatus(zoneB)
	if sessB != 1 {
		t.Fatalf("zone B sessions = %d, want 1", sessB)
	}
	b2.close()
}
