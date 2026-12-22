package e2e

import (
	"testing"
	"time"

	"github.com/tangfire/tickfire/protocol"
)

// join performs auth + ready and returns the bot, welcome, first snapshot and
// the assigned net id (manual event acks — the loss tests need them).
func join(t *testing.T, fx *zoneFixture, characterID, name string) (*bot, protocol.Welcome, protocol.Snapshot, uint16) {
	return joinMode(t, fx, characterID, name, false)
}

// joinAuto is join with receive-loop per-arrival event acks (the real
// client's behavior): the first copy and every retransmit confirm their own
// seq, so the join backlog never rides the retransmit rotation. The load and
// late-join tests use it; loss/retransmit tests keep join's manual mode.
func joinAuto(t *testing.T, fx *zoneFixture, characterID, name string) (*bot, protocol.Welcome, protocol.Snapshot, uint16) {
	return joinMode(t, fx, characterID, name, true)
}

func joinMode(t *testing.T, fx *zoneFixture, characterID, name string, autoAck bool) (*bot, protocol.Welcome, protocol.Snapshot, uint16) {
	t.Helper()
	return joinModeRealm(t, fx, characterID, name, 1, autoAck)
}

// joinRealm is join with an EXPLICIT faction (M6-2A).
func joinRealm(t *testing.T, fx *zoneFixture, characterID, name string, realm int) (*bot, protocol.Welcome, protocol.Snapshot, uint16) {
	return joinModeRealm(t, fx, characterID, name, realm, false)
}

// joinModeRealm is joinMode with an EXPLICIT faction (M6-2A): the side no
// longer follows the join order, so an enemy-side test states it.
func joinModeRealm(t *testing.T, fx *zoneFixture, characterID, name string, realm int, autoAck bool) (*bot, protocol.Welcome, protocol.Snapshot, uint16) {
	t.Helper()
	b := newBotMode(t, fx.addr, autoAck)
	if err := b.auth(ticketRealm(t, characterID, name, "vado_gris", realm, time.Now().Add(30*time.Second).Unix())); err != nil {
		t.Fatal(err)
	}
	w, err := b.waitWelcome(2 * time.Second)
	if err != nil {
		t.Fatalf("%s welcome: %v", name, err)
	}
	if w.ZoneID != "vado_gris" || w.SimVersion != protocol.SimVersion {
		t.Fatalf("%s welcome fields wrong: %+v", name, w)
	}
	if err := b.ready(); err != nil {
		t.Fatal(err)
	}
	// The own spawn event (matched by character name; the join also carries a
	// backlog of entities that spawned earlier) gives the assigned net id.
	spawn, err := b.waitSpawnNamed(name, 2*time.Second)
	if err != nil {
		t.Fatalf("%s spawn event: %v", name, err)
	}
	snap, err := b.waitSnapshotAfter(0, 2*time.Second)
	if err != nil {
		t.Fatalf("%s first snapshot: %v", name, err)
	}
	if snap.Own.X != 0 {
		t.Fatalf("%s spawn x = %f", name, snap.Own.X)
	}
	return b, w, snap, spawn.Target
}

// sendUntil sends one redundant input batch per new snapshot until deadline.
// The tick is derived from the newest snapshot so inputs are just in time.
func sendUntil(t *testing.T, b *bot, deadline time.Time, buttons uint16, moveY int8, onBatch func(batchTick uint32)) {
	t.Helper()
	prevTick := uint32(0)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		var snapTick uint32
		n := b.snapArrivals
		if n > 0 {
			snapTick = b.lastSnap.ServerTick
		}
		b.mu.Unlock()
		if snapTick == 0 {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		lead := b.inputLead
		if lead < 1 {
			lead = 1
		}
		tick := snapTick + uint32(lead)
		inputs := []protocol.Input{{Tick: tick, MoveY: moveY, Buttons: buttons}}
		if prevTick > 0 && prevTick < tick {
			// Redundant copy of the previous tick (loss protection); the
			// server dedupes it as a late/duplicate first-copy-wins.
			inputs = append([]protocol.Input{{Tick: prevTick, MoveY: moveY, Buttons: buttons}}, inputs...)
		}
		if err := b.inputBatch(tick, inputs); err != nil {
			return
		}
		if onBatch != nil {
			onBatch(tick)
		}
		prevTick = tick
		// Wait for the next snapshot (drives the send rate).
		waitUntil := time.Now().Add(200 * time.Millisecond)
		for time.Now().Before(waitUntil) {
			b.mu.Lock()
			c := b.snapArrivals
			b.mu.Unlock()
			if c > n {
				break
			}
			time.Sleep(3 * time.Millisecond)
		}
	}
}

