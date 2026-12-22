package e2e

import (
	"math"
	"testing"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/tickfire/protocol"
)

// yawToQ quantizes a look yaw to the wire u16 (PlayerInput._quantize_yaw).
func yawToQ(y float64) uint16 {
	w := math.Mod(y, 2*math.Pi)
	if w < 0 {
		w += 2 * math.Pi
	}
	q := int(math.Round(w/(2*math.Pi)*65536)) % 65536
	return uint16(q)
}

// aimYaw returns the look yaw whose forward (-sin,-cos) points from a to b.
func aimYaw(a, b game.Vec3) uint16 {
	dx, dz := b.X-a.X, b.Z-a.Z
	if math.Abs(dx) < 1e-9 && math.Abs(dz) < 1e-9 {
		return 0
	}
	return yawToQ(math.Atan2(-dx, -dz))
}

func horiz(a, b game.Vec3) float64 {
	dx, dz := a.X-b.X, a.Z-b.Z
	return math.Sqrt(dx*dx + dz*dz)
}

// TestNpcAggroDuelAndRespawnThroughWire is the server-side integration slice
// for M5 NPC AI: a bandit posted in the courtyard corner acquires the bot by
// sight, damages it, and dies under the bot's counterattacks; the spawner
// respawn brings it back with full health on the wire (DEATH + RESPAWN
// events observed by a real protocol client). The leash/return path is
// covered by the unit tests (TestNpcLeashReturnRegeneratedAndImmune).
func TestNpcAggroDuelAndRespawnThroughWire(t *testing.T) {
	post := game.Vec3{X: -14, Y: 10.2, Z: -14}
	def := game.BanditSwordsman()
	// Test overrides so a single bot can win the duel through the wire:
	// upstream values are1000 HP /0.5-1.2s gaps /120s respawn (asserted in
	// the unit tests); here a200 HP bandit with3s gaps and a2s respawn keep
	// the integration test inside a sane runtime, and its attack choice is
	// pinned to the light slash (M6-3C: the default rolls can pick a block
	// or the slow bash, which the test's short duel does not wait for).
	def.MaxHealth = 200
	def.AttackGapMinTicks = 180
	def.AttackGapMaxTicks = 180
	def.RespawnTicks = 120
	def.BlockChance, def.HeavyChance = 0, 0
	// Face the courtyard centre (yaw -3pi/4 forwards toward +X+Z).
	// Spawned BEFORE the actor goroutine starts (startZoneWith): mutating
	// the world from the test goroutine while the actor steps it is a
	// data race (M6-3A §D3: -race on internal/e2e reported it).
	var npc *game.Entity
	fx := startZoneWith(t, func(w *game.World) {
		npc = w.SpawnNpc("Bandit Swordsman", def, post, -3*math.Pi/4, 0)
	})

	a, _, _, _ := join(t, fx, "char-npc", "NpcBot")

	// Phase1: walk straight (spawn yaw faces -Z); the NPC's cone at the
	// corner covers this lane, it aggros and closes in.
	// Phase2: when it is in melee range, stand and swing (alternating
	// presses) until the DEATH event for the NPC arrives.
	// Phase3: retreat far beyond the leash and watch the NPC go home.
	deadline := time.Now().Add(25 * time.Second)
	pressSeq := 0
	sawHealthDrop := false
	npcDied := false
	var healthMin int = 100
	prevTick := uint32(0)

	for time.Now().Before(deadline) && !npcDied {
		a.mu.Lock()
		var snap protocol.Snapshot
		var haveSnap bool
		if a.snapArrivals > 0 {
			snap, haveSnap = a.lastSnap, true
		}
		died := false
		for _, e := range a.events {
			if e.Kind == protocol.EventDeath && e.Target == npc.NetID {
				died = true
			}
		}
		a.mu.Unlock()
		if !haveSnap {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		if died {
			npcDied = true
			break
		}
		if int(snap.Own.Health) < healthMin {
			healthMin = int(snap.Own.Health)
			sawHealthDrop = true
		}
		botPos := game.Vec3{X: float64(snap.Own.X), Y: float64(snap.Own.Y), Z: float64(snap.Own.Z)}
		npcPos := post
		for _, rec := range snap.Entities {
			if rec.NetID == npc.NetID {
				npcPos = game.Vec3{X: float64(rec.X), Y: float64(rec.Y), Z: float64(rec.Z)}
			}
		}
		close := horiz(botPos, npcPos) <= 2.2
		moveY := int8(127)
		if close {
			moveY = 0
		}
		pressSeq++
		var buttons uint16
		if close && pressSeq%2 == 0 {
			buttons = protocol.BtnPrimary
		}
		tick := snap.ServerTick + 8
		inputs := []protocol.Input{{Tick: tick, MoveY: moveY,
			Yaw: aimYaw(botPos, npcPos), Buttons: buttons}}
		if prevTick > 0 && prevTick < tick {
			inputs = append([]protocol.Input{{Tick: prevTick, MoveY: moveY,
				Yaw: inputs[0].Yaw, Buttons: buttons}}, inputs...)
		}
		if err := a.inputBatch(tick, inputs); err != nil {
			t.Fatalf("input batch: %v", err)
		}
		prevTick = tick
		a.mu.Lock()
		waitFor := a.snapArrivals
		a.mu.Unlock()
		for time.Now().Before(deadline) {
			a.mu.Lock()
			c := a.snapArrivals
			a.mu.Unlock()
			if c > waitFor {
				break
			}
			time.Sleep(3 * time.Millisecond)
		}
	}
	if !sawHealthDrop {
		t.Fatalf("bot never took damage from the NPC (healthMin=%d)", healthMin)
	}
	if !npcDied {
		t.Fatal("NPC never died under the bot's attacks")
	}

	// Respawn: respawn_base is overridden to120 ticks (2 s) for this test.
	respawnDeadline := time.Now().Add(5 * time.Second)
	respawned := false
	for time.Now().Before(respawnDeadline) && !respawned {
		a.mu.Lock()
		for _, e := range a.events {
			if e.Kind == protocol.EventRespawn && e.Target == npc.NetID {
				respawned = true
			}
		}
		a.mu.Unlock()
		if !respawned {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !respawned {
		t.Fatal("no RESPAWN event for the NPC")
	}

	// The respawned NPC is whole again (snapshot health back at max).
	healthDeadline := time.Now().Add(3 * time.Second)
	restored := false
	for time.Now().Before(healthDeadline) && !restored {
		a.mu.Lock()
		if a.snapArrivals > 0 {
			for _, rec := range a.lastSnap.Entities {
				if rec.NetID == npc.NetID && rec.Health == 200 {
					restored = true
				}
			}
		}
		a.mu.Unlock()
		if !restored {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !restored {
		t.Fatal("respawned NPC health not restored in snapshots")
	}
	t.Logf("npc e2e: healthMin=%d died+respawned, attacks_started=%d",
		healthMin, fx.world.AttacksStarted())
}
