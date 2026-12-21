package e2e

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/tangfire/tickfire/protocol"
	"github.com/tangfire/tickfire/testkit/netsim"
)

// joinImpaired is join with handshake retries: on a lossy link the first
// AUTH, WELCOME, READY or SPAWN can vanish, so each phase retries with a
// fresh ticket (a new nonce) the way a real client retransmits. Returns the
// bot and its assigned net id.
func joinImpaired(t *testing.T, fx *zoneFixture, i int) (*bot, uint16) {
	t.Helper()
	name := fmt.Sprintf("Imp%02d", i)
	charID := fmt.Sprintf("char-imp-%02d", i)
	b := newBotMode(t, fx.addr, true) // per-arrival acks from the first packet
	authDeadline := time.Now().Add(8 * time.Second)
	gotWelcome := false
	for time.Now().Before(authDeadline) && !gotWelcome {
		if err := b.auth(ticket(t, charID, name, "vado_gris",
			time.Now().Add(60*time.Second).Unix())); err != nil {
			t.Fatal(err)
		}
		if _, err := b.waitWelcome(400 * time.Millisecond); err == nil {
			gotWelcome = true
		} else {
			var rej *rejectError
			if errors.As(err, &rej) {
				t.Fatalf("%s auth rejected under impairment: %v", name, rej)
			}
		}
	}
	if !gotWelcome {
		t.Fatalf("%s: no WELCOME after retries under impairment", name)
	}
	readyDeadline := time.Now().Add(8 * time.Second)
	var spawn protocol.Event
	gotSpawn := false
	for time.Now().Before(readyDeadline) && !gotSpawn {
		if err := b.ready(); err != nil {
			t.Fatal(err)
		}
		if ev, err := b.waitSpawnNamed(name, 400*time.Millisecond); err == nil {
			spawn = ev
			gotSpawn = true
		}
	}
	if !gotSpawn {
		t.Fatalf("%s: no own SPAWN after READY retries under impairment", name)
	}
	if _, err := b.waitSnapshotAfter(0, 5*time.Second); err != nil {
		t.Fatalf("%s first frame: %v", name, err)
	}
	return b, spawn.Target
}

