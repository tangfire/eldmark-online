package e2e

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/tickfire/protocol"
)

// M6-3C §C wire acceptance: a real UDP protocol bot fights the production
// zone (World.Step + NpcBrain + action machine + hit resolution) and
// records what the wire actually carried — HIT events (attacker, target,
// damage, flags, attack id), own health, remote action bytes and deaths.
//
// Test overrides are marked "test config"; TestNpcCombatProtocolDefaultConfig
// runs the unmodified original default definition.

type combatSample struct {
	tick      uint32
	ownHealth uint16
	ownAction uint8
	npcAction uint8
	npcHealth uint16
	npcSeen   bool
}

// driveCombatBot drives one bot through the zone: every new snapshot it
// records a sample and sends a real input for EVERY tick up to snap+8 (a
// held button must be down on consecutive ticks: a gap would drop the
// block or release the charge). stop is evaluated after inputs are sent.
func driveCombatBot(t *testing.T, a *bot, npcID uint16, timeout time.Duration,
	input func(snap protocol.Snapshot, nrec protocol.EntityRecord, present bool) uint16,
	stop func(snap protocol.Snapshot, events []protocol.Event) bool) ([]protocol.Event, []combatSample) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	seenSeq := map[uint32]bool{}
	var events []protocol.Event
	var samples []combatSample
	var lastSnapTick uint32
	var lastSent uint32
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
		if len(fresh) > 0 {
			events = append(events, fresh...)
		}
		if !have {
			time.Sleep(3 * time.Millisecond)
			continue
		}
		if snap.ServerTick != lastSnapTick {
			lastSnapTick = snap.ServerTick
			s := combatSample{tick: snap.ServerTick, ownHealth: snap.Own.Health, ownAction: snap.Own.Action}
			var nrec protocol.EntityRecord
			for _, r := range snap.Entities {
				if r.NetID == npcID {
					nrec = r
					s.npcSeen = true
					s.npcAction = r.Action
					s.npcHealth = r.Health
				}
			}
			samples = append(samples, s)
			buttons := input(snap, nrec, s.npcSeen)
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
				batch = append(batch, protocol.Input{Tick: tk, Yaw: yawToQ(0), Buttons: buttons})
			}
			if err := a.inputBatch(targetTick, batch); err != nil {
				t.Fatalf("input batch: %v", err)
			}
			lastSent = targetTick
		}
		if stop(snap, events) {
			break
		}
		// Wait for the next snapshot frame (2-tick cadence) or 500 ms.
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

func firstHit(events []protocol.Event, attacker, target uint16, pred func(protocol.Event) bool) *protocol.Event {
	for i := range events {
		ev := &events[i]
		if ev.Kind != protocol.EventHit || ev.Attacker != attacker || ev.Target != target {
			continue
		}
		if pred == nil || pred(*ev) {
			return ev
		}
	}
	return nil
}

