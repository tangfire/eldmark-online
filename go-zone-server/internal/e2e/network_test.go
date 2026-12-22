package e2e

import (
	"errors"
	"testing"
	"time"

	"github.com/tangfire/tickfire/protocol"
	"github.com/tangfire/tickfire/testkit/netsim"
)

func snapshotCount(b *bot) int {
	_, _, n, _ := b.counts()
	return n
}

// TestImpairedChain100msLossDup runs the join -> move -> attack -> hit chain
// across a link with 100 ms RTT, 10 % loss and 5 % duplication in both
// directions. The bot numbers its inputs with an 8-tick lead (what the real
// client's TickSync does), the input redundancy window absorbs the loss and
// the event stream must deliver exactly one damage application.
func TestImpairedChain100msLossDup(t *testing.T) {
	impairedChain(t, netsim.Config{
		RTT: 100 * time.Millisecond, Loss: 0.10, Dup: 0.05, Seed: 7,
	})
}

// TestJitterChainReordersAndDrops adds per-packet jitter on top of a shorter
// base delay: one-way delivery varies between 0 and 60 ms, so datagrams can
// arrive out of order as well as late. The chain (join, move, single-hit
// settlement, movement) must hold under that too.
func TestJitterChainReordersAndDrops(t *testing.T) {
	impairedChain(t, netsim.Config{
		RTT: 60 * time.Millisecond, Jitter: 30 * time.Millisecond,
		Loss: 0.05, Dup: 0.03, Seed: 21,
	})
}