// TestSnapshotImpairRecovery (M6-1C §4.3): a reproducible seeded link with
// loss, duplication and jitter under SHARDED snapshots —56 sessions see56
// records, every frame is two parts. The link drops, duplicates and
// reorders parts; the assembler must never apply a half frame, every
// completed frame must carry the full expected entity set, and the stream
// must KEEP RECOVERING: complete frames continue after every loss (no
// stall, no stuck state). The impairment is asserted from the link
// counters — a run where nothing was actually lost or duplicated proves
// nothing.
func TestSnapshotImpairRecovery(t *testing.T) {
	const clients = 56
	cfg := netsim.Config{
		RTT: 60 * time.Millisecond, Jitter: 40 * time.Millisecond,
		Loss: 0.08, Dup: 0.04, Seed: 7,
	}
	fx := startZoneNamed(t, "vado_gris", &cfg, 64)

	rampStart := time.Now()
	bots := make([]*bot, 0, clients)
	selfID := make(map[*bot]uint16, clients)
	for i := 0; i < clients; i++ {
		b, id := joinImpaired(t, fx, i)
		bots = append(bots, b)
		selfID[b] = id
	}
	ramp := time.Since(rampStart)

	// Fixed roster: everything the world holds (dummy + all players).
	// Roster CONVERGENCE with a deadline (M6-2C-06 §1.3): every client's
	// NEWEST completed frame (plus its own net id, which frames never
	// carry) must hold the 56 unique player ids and the one world dummy —
	// the same dummy for everyone. snapArrivals >= 2 alone is not enough:
	// a frame built before the last join can still be a client's newest
	// frame (the old check read bots[0] after that race and failed 56/57).
	players := make(map[uint16]bool, clients)
	for _, b := range bots {
		if players[selfID[b]] {
			t.Fatalf("duplicate player net id %d", selfID[b])
		}
		players[selfID[b]] = true
	}
	if len(players) != clients {
		t.Fatalf("unique player ids = %d, want %d", len(players), clients)
	}
	views := func() []rosterView {
		out := make([]rosterView, len(bots))
		for i, b := range bots {
			b.mu.Lock()
			ids := make([]uint16, 0, len(b.lastSnap.Entities))
			for _, e := range b.lastSnap.Entities {
				ids = append(ids, e.NetID)
			}
			out[i] = rosterView{SelfID: selfID[b], IDs: ids,
				Tick: b.lastSnap.ServerTick, Arrivals: b.snapArrivals}
			b.mu.Unlock()
		}
		return out
	}
	dummyID, converged, diag := waitRosterConvergence(views, players,
		5*time.Second, 5*time.Millisecond)
	if !converged {
		t.Fatalf("roster did not converge within 5s: %s", diag)
	}
	t.Logf("roster converged: %d players + dummy %d", len(players), dummyID)
	roster := make(map[uint16]bool, clients+1)
	for id := range players {
		roster[id] = true
	}
	roster[dummyID] = true

	eventsStart := make(map[*bot]int, len(bots))
	for _, b := range bots {
		ids := make([]uint16, 0, clients)
		for id := range roster {
			if id != selfID[b] {
				ids = append(ids, id)
			}
		}
		b.setExpectIDs(ids)
		b.resetFrameWindow(512)
		b.mu.Lock()
		eventsStart[b] = len(b.events)
		b.mu.Unlock()
	}

	// Impaired measurement window: keep inputs flowing for5s.
	window := 5 * time.Second
	repWarm := fx.metrics.Snapshot(16 * time.Millisecond)
	windowStart := time.Now()
	deadline := windowStart.Add(window)
	done := make(chan struct{}, len(bots))
	for i, b := range bots {
		go func(i int, b *bot) {
			defer func() { done <- struct{}{} }()
			moveX, moveY := loadMoveFor(i)
			var nextTick, prevTick uint32
			var prevButtons uint16
			for time.Now().Before(deadline) {
				b.mu.Lock()
				var snapTick uint32
				if b.snapArrivals > 0 {
					snapTick = b.lastSnap.ServerTick
				}
				b.mu.Unlock()
				if snapTick == 0 {
					time.Sleep(5 * time.Millisecond)
					continue
				}
				if nextTick == 0 {
					nextTick = snapTick + 8
				}
				if nextTick > snapTick+25 {
					time.Sleep(2 * time.Millisecond)
					continue
				}
				tick := nextTick
				nextTick++
				buttons := uint16(0)
				if int(tick)%150 == i%150 {
					buttons |= protocol.BtnJump
				}
				inputs := []protocol.Input{{Tick: tick, MoveX: moveX, MoveY: moveY, Buttons: buttons}}
				if prevTick > 0 && prevTick < tick {
					inputs = append([]protocol.Input{{Tick: prevTick, MoveX: moveX,
						MoveY: moveY, Buttons: prevButtons}}, inputs...)
				}
				if err := b.inputBatch(tick, inputs); err != nil {
					return
				}
				prevTick = tick
				prevButtons = buttons
				time.Sleep(16 * time.Millisecond)
			}
		}(i, b)
	}
	for i := 0; i < clients; i++ {
		<-done
	}
	wall := time.Since(windowStart)
	rep1 := fx.metrics.Snapshot(16 * time.Millisecond)

	// The link MUST have actually bitten: dropped and duplicated datagrams
	// are the evidence this run is a loss/dup/reorder scenario at all.
	inDrop, inDup, outDrop, outDup, ok := netsim.AsImpaired(fx.wire)
	if !ok {
		t.Fatal("fixture wire is not impaired")
	}
	if inDrop+outDrop == 0 {
		t.Errorf("link dropped nothing (in_drop=%d out_drop=%d): loss scenario not exercised", inDrop, outDrop)
	}
	if inDup+outDup == 0 {
		t.Errorf("link duplicated nothing (in_dup=%d out_dup=%d): duplication scenario not exercised", inDup, outDup)
	}

	// Frame integrity + recovery across the impaired window.
	var (
		frameTotal    int
		missingTotal  int
		setViol       uint64
		missingShards uint64
		evicted       uint64
		bytesBad      int
		reorders      int
		dups          int
		minLastTick   = ^uint32(0)
		maxLastTick   uint32
	)
	wantBytes := (84 + 55*20 + 2) + (84 + (clients-55)*20 + 2) // two parts for56 records
	for _, b := range bots {
		ticks, recs, bytes, violations, firstBad, _, _, _ := b.frameWindow()
		b.mu.Lock()
		missingShards += b.asm.MissingParts
		evicted += b.asm.EvictedFrames
		b.mu.Unlock()
		if violations > 0 {
			setViol += violations
			t.Errorf("entity-set violations=%d (first bad tick %d)", violations, firstBad)
		}
		if len(ticks) == 0 {
			t.Errorf("no completed frames in the impaired window")
			continue
		}
		frameTotal += len(ticks)
		lo, hi := ticks[0], ticks[len(ticks)-1]
		entity := selfID[b]
		expected := 0
		for tk := lo; tk <= hi; tk += 2 {
			if int(tk)%2 == int(entity)%2 {
				expected++
			}
		}
		if m := expected - len(ticks); m > 0 {
			missingTotal += m
		}
		if hi > maxLastTick {
			maxLastTick = hi
		}
		if lo < minLastTick {
			minLastTick = lo
		}
		for _, r := range recs {
			if r != clients {
				setViol++
				t.Errorf("frame with %d records, want %d", r, clients)
				break
			}
		}
		for _, by := range bytes {
			if by != wantBytes {
				bytesBad++
				t.Errorf("frame with %d bytes, want %d (two shards)", by, wantBytes)
				break
			}
		}
		ro, du := b.deliveryStatsFrom(eventsStart[b])
		reorders += ro
		dups += du
	}
	// Recovery: no receiver may stall — every bot's last completed tick
	// must sit within one second of the pack's newest (a stream that died
	// after the first lost shard would lag far behind).
	var minLast = ^uint32(0)
	var maxLast uint32
	for _, b := range bots {
		ticks, _, _, _, _, _, _, _ := b.frameWindow()
		if len(ticks) == 0 {
			continue
		}
		last := ticks[len(ticks)-1]
		if last < minLast {
			minLast = last
		}
		if last > maxLast {
			maxLast = last
		}
	}
	if minLast+60 < maxLast {
		t.Errorf("stalled receiver: last tick %d vs pack newest %d (>1s behind)", minLast, maxLast)
	}
	// At least half the cadence in the tail: loss is ~8% per datagram, so
	// most two-part frames still complete — a collapse would show here.
	tailCutoff := maxLast - 60 // final second at60Hz
	tailFrames := 0
	for _, b := range bots {
		ticks, _, _, _, _, _, _, _ := b.frameWindow()
		for _, tk := range ticks {
			if tk >= tailCutoff {
				tailFrames++
			}
		}
	}
	if minTail := clients * 30 / 2; tailFrames < minTail {
		t.Errorf("tail frames = %d, want >= %d (complete frames must keep recovering)", tailFrames, minTail)
	}
	if setViol > 0 || bytesBad > 0 {
		t.Errorf("integrity: setViol=%d bytesBad=%d", setViol, bytesBad)
	}
	if missingShards == 0 && missingTotal == 0 {
		t.Errorf("no shard/frame loss observed (missingShards=0 missingFrames=0): the seeded loss never bit")
	}
	_ = repWarm
	_ = rep1

	t.Logf("impairRecovery: %d clients × %.1fs (ramp %.1fs, rtt=60ms jitter=40ms loss=8%% dup=4%% seed=7): "+
		"frames=%d missingFrames=%d missingShards=%d evicted=%d setViol=%d bytes=%d; "+
		"link in_drop=%d in_dup=%d out_drop=%d out_dup=%d; client reorders=%d dups=%d; tailFrames=%d",
		clients, wall.Seconds(), ramp.Seconds(),
		frameTotal, missingTotal, missingShards, evicted, setViol, wantBytes,
		inDrop, inDup, outDrop, outDup, reorders, dups, tailFrames)
}