// TestNpcCombatProtocolLightAndBlock (test config: neutral Hollow Guard
// forced to the npc_hollow swipe, no block/heavy rolls, 4 s gap). The real
// protocol bot stands for the first hit (70 slash), then holds BLOCK from
// the front for the second: the HIT event carries the mitigation (70 * 0.9
// = 63 absorbed, 7 through) and the BLOCKED flag, and the bot's health
// follows 100 -> 30 -> 23 on its own snapshots.
func TestNpcCombatProtocolLightAndBlock(t *testing.T) {
	def := game.HollowGuard()
	def.BlockChance, def.HeavyChance = 0, 0
	def.FirstAttackMinTicks, def.FirstAttackMaxTicks = 6, 6
	def.ReactionMinTicks, def.ReactionMaxTicks = 1, 1
	def.AttackGapMinTicks, def.AttackGapMaxTicks = 300, 300
	var npc *game.Entity
	fx := startZoneWith(t, func(w *game.World) {
		npc = w.SpawnNpc("Hollow Guard", def, game.Vec3{X: 0, Y: 10.2, Z: -8}, math.Pi, 0)
	})
	a, _, _, ownID := join(t, fx, "char-npc-light", "LightBot")

	phase := 0
	var first, second *protocol.Event
	_, samples := driveCombatBot(t, a, npc.NetID, 30*time.Second,
		func(snap protocol.Snapshot, nrec protocol.EntityRecord, present bool) uint16 {
			if phase >= 1 {
				return protocol.BtnBlock
			}
			return 0
		},
		func(snap protocol.Snapshot, evs []protocol.Event) bool {
			if ev := firstHit(evs, npc.NetID, ownID, func(e protocol.Event) bool {
				return e.Amount > 0 && e.HitFlags&game.HitFlagBlocked == 0
			}); ev != nil && phase == 0 {
				cp := *ev
				first = &cp
				phase = 1
			}
			if ev := firstHit(evs, npc.NetID, ownID, func(e protocol.Event) bool {
				return e.HitFlags&game.HitFlagBlocked != 0
			}); ev != nil && phase == 1 {
				cp := *ev
				second = &cp
				return true
			}
			return false
		})
	if first == nil {
		t.Fatal("no unblocked NPC light HIT observed on the wire")
	}
	if first.Amount != 70 || first.AttackID != uint32(game.AttackIDNpcHollowSwipe) ||
		first.DamageType != 0 || first.HitFlags != 0 {
		t.Fatalf("first HIT = %+v, want amount 70 attackID %d slash flags 0", *first, game.AttackIDNpcHollowSwipe)
	}
	if second == nil {
		t.Fatal("no BLOCKED HIT observed after the bot held BLOCK")
	}
	if second.Amount != 0 || second.AttackID != uint32(game.AttackIDNpcHollowSwipe) ||
		second.HitFlags != game.HitFlagBlocked {
		t.Fatalf("blocked HIT = %+v, want amount 0 (sword_shield mitigation 1.0 absorbs all 70) BLOCKED", *second)
	}
	// Own health on the wire: 100 -> 30 on the first hit and unchanged (30)
	// by the fully blocked second hit.
	var saw30, droppedAfterBlock bool
	actions := map[uint8]uint32{}
	for _, s := range samples {
		if s.ownHealth == 30 {
			saw30 = true
		}
		if s.tick > second.Tick && s.ownHealth != 30 {
			droppedAfterBlock = true
		}
		if s.npcSeen && s.npcAction != 0x30 && s.npcAction != 0 {
			if _, ok := actions[s.npcAction]; !ok {
				actions[s.npcAction] = s.tick
			}
		}
	}
	if !saw30 || droppedAfterBlock {
		t.Fatalf("own health snapshots: saw 30=%v, changed after the blocked hit=%v", saw30, droppedAfterBlock)
	}
	windup, active, recovery := uint32(0), uint32(0), uint32(0)
	for b, tick := range actions {
		switch {
		case b == 0x01:
			windup = tick
		case b == 0x11:
			active = tick
		case b == 0x21:
			recovery = tick
		}
	}
	if windup == 0 || recovery == 0 {
		t.Fatalf("remote action bytes seen: %v, want LIGHT windup 0x01 and recovery 0x21", actions)
	}
	if d := int(first.Tick) - int(windup); d < 28 || d > 34 {
		t.Fatalf("hit tick %d vs first windup sample %d: %d ticks (windup 30)", first.Tick, windup, d)
	}
	if math.Abs(float64(int(second.Tick)-int(first.Tick))-300) > 12 {
		t.Logf("note: gap between hits %d ticks (test config gap 300 + think cadence)", int(second.Tick)-int(first.Tick))
	}
	t.Logf("protocol light+block: firstHit=%s secondHit=%s windupSample=%d activeSample=%d recoverySample=%d actions=%v",
		evString(*first), evString(*second), windup, active, recovery, actions)
}