// sendTap is sendUntil with a short PRIMARY tap: only the first tapBatches
// snapshots carry BtnPrimary (fewer than hold_to_heavy real ticks, so the
// press stays the light attack) and the rest are neutral. Holding PRIMARY
// longer turns it into the sword_shield heavy charge (M6-3C §C).
func sendTap(t *testing.T, b *bot, deadline time.Time, tapBatches int, onBatch func(batchTick uint32)) {
	t.Helper()
	prevTick := uint32(0)
	batch := 0
	for time.Now().Before(deadline) {
		b.mu.Lock()
		var snapTick uint32
		n := b.snapArrivals
		if n > 0 {
			snapTick = b.lastSnap.ServerTick
		}
		b.mu.Unlock()
		if snapTick == 0 {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		lead := b.inputLead
		if lead < 1 {
			lead = 1
		}
		tick := snapTick + uint32(lead)
		var buttons uint16
		if batch < tapBatches {
			buttons = protocol.BtnPrimary
		}
		inputs := []protocol.Input{{Tick: tick, Buttons: buttons}}
		if prevTick > 0 && prevTick < tick {
			inputs = append([]protocol.Input{{Tick: prevTick, Buttons: buttons}}, inputs...)
		}
		if err := b.inputBatch(tick, inputs); err != nil {
			return
		}
		if onBatch != nil {
			onBatch(tick)
		}
		prevTick = tick
		batch++
		waitUntil := time.Now().Add(200 * time.Millisecond)
		for time.Now().Before(waitUntil) {
			b.mu.Lock()
			c := b.snapArrivals
			b.mu.Unlock()
			if c > n {
				break
			}
			time.Sleep(3 * time.Millisecond)
		}
	}
}

// TestFullChainJoinMoveAttackLeave is the end-to-end acceptance test: two
// clients authenticate with signed tickets, spawn, move, one attacks the
// training dummy for a server-decided hit, replayed/expired/wrong-zone tickets
// are rejected and a despawn is replicated to the other client.
func TestFullChainJoinMoveAttackLeave(t *testing.T) {
	fx := startZone(t)

	a, _, snapA, netA := join(t, fx, "char-a", "Ana")
	b, _, _, netB := join(t, fx, "char-b", "Boris")
	if netA == netB {
		t.Fatalf("net ids collide: %d", netA)
	}
	t.Logf("joined: Ana net=%d first tick=%d, Boris net=%d", netA, snapA.ServerTick, netB)

	// The dummy exists in the first snapshot (net id 1, spawned at boot).
	var dummyID uint16
	for _, e := range snapA.Entities {
		if e.Flags&protocol.EntFlagPlayer == 0 {
			dummyID = e.NetID
		}
	}
	if dummyID == 0 {
		t.Fatalf("dummy missing from snapshot: %+v", snapA.Entities)
	}

	// --- Attack: tap primary while standing at the spawn, 2 m from the dummy.
	pressed := make(chan uint32, 1)
	sendTap(t, a, time.Now().Add(700*time.Millisecond), 3, func(tick uint32) {
		select {
		case pressed <- tick:
		default:
		}
	})
	pressTick := <-pressed
	hit, err := a.waitEvent(protocol.EventHit, dummyID, 2*time.Second)
	if err != nil {
		t.Fatalf("no HIT event on the dummy: %v", err)
	}
	if hit.Amount != 90 {
		t.Fatalf("hit amount = %d, want 90 (sword_light_1 base damage)", hit.Amount)
	}
	if hit.Attacker != netA {
		t.Fatalf("hit attacker = %d, want %d", hit.Attacker, netA)
	}
	t.Logf("HIT at server tick %d (press tick %d, attack id %d)", hit.Tick, pressTick, hit.AttackID)
	if hit.Tick < pressTick || hit.Tick > pressTick+30 {
		t.Fatalf("hit tick %d not after press %d within windup bounds", hit.Tick, pressTick)
	}

	// The other client sees the dummy's health drop in its snapshots.
	deadline := time.Now().Add(2 * time.Second)
	sawDamage := false
	for time.Now().Before(deadline) {
		b.mu.Lock()
		if b.snapArrivals > 0 {
			s := b.lastSnap
			for _, e := range s.Entities {
				if e.NetID == dummyID && e.Health == 210 {
					sawDamage = true
				}
			}
		}
		b.mu.Unlock()
		if sawDamage {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !sawDamage {
		t.Fatal("Boris never saw the dummy at 210/300 health")
	}

	// --- Movement: run forward for ~0.6 s and verify authoritative displacement.
	a.mu.Lock()
	before := a.lastSnap
	n0 := int(a.snapArrivals)
	a.mu.Unlock()
	zBefore := before.Own.Z
	sendUntil(t, a, time.Now().Add(600*time.Millisecond), 0, 127, nil)
	after, err := a.waitSnapshotAfter(n0, 2*time.Second)
	if err != nil {
		t.Fatalf("movement snapshot: %v", err)
	}
	if after.Own.Z >= zBefore-0.3 {
		t.Fatalf("no forward movement: z %f -> %f", zBefore, after.Own.Z)
	}
	if after.InputAckTick < before.ServerTick {
		t.Fatalf("input ack did not advance: %d (was at server tick %d)", after.InputAckTick, before.ServerTick)
	}
	t.Logf("moved z %f -> %f, input ack tick %d", zBefore, after.Own.Z, after.InputAckTick)

	// --- B observes A's entity moving in its snapshots.
	b.mu.Lock()
	var aZ float32 = 0
	if b.snapArrivals > 0 {
		s := b.lastSnap
		for _, e := range s.Entities {
			if e.NetID == netA {
				aZ = e.Z
			}
		}
	}
	b.mu.Unlock()
	if aZ >= -4.0 {
		t.Fatalf("Boris does not see Ana moving, z=%f", aZ)
	}

	// --- Ping/pong RTT probe.
	pingData, err := protocol.EncodePing(a.nextHeader(protocol.MsgPing), protocol.Ping{ClientTime: uint64(time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.send(pingData); err != nil {
		t.Fatal(err)
	}
	pongDeadline := time.Now().Add(time.Second)
	gotPong := false
	for time.Now().Before(pongDeadline) {
		a.mu.Lock()
		n := len(a.pongs)
		a.mu.Unlock()
		if n > 0 {
			gotPong = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !gotPong {
		t.Fatal("no PONG")
	}

	// --- Security: a replayed ticket (same nonce) must be rejected.
	// The replay comes from a DIFFERENT socket: a used nonce can never join
	// again from anywhere. A byte-identical re-send on the SAME socket is the
	// handshake retransmission case and is answered idempotently with a fresh
	// WELCOME instead (lossy-link recovery; locked by tickfire's
	// TestAuthRetransmitResendsWelcome).
	replayBot := newBot(t, fx.addr)
	tok1, err := signNonce(t, "char-a", "Ana", "vado_gris", "fixed-replay-nonce")
	if err != nil {
		t.Fatal(err)
	}
	if err := replayBot.auth(tok1); err != nil {
		t.Fatal(err)
	}
	// First use joins (and evicts the previous Ana session as single-login).
	if _, err := replayBot.waitWelcome(2 * time.Second); err != nil {
		t.Fatalf("first use of nonce should join: %v", err)
	}
	replayFromOtherSocket := newBot(t, fx.addr)
	tok1again, err := signNonce(t, "char-a", "Ana", "vado_gris", "fixed-replay-nonce")
	if err != nil {
		t.Fatal(err)
	}
	if err := replayFromOtherSocket.auth(tok1again); err != nil {
		t.Fatal(err)
	}
	r, err := replayFromOtherSocket.waitReject(2 * time.Second)
	if err != nil {
		t.Fatalf("replayed ticket not rejected: %v", err)
	}
	if r.Code != protocol.RejectReplay {
		t.Fatalf("replay reject code = %d, want %d", r.Code, protocol.RejectReplay)
	}

	// --- Expired and wrong-zone tickets.
	expired, err := signNonceWithExpiry(t, "char-x", "X", "vado_gris", "expired-nonce", time.Now().Add(-time.Minute).Unix())
	if err != nil {
		t.Fatal(err)
	}
	eb := newBot(t, fx.addr)
	if err := eb.auth(expired); err != nil {
		t.Fatal(err)
	}
	if r, err := eb.waitReject(2 * time.Second); err != nil || r.Code != protocol.RejectExpired {
		t.Fatalf("expired ticket: r=%+v err=%v", r, err)
	}
	wrongZone, err := signNonceWithExpiry(t, "char-y", "Y", "other_zone", "zone-nonce", time.Now().Add(time.Minute).Unix())
	if err != nil {
		t.Fatal(err)
	}
	wb := newBot(t, fx.addr)
	if err := wb.auth(wrongZone); err != nil {
		t.Fatal(err)
	}
	if r, err := wb.waitReject(2 * time.Second); err != nil || r.Code != protocol.RejectWrongZone {
		t.Fatalf("wrong zone: r=%+v err=%v", r, err)
	}

	// --- Leave: Ana disconnects; Boris receives the DESPAWN event (it may
	// already have been delivered by the single-login eviction above, which
	// also proves despawn replication).
	if err := a.leave(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.waitEvent(protocol.EventDespawn, netA, 2*time.Second); err != nil {
		t.Fatalf("Boris did not see Ana's despawn: %v", err)
	}

	// --- Metrics sanity (real counters from the run).
	rep := fx.metrics.Snapshot(16 * time.Millisecond)
	if rep.AuthAccepted < 3 {
		t.Fatalf("auth accepted = %d, want >= 3", rep.AuthAccepted)
	}
	if rep.AuthRejected < 3 {
		t.Fatalf("auth rejected = %d, want >= 3 (replay/expired/zone)", rep.AuthRejected)
	}
	if rep.SnapshotsSent == 0 || rep.EventsSent == 0 || rep.InputsAccepted < 10 {
		t.Fatalf("counters too low: snapshots=%d events=%d inputs=%d",
			rep.SnapshotsSent, rep.EventsSent, rep.InputsAccepted)
	}
	if rep.Ticks == 0 {
		t.Fatal("no ticks observed")
	}
	t.Logf("metrics: ticks=%d p50=%s p95=%s p99=%s max=%s snapshots=%d events=%d inputs=%d auth_ok=%d auth_reject=%d",
		rep.Ticks, rep.TickP50, rep.TickP95, rep.TickP99, rep.TickMax,
		rep.SnapshotsSent, rep.EventsSent, rep.InputsAccepted, rep.AuthAccepted, rep.AuthRejected)
}
