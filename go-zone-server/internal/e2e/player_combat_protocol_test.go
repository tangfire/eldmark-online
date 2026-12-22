package e2e

import (
	"math"
	"testing"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/tickfire/protocol"
)

// M6-4: real UDP protocol tests for the player combat slice (dodge, bow,
// abilities). These use the same in-process zone actor as the other e2e
// tests; test overrides of NPC definitions are marked "test config".

type botInput struct {
	buttons uint16
	moveX   int8
	moveY   int8
	yaw     uint16
}

type richSample struct {
	tick      uint32
	ownX      float32
	ownY      float32
	ownZ      float32
	ownHealth uint16
	ownAction uint8
}

// driveRichBot drives one bot through the zone like driveCombatBot but with
// movement and yaw in the inputs; inputs are filled for EVERY tick up to
// snap+8 so held buttons/blocks/charges never drop.
func driveRichBot(t *testing.T, a *bot, npcID uint16, timeout time.Duration,
	input func(snap protocol.Snapshot, nrec protocol.EntityRecord, present bool) botInput,
	stop func(snap protocol.Snapshot, events []protocol.Event) bool) ([]protocol.Event, []richSample) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	seenSeq := map[uint32]bool{}
	var events []protocol.Event
	var samples []richSample
	var lastSnapTick, lastSent uint32
	started := false
	for time.Now().Before(deadline) {
		a.mu.Lock()
		arr := a.snapArrivals
		have := arr > 0
		var snap protocol.Snapshot
		if have {
			snap = a.lastSnap
		}
		var fresh []protocol.Event
		for _, ev := range a.events {
			if !seenSeq[ev.Seq] {
				seenSeq[ev.Seq] = true
				fresh = append(fresh, ev)
			}
		}
		a.mu.Unlock()
		events = append(events, fresh...)
		if !have {
			time.Sleep(3 * time.Millisecond)
			continue
		}
		if snap.ServerTick != lastSnapTick {
			lastSnapTick = snap.ServerTick
			samples = append(samples, richSample{tick: snap.ServerTick,
				ownX: snap.Own.X, ownY: snap.Own.Y, ownZ: snap.Own.Z,
				ownHealth: snap.Own.Health, ownAction: snap.Own.Action})
			var nrec protocol.EntityRecord
			for _, r := range snap.Entities {
				if r.NetID == npcID {
					nrec = r
				}
			}
			in := input(snap, nrec, nrec.NetID != 0)
			targetTick := snap.ServerTick + 8
			if !started {
				started = true
				lastSent = targetTick - 2
			}
			if targetTick > lastSent+20 {
				lastSent = targetTick - 20
			}
			var batch []protocol.Input
			for tk := lastSent + 1; tk <= targetTick; tk++ {
				batch = append(batch, protocol.Input{Tick: tk, MoveX: in.moveX, MoveY: in.moveY,
					Yaw: in.yaw, Buttons: in.buttons})
			}
			if err := a.inputBatch(targetTick, batch); err != nil {
				t.Fatalf("input batch: %v", err)
			}
			lastSent = targetTick
		}
		if stop(snap, events) {
			break
		}
		waitUntil := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(waitUntil) {
			a.mu.Lock()
			c := a.snapArrivals
			a.mu.Unlock()
			if c > arr {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	return events, samples
}

// TestPlayerDodgeProtocol: a real protocol bot dodges an NPC light attack
// with the standard dodge (i-frames [3,18) after the press) and then takes
// the next identical attack outside the window. Test config: bandit forced
// to the npc_guard slash, no block/heavy rolls, 5 s gap. The dashed attack
// would land on a stationary bot (proved by the second hit) and the dodge
// moves the bot 4.5 m sideways (own snapshots).
func TestPlayerDodgeProtocol(t *testing.T) {
	def := game.BanditSwordsman()
	def.BlockChance, def.HeavyChance = 0, 0
	def.FirstAttackMinTicks, def.FirstAttackMaxTicks = 6, 6
	def.ReactionMinTicks, def.ReactionMaxTicks = 1, 1
	def.AttackGapMinTicks, def.AttackGapMaxTicks = 300, 300
	var npc *game.Entity
	fx := startZoneWith(t, func(w *game.World) {
		npc = w.SpawnNpc("Bandit Swordsman", def, game.Vec3{X: 0, Y: 10.2, Z: -8}, math.Pi, 0)
	})
	a, _, _, ownID := join(t, fx, "char-player-dodge", "DodgeBot")

	windup := uint32(27) // npc_guard_slash windup ticks (golden catalog)
	var s0 uint32
	dodgeTick := uint32(0)
	phase := 0
	hits := []protocol.Event{}
	var dodgeStartPos, dodgeEndPos [2]float32
	var haveStart, haveEnd bool
	events, samples := driveRichBot(t, a, npc.NetID, 30*time.Second,
		func(snap protocol.Snapshot, nrec protocol.EntityRecord, present bool) botInput {
			if phase == 0 && present && nrec.Action&15 == 1 && nrec.Action&0x30 == 0x00 {
				// First LIGHT windup snapshot: the swing started at s0 or s0-1
				// and hits at start+27; dodge at s0+22 (batch also presses
				// s0+21, so the dodge starts at dodgeTick-1 and its i-frames
				// cover the hit at relative tick 5-6).
				s0 = snap.ServerTick
				dodgeTick = s0 + 22
				phase = 1
			}
			if phase == 1 {
				target := snap.ServerTick + 8
				if target == dodgeTick {
					phase = 2
					dodgeStartPos = [2]float32{snap.Own.X, snap.Own.Z}
					return botInput{buttons: protocol.BtnDodge, moveX: 127, yaw: 0}
				}
			}
			if phase == 2 && !haveEnd && snap.ServerTick >= dodgeTick+30 {
				dodgeEndPos = [2]float32{snap.Own.X, snap.Own.Z}
				haveEnd = true
			}
			return botInput{yaw: 0}
		},
		func(snap protocol.Snapshot, evs []protocol.Event) bool {
			if phase < 2 {
				return false
			}
			for i := range evs {
				ev := evs[i]
				if ev.Kind == protocol.EventHit && ev.Attacker == npc.NetID && ev.Target == ownID &&
					ev.Tick > dodgeTick+40 {
					return true
				}
			}
			return false
		})
	_ = events
	// The stop closure above never returns true; instead scan events now.
	hits = hits[:0]
	for _, ev := range events {
		if ev.Kind == protocol.EventHit && ev.Attacker == npc.NetID && ev.Target == ownID {
			hits = append(hits, ev)
		}
	}
	if s0 == 0 || dodgeTick == 0 {
		t.Fatal("NPC never started its light attack on the wire")
	}
	// First attack hit window: start+27 where start in {s0-1, s0}.
	firstHitLo, firstHitHi := s0+windup-1, s0+windup
	for _, ev := range events {
		if ev.Kind == protocol.EventHit && ev.Attacker == npc.NetID && ev.Target == ownID &&
			ev.Tick >= firstHitLo-1 && ev.Tick <= firstHitHi+1 {
			t.Fatalf("first attack landed at tick %d (%s): dodge i-frames (dodge at %d, i-frames [%d,%d)) did not cover the hit window [%d,%d]",
				ev.Tick, evString(ev), dodgeTick-1, dodgeTick+2, dodgeTick+16, firstHitLo, firstHitHi)
		}
	}
	if len(hits) < 1 {
		t.Fatalf("second (undodged) attack never landed; hits=%d", len(hits))
	}
	h := hits[0]
	if h.Amount != 85 || h.AttackID != uint32(game.AttackIDNpcGuardSlash) || h.DamageType != 0 {
		t.Fatalf("second hit = %s, want 85 slash attackID %d", evString(h), game.AttackIDNpcGuardSlash)
	}
	if h.Tick < dodgeTick+40 {
		t.Fatalf("first HIT at tick %d is too early (dodgeTick=%d): the dodged attack may have landed", h.Tick, dodgeTick)
	}
	// Own health on the wire: 100 until the second attack (outside the
	// i-frames), then 15.
	var minHealth uint16 = 100
	var healthBeforeSecond uint16 = 100
	for _, s := range samples {
		if s.tick < h.Tick && s.ownHealth != 100 {
			t.Fatalf("health dropped before the second attack: tick %d health %d", s.tick, s.ownHealth)
		}
		if s.tick >= h.Tick && s.ownHealth < minHealth {
			minHealth = s.ownHealth
		}
	}
	if minHealth != 100-85 {
		t.Fatalf("min health after the second hit = %d, want 15", minHealth)
	}
	_ = healthBeforeSecond
	// The dodge executed: the bot moved ~4.5 m sideways (own snapshots).
	var startPos, endPos richSample
	for _, s := range samples {
		if !haveStart && phase >= 2 && s.tick >= dodgeTick-2 {
			startPos = s
			haveStart = true
		}
		if haveStart && s.tick >= dodgeTick+28 {
			endPos = s
			haveEnd = true
			break
		}
	}
	if !haveStart || !haveEnd {
		t.Fatal("missing own snapshots around the dodge")
	}
	moved := math.Hypot(float64(endPos.ownX-startPos.ownX), float64(endPos.ownZ-startPos.ownZ))
	if moved < 3.8 || moved > 5.2 {
		t.Fatalf("dodge displacement on the wire = %.2f m, want ~4.5 m", moved)
	}
	_ = dodgeStartPos
	_ = dodgeEndPos
	t.Logf("protocol dodge: s0=%d dodgeTick=%d moved=%.2f m firstAttackHitWindow=[%d,%d] secondHit=%s health 100->%d",
		s0, dodgeTick, moved, firstHitLo, firstHitHi, evString(h), minHealth)
}