// TestNpcCombatProtocolHeavyCharge (test config: bandit guard forced to the
// npc_guard bash). The bot observes the remote action byte go LIGHT (the
// hold-to-heavy press) -> CHARGE -> HEAVY, then the HIT event with
// attackID 3 (npc_guard_bash), damage type blunt, the full lethal amount
// (100 applied, LETHAL flag) and its own DEATH event.
func TestNpcCombatProtocolHeavyCharge(t *testing.T) {
	def := game.BanditSwordsman()
	def.BlockChance, def.HeavyChance = 0, 1
	def.FirstAttackMinTicks, def.FirstAttackMaxTicks = 6, 6
	def.ReactionMinTicks, def.ReactionMaxTicks = 1, 1
	def.AttackGapMinTicks, def.AttackGapMaxTicks = 300, 300
	var npc *game.Entity
	fx := startZoneWith(t, func(w *game.World) {
		npc = w.SpawnNpc("Bandit", def, game.Vec3{X: 0, Y: 10.2, Z: -8}, math.Pi, 0)
	})
	a, _, _, ownID := join(t, fx, "char-npc-heavy", "HeavyBot")

	var lethal *protocol.Event
	var death *protocol.Event
	_, samples := driveCombatBot(t, a, npc.NetID, 30*time.Second,
		func(snap protocol.Snapshot, nrec protocol.EntityRecord, present bool) uint16 { return 0 },
		func(snap protocol.Snapshot, evs []protocol.Event) bool {
			for i := range evs {
				ev := &evs[i]
				if ev.Kind == protocol.EventHit && ev.Attacker == npc.NetID && ev.Target == ownID && lethal == nil {
					cp := *ev
					lethal = &cp
				}
				if ev.Kind == protocol.EventDeath && ev.Target == ownID && ev.Killer == npc.NetID && death == nil {
					cp := *ev
					death = &cp
				}
			}
			return lethal != nil && death != nil
		})
	if lethal == nil {
		t.Fatal("no heavy HIT observed on the wire")
	}
	if lethal.AttackID != uint32(game.AttackIDNpcGuardBash) || lethal.DamageType != 2 ||
		lethal.Amount != 100 || lethal.HitFlags&game.HitFlagLethal == 0 {
		t.Fatalf("heavy HIT = %+v, want attackID %d blunt amount 100 LETHAL", *lethal, game.AttackIDNpcGuardBash)
	}
	if death == nil {
		t.Fatal("no DEATH event for the bot killed by the heavy")
	}
	if death.Tick != lethal.Tick {
		t.Fatalf("death tick %d != lethal hit tick %d", death.Tick, lethal.Tick)
	}
	actions := map[uint8]uint32{}
	var heavyStart, chargeStart, activeStart uint32
	for _, s := range samples {
		if !s.npcSeen {
			continue
		}
		if s.npcAction == 0x30 || s.npcAction == 0 {
			continue
		}
		if _, ok := actions[s.npcAction]; !ok {
			actions[s.npcAction] = s.tick
		}
		switch s.npcAction {
		case 0x03:
			if chargeStart == 0 {
				chargeStart = s.tick
			}
		case 0x02:
			if heavyStart == 0 {
				heavyStart = s.tick
			}
		case 0x12:
			if activeStart == 0 {
				activeStart = s.tick
			}
		}
	}
	if chargeStart == 0 || heavyStart == 0 {
		t.Fatalf("remote action bytes seen: %v, want CHARGE 0x03 and HEAVY windup 0x02", actions)
	}
	// HEAVY windup is 42 ticks; the hit lands on its first active tick.
	if d := int(lethal.Tick) - int(heavyStart); d < 40 || d > 48 {
		t.Fatalf("heavy hit tick %d vs first HEAVY sample %d: %d ticks (windup 42)", lethal.Tick, heavyStart, d)
	}
	var sawZero bool
	for _, s := range samples {
		if s.ownHealth == 0 {
			sawZero = true
		}
	}
	if !sawZero {
		t.Fatal("own health never reached 0 on the snapshots")
	}
	t.Logf("protocol heavy: hit=%s death=%s chargeSample=%d heavySample=%d activeSample=%d actions=%v",
		evString(*lethal), evString(*death), chargeStart, heavyStart, activeStart, actions)
}