// impairedChain is the shared acceptance body for network-condition tests:
// handshake with retries, move, attack the dummy exactly once, verify the
// dummy's health and the link's impairment counters.
func impairedChain(t *testing.T, cfg netsim.Config) {
	t.Helper()
	fx := startZoneImpaired(t, &cfg)

	a := newBot(t, fx.addr)
	a.inputLead = 8
	// With packet loss the first AUTH or READY can vanish: retry with a fresh
	// ticket (new nonce) like a real client retransmits its handshake.
	authDeadline := time.Now().Add(5 * time.Second)
	gotWelcome := false
	for time.Now().Before(authDeadline) && !gotWelcome {
		if err := a.auth(ticket(t, "char-imp", "ImpAna", "vado_gris",
			time.Now().Add(30*time.Second).Unix())); err != nil {
			t.Fatal(err)
		}
		if _, err := a.waitWelcome(700 * time.Millisecond); err == nil {
			gotWelcome = true
		} else {
			var rej *rejectError
			if errors.As(err, &rej) {
				t.Fatalf("auth rejected under impairment: %v", err)
			}
		}
	}
	if !gotWelcome {
		t.Fatal("no WELCOME after retries under impairment")
	}
	readyDeadline := time.Now().Add(5 * time.Second)
	gotSpawn := false
	for time.Now().Before(readyDeadline) && !gotSpawn {
		if err := a.ready(); err != nil {
			t.Fatal(err)
		}
		if _, err := a.waitSpawnNamed("ImpAna", 700*time.Millisecond); err == nil {
			gotSpawn = true
		}
	}
	if !gotSpawn {
		t.Fatal("no own SPAWN after READY retries under impairment")
	}
	snap0, err := a.waitSnapshotAfter(0, 3*time.Second)
	if err != nil {
		t.Fatalf("first snapshot: %v", err)
	}
	var dummyID uint16
	for _, e := range snap0.Entities {
		if e.Flags&protocol.EntFlagPlayer == 0 {
			dummyID = e.NetID
		}
	}
	if dummyID == 0 {
		t.Fatal("dummy missing")
	}

	// Attack the dummy with a short tap (windup ~200 ms; the delayed link
	// stretches this). A long hold would become the heavy charge.
	sendTap(t, a, time.Now().Add(900*time.Millisecond), 6, nil)
	hit, err := a.waitEvent(protocol.EventHit, dummyID, 5*time.Second)
	if err != nil {
		t.Fatalf("no HIT under impairment: %v", err)
	}
	if hit.Amount != 90 {
		t.Fatalf("hit amount = %d, want 90", hit.Amount)
	}

	// Duplicates and retransmissions must not turn into extra swings: the
	// dummy's health settles at exactly 300-90 and every HIT carries the same
	// attack id.
	deadline := time.Now().Add(3 * time.Second)
	dummyHealth := uint16(0)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		if a.snapArrivals > 0 {
			s := a.lastSnap
			for _, e := range s.Entities {
				if e.NetID == dummyID {
					dummyHealth = e.Health
				}
			}
		}
		a.mu.Unlock()
		if dummyHealth == 210 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if dummyHealth != 210 {
		t.Fatalf("dummy health = %d, want 210 (single application)", dummyHealth)
	}
	attackIDs := map[uint32]bool{}
	a.mu.Lock()
	for _, e := range a.events {
		if e.Kind == protocol.EventHit {
			attackIDs[e.AttackID] = true
		}
	}
	a.mu.Unlock()
	if len(attackIDs) != 1 {
		t.Fatalf("distinct attack ids = %d, want 1 (dup must not invent swings)", len(attackIDs))
	}

	// Movement still works with the delayed, lossy link.
	a.mu.Lock()
	zBefore := a.lastSnap.Own.Z
	a.mu.Unlock()
	snapCountBefore := snapshotCount(a)
	sendUntil(t, a, time.Now().Add(800*time.Millisecond), 0, 127, nil)
	after, err := a.waitSnapshotAfter(snapCountBefore, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if after.Own.Z >= zBefore-0.3 {
		t.Fatalf("no movement under impairment: z %f -> %f", zBefore, after.Own.Z)
	}

	// The wrapper really did impair the link.
	dropped, duped, sendDrop, sendDup, ok := netsim.AsImpaired(fx.wire)
	if !ok {
		t.Fatal("fixture is not impaired")
	}
	if dropped+duped+sendDrop+sendDup == 0 {
		t.Fatal("impairment counters are all zero")
	}
	rep := fx.metrics.Snapshot(16 * time.Millisecond)
	if rep.InputsAccepted == 0 || rep.SnapshotsSent == 0 {
		t.Fatalf("no traffic: inputs=%d snapshots=%d", rep.InputsAccepted, rep.SnapshotsSent)
	}
	t.Logf("%s: in_drop=%d in_dup=%d out_drop=%d out_dup=%d; inputs=%d snapshots=%d",
		cfg.Describe(), dropped, duped, sendDrop, sendDup, rep.InputsAccepted, rep.SnapshotsSent)
}

// TestSilentSessionTimesOutThenRejoins covers involuntary-drop recovery: a
// client that vanishes without LEAVE is kicked after the 600-tick silence
// timeout, and a fresh login with a new ticket then receives the
// authoritative state again (spawn backlog, snapshots, flowing inputs).
func TestSilentSessionTimesOutThenRejoins(t *testing.T) {
	fx := startZone(t)

	first, _, _, _ := join(t, fx, "char-timeout", "Timo")
	// Abrupt drop: the socket closes with no LEAVE datagram on the wire.
	first.close()

	// TimeoutTicks = 600 ticks at 60 Hz = 10 s; poll for the server kick.
	deadline := time.Now().Add(13 * time.Second)
	rep := fx.metrics.Snapshot(16 * time.Millisecond)
	for time.Now().Before(deadline) && rep.KickTimeout == 0 {
		time.Sleep(250 * time.Millisecond)
		rep = fx.metrics.Snapshot(16 * time.Millisecond)
	}
	if rep.KickTimeout != 1 {
		t.Fatalf("KickTimeout = %d, want 1 (silent session must be kicked)", rep.KickTimeout)
	}

	// Reconnect with a fresh ticket: full auth/ready/spawn/snapshot works.
	second, _, snap, netID := join(t, fx, "char-timeout", "Timo")
	if netID == 0 {
		t.Fatal("rejoined client got no net id")
	}
	hasDummy := false
	for _, e := range snap.Entities {
		if e.Flags&protocol.EntFlagPlayer == 0 {
			hasDummy = true
		}
	}
	if !hasDummy {
		t.Fatal("rejoin snapshot lacks the dummy (authoritative state not restored)")
	}

	// Inputs flow again after the reconnect.
	before := snap.Own.Z
	countBefore := snapshotCount(second)
	sendUntil(t, second, time.Now().Add(700*time.Millisecond), 0, 127, nil)
	after, err := second.waitSnapshotAfter(countBefore, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if after.Own.Z >= before-0.3 {
		t.Fatalf("no movement after rejoin: z %f -> %f", before, after.Own.Z)
	}
	rep = fx.metrics.Snapshot(16 * time.Millisecond)
	if rep.AuthAccepted != 2 {
		t.Fatalf("AuthAccepted = %d, want 2", rep.AuthAccepted)
	}
	t.Logf("silent session kicked and rejoined: kicks=%d auth_ok=%d",
		rep.KickTimeout, rep.AuthAccepted)
}

// TestDuplicateLoginEvictsAndRejoins covers the disconnect/reconnect policy:
// a second login with the same character evicts the first session (single
// session per character), the evicted socket stops receiving anything, and a
// fresh login after leaving works again.
func TestDuplicateLoginEvictsAndRejoins(t *testing.T) {
	fx := startZone(t)

	first, _, _, _ := join(t, fx, "char-dup", "Dupl")
	// Let in-flight snapshots drain, then prove the first socket freezes.
	time.Sleep(300 * time.Millisecond)
	frozenAt := snapshotCount(first)
	if frozenAt == 0 {
		t.Fatal("first session never received snapshots")
	}

	second, _, _, _ := join(t, fx, "char-dup", "Dupl")
	second.waitSnapshotAfter(0, 2*time.Second)

	time.Sleep(600 * time.Millisecond)
	if got := snapshotCount(first); got != frozenAt {
		t.Fatalf("evicted session still receiving: %d -> %d snapshots", frozenAt, got)
	}
	rep := fx.metrics.Snapshot(16 * time.Millisecond)
	if rep.KickDuplicate != 1 {
		t.Fatalf("KickDuplicate = %d, want 1", rep.KickDuplicate)
	}

	// Clean leave, then rejoin with the same character: allowed.
	second.leave()
	time.Sleep(300 * time.Millisecond)
	third, _, _, _ := join(t, fx, "char-dup", "Dupl")
	if _, err := third.waitSnapshotAfter(0, 2*time.Second); err != nil {
		t.Fatalf("rejoin snapshot: %v", err)
	}
	rep = fx.metrics.Snapshot(16 * time.Millisecond)
	if rep.AuthAccepted != 3 {
		t.Fatalf("AuthAccepted = %d, want 3", rep.AuthAccepted)
	}
	t.Logf("duplicate login evicted and rejoined: kicks=%d auth_ok=%d",
		rep.KickDuplicate, rep.AuthAccepted)
}

// TestSameNameDifferentAccountsKeepSeparateSessions (M6-2A §1.1): two
// accounts whose characters share the legacy character id AND the display
// name must not evict each other — the ticket's global charref is the
// framework's session key. The same-character case (same ref) still evicts:
// see TestDuplicateLoginEvictsAndRejoins.
func TestSameNameDifferentAccountsKeepSeparateSessions(t *testing.T) {
	fx := startZone(t)

	// Same legacy cid+name, different accounts and different global refs.
	first := joinAccount(t, fx, "user-x", "char-Ana", "Ana", "cr_AAA111", 1)
	time.Sleep(300 * time.Millisecond)
	frozenAt := snapshotCount(first)
	if frozenAt == 0 {
		t.Fatal("first session never received snapshots")
	}

	second := joinAccount(t, fx, "user-y", "char-Ana", "Ana", "cr_BBB222", 1)

	time.Sleep(600 * time.Millisecond)
	if got := snapshotCount(first); got <= frozenAt {
		t.Fatalf("same-name account evicted the first session: %d -> %d snapshots", frozenAt, got)
	}
	rep := fx.metrics.Snapshot(16 * time.Millisecond)
	if rep.KickDuplicate != 0 {
		t.Fatalf("KickDuplicate = %d, want 0 — distinct global refs are distinct characters", rep.KickDuplicate)
	}
	t.Logf("same-name accounts coexist: first=%d snapshots, kicks=%d", frozenAt, rep.KickDuplicate)
	_ = second
}