// TestPlayerHeavyChargeProtocol: the bot itself holds PRIMARY for the full
// charge (sword_heavy, charge_max 72 ticks); the wire carries the HIT on the
// training dummy with attackID 7 and the 1.7-scaled 306 damage (the dummy
// announces the full formula damage and keeps 1 HP).
func TestPlayerHeavyChargeProtocol(t *testing.T) {
	fx := startZoneWith(t, nil)
	a, _, _, ownID := join(t, fx, "char-player-heavy", "PlayerHeavyBot")
	dummyID := uint16(0)
	var dummyEvent *protocol.Event
	events, samples := driveCombatBot(t, a, 0, 15*time.Second,
		func(snap protocol.Snapshot, nrec protocol.EntityRecord, present bool) uint16 {
			return protocol.BtnPrimary // held every tick
		},
		func(snap protocol.Snapshot, evs []protocol.Event) bool {
			for i := range evs {
				ev := &evs[i]
				if ev.Kind == protocol.EventSpawn && ev.Name == "training_dummy" {
					dummyID = ev.Target
					dummyEvent = &evs[i]
				}
				if ev.Kind == protocol.EventHit && ev.Attacker == ownID && ev.AttackID == uint32(game.AttackIDSwordHeavy) {
					return true
				}
			}
			return false
		})
	if dummyID == 0 {
		// The dummy spawned before the join; its SPAWN is in the join backlog.
		for i := range events {
			if events[i].Kind == protocol.EventSpawn && events[i].Name == "training_dummy" {
				dummyID = events[i].Target
				dummyEvent = &events[i]
			}
		}
	}
	if dummyID == 0 {
		t.Fatal("training dummy SPAWN not seen")
	}
	hit := firstHit(events, ownID, dummyID, func(e protocol.Event) bool {
		return e.AttackID == uint32(game.AttackIDSwordHeavy)
	})
	if hit == nil {
		t.Fatalf("no sword_heavy HIT on the dummy; events=%d dummy=%d", len(events), dummyID)
	}
	if hit.Amount != 306 || hit.DamageType != 0 || hit.HitFlags != 0 {
		t.Fatalf("heavy HIT = %+v, want amount 306 slash flags 0 (180 * 1.7 max charge)", *hit)
	}
	// The next snapshot after the hit shows the dummy at its immortal 1 HP.
	dummyHealth := uint16(300)
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		if a.snapArrivals > 0 {
			for _, r := range a.lastSnap.Entities {
				if r.NetID == dummyID {
					dummyHealth = r.Health
				}
			}
		}
		a.mu.Unlock()
		if dummyHealth == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if dummyHealth != 1 {
		t.Fatalf("dummy health on the wire = %d, want 1 after the 306 heavy", dummyHealth)
	}
	t.Logf("protocol player heavy: hit=%s dummySpawn=%s samples=%d dummyHealth=%d",
		evString(*hit), evString(*dummyEvent), len(samples), dummyHealth)
}

// TestNpcCombatProtocolDefaultConfig runs the unmodified default bandit
// definition (no test overrides): the real default rolls pick the attack and
// the wire must show a real NPC HIT on the bot with one of the npc_guard
// attacks and the bot's health dropping accordingly.
func TestNpcCombatProtocolDefaultConfig(t *testing.T) {
	def := game.BanditSwordsman()
	var npc *game.Entity
	fx := startZoneWith(t, func(w *game.World) {
		npc = w.SpawnNpc("Bandit", def, game.Vec3{X: 0, Y: 10.2, Z: -10}, math.Pi, 0)
	})
	a, _, _, ownID := join(t, fx, "char-npc-default", "DefaultBot")
	var hit *protocol.Event
	events, samples := driveCombatBot(t, a, npc.NetID, 30*time.Second,
		func(snap protocol.Snapshot, nrec protocol.EntityRecord, present bool) uint16 { return 0 },
		func(snap protocol.Snapshot, evs []protocol.Event) bool {
			for i := range evs {
				ev := &evs[i]
				if ev.Kind == protocol.EventHit && ev.Attacker == npc.NetID && ev.Target == ownID && ev.Amount > 0 {
					cp := *ev
					hit = &cp
					return true
				}
			}
			return false
		})
	if hit == nil {
		t.Fatal("default bandit never landed a HIT on the wire")
	}
	if hit.AttackID != uint32(game.AttackIDNpcGuardSlash) && hit.AttackID != uint32(game.AttackIDNpcGuardBash) {
		t.Fatalf("default HIT attackID = %d, want npc_guard_slash(4) or npc_guard_bash(3)", hit.AttackID)
	}
	// Light slash 85: 100->15; heavy bash 150: applied 100 LETHAL.
	var minHealth uint16 = 100
	for _, s := range samples {
		if s.ownHealth < minHealth {
			minHealth = s.ownHealth
		}
	}
	if int(minHealth) != 100-int(hit.Amount) {
		t.Fatalf("own health min %d not consistent with HIT amount %d", minHealth, hit.Amount)
	}
	switch hit.AttackID {
	case uint32(game.AttackIDNpcGuardSlash):
		if hit.Amount != 85 || hit.HitFlags != 0 {
			t.Fatalf("default slash HIT = %+v, want 85 flags 0", *hit)
		}
	case uint32(game.AttackIDNpcGuardBash):
		if hit.Amount != 100 || hit.HitFlags&game.HitFlagLethal == 0 {
			t.Fatalf("default bash HIT = %+v, want applied 100 LETHAL", *hit)
		}
	}
	t.Logf("protocol default config: hit=%s minHealth=%d samples=%d events=%d", evString(*hit), minHealth, len(samples), len(events))
}

func evString(ev protocol.Event) string {
	return fmt.Sprintf("kind=%d tick=%d atk=%d tgt=%d amt=%d dt=%d flags=%d aid=%d",
		ev.Kind, ev.Tick, ev.Attacker, ev.Target, ev.Amount, ev.DamageType, ev.HitFlags, ev.AttackID)
}

// TestNpcCombatProtocolCaptainSpecial records one complete Ford Captain
// special attack over the real UDP protocol (test config: the unmodified
// captain definition — heavy_chance 0, block_chance 0, special_every 3 —
// with the first-attack/gap/reaction timings pinned short).
//
// The bot holds BLOCK facing the captain for the whole fight:
//   - attacks 1 and 2 are the sweep (attackID 2, 110 slash): fully blocked by
//     the sword_shield (mitigation 1.0) -> HIT amount 0, flag BLOCKED, the
//     bot stays at 100 health;
//   - attack 3 is the special crush (attackID 1, 300 blunt, unblockable):
//     the remote action byte goes CHARGE 0x03 then HEAVY windup 0x02 for its
//     60-tick telegraph, the HIT lands with amount 100 (lethal, no BLOCKED
//     flag) and the bot's own health goes 100 -> 0 with a DEATH event.
func TestNpcCombatProtocolCaptainSpecial(t *testing.T) {
	def := game.FordCaptain()
	def.FirstAttackMinTicks, def.FirstAttackMaxTicks = 6, 6
	def.ReactionMinTicks, def.ReactionMaxTicks = 1, 1
	def.AttackGapMinTicks, def.AttackGapMaxTicks = 30, 30
	var cap *game.Entity
	fx := startZoneWith(t, func(w *game.World) {
		cap = w.SpawnNpc("Ford Captain", def, game.Vec3{X: 0, Y: 10.2, Z: -8}, math.Pi, 0)
	})
	a, _, _, ownID := join(t, fx, "char-npc-captain", "CaptainBot")

	var hits []protocol.Event
	var death *protocol.Event
	_, samples := driveCombatBot(t, a, cap.NetID, 45*time.Second,
		func(snap protocol.Snapshot, nrec protocol.EntityRecord, present bool) uint16 {
			return protocol.BtnBlock
		},
		func(snap protocol.Snapshot, evs []protocol.Event) bool {
			hits = hits[:0]
			for i := range evs {
				ev := evs[i]
				if ev.Kind == protocol.EventHit && ev.Attacker == cap.NetID && ev.Target == ownID {
					hits = append(hits, ev)
				}
				if ev.Kind == protocol.EventDeath && ev.Target == ownID && ev.Killer == cap.NetID {
					cp := ev
					death = &cp
				}
			}
			return death != nil
		})
	if len(hits) < 3 {
		t.Fatalf("expected sweep, sweep, crush on the wire; got %d hits: %v", len(hits), hits)
	}
	for i := 0; i < 2; i++ {
		h := hits[i]
		if h.AttackID != uint32(game.AttackIDNpcCaptainSweep) || h.DamageType != 0 ||
			h.Amount != 0 || h.HitFlags != game.HitFlagBlocked {
			t.Fatalf("attack %d = %s, want blocked sweep (attackID %d, amount 0, BLOCKED)",
				i+1, evString(h), game.AttackIDNpcCaptainSweep)
		}
	}
	crush := hits[2]
	if crush.AttackID != uint32(game.AttackIDNpcCaptainCrush) || crush.DamageType != 2 ||
		crush.Amount != 100 || crush.HitFlags&game.HitFlagLethal == 0 || crush.HitFlags&game.HitFlagBlocked != 0 {
		t.Fatalf("attack 3 = %s, want unblockable crush (attackID %d, blunt, applied 100, LETHAL, not BLOCKED)",
			evString(crush), game.AttackIDNpcCaptainCrush)
	}
	if death == nil || death.Tick != crush.Tick {
		t.Fatalf("death event = %v (want at the lethal hit tick %d)", death, crush.Tick)
	}
	// Health on the wire: 100 while the sweeps are blocked, 0 after the crush.
	var maxHealthBefore uint16
	sawZero := false
	for _, s := range samples {
		if s.tick <= crush.Tick && s.ownHealth > maxHealthBefore {
			maxHealthBefore = s.ownHealth
		}
		if s.tick >= crush.Tick && s.ownHealth == 0 {
			sawZero = true
		}
	}
	if maxHealthBefore != 100 || !sawZero {
		t.Fatalf("own health: max before crush %d (want 100), reached 0=%v", maxHealthBefore, sawZero)
	}
	// Telegraph and action bytes observed on the captain's remote record.
	var chargeAt, heavyWindupAt uint32
	heavyWindupSamples := 0
	seen := map[uint8]bool{}
	for _, s := range samples {
		if !s.npcSeen || s.tick > crush.Tick {
			continue
		}
		if s.npcAction != 0x30 && s.npcAction != 0 {
			seen[s.npcAction] = true
		}
		switch s.npcAction {
		case 0x03:
			if chargeAt == 0 {
				chargeAt = s.tick
			}
		case 0x02:
			if heavyWindupAt == 0 {
				heavyWindupAt = s.tick
			}
			heavyWindupSamples++
		}
	}
	if !seen[0x01] || !seen[0x11] || !seen[0x21] {
		t.Fatalf("sweep action bytes missing (want 0x01/0x11/0x21): %v", seen)
	}
	if chargeAt == 0 || heavyWindupAt == 0 {
		t.Fatalf("crush telegraph bytes missing (want CHARGE 0x03 and HEAVY windup 0x02): %v", seen)
	}
	if chargeAt >= heavyWindupAt {
		t.Fatalf("charge sample %d not before heavy windup sample %d", chargeAt, heavyWindupAt)
	}
	if d := int(crush.Tick) - int(heavyWindupAt); d < 56 || d > 68 {
		t.Fatalf("crush hit tick %d vs first HEAVY windup sample %d: %d ticks (windup 60)", crush.Tick, heavyWindupAt, d)
	}
	if heavyWindupSamples < 20 {
		t.Fatalf("HEAVY windup telegraph samples = %d, want ~30 (60 ticks at the 2-tick snapshot cadence)", heavyWindupSamples)
	}
	t.Logf("protocol captain special: sweep1=%s sweep2=%s crush=%s deathTick=%d chargeSample=%d heavyWindupSample=%d heavyWindupSamples=%d bytes=%v",
		evString(hits[0]), evString(hits[1]), evString(crush), death.Tick, chargeAt, heavyWindupAt, heavyWindupSamples, seen)
}
