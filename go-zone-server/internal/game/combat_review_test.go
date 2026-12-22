package game

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/tangfire/tickfire/protocol"
)

// M6-4 §A: review regressions for the M6-3C/3D delivery, targeting the gaps
// the existing tests did not pin: simultaneous lethal hits in one tick (one
// settlement, applied-only contribution), late active-window hits on a
// corpse, token recovery when a holder dies, and duplicate reward callbacks.
func TestReviewSimultaneousKillLateHitTokensAndDuplicateReward(t *testing.T) {
	t.Run("same-tick lethal hits settle once with applied contribution", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		w.InstanceID = "review-a#1"
		a := highHealth(identify(w.SpawnPlayer("A", SideVardheim, Vec3{X: -0.5, Z: -2}, math.Pi, 0), "cr_a", "u_a", "c_a"))
		b := highHealth(identify(w.SpawnPlayer("B", SideVardheim, Vec3{X: 0.5, Z: -2}, math.Pi, 0), "cr_b", "u_b", "c_b"))
		c := highHealth(identify(w.SpawnPlayer("C", SideVardheim, Vec3{X: 0, Z: -2}, math.Pi, 0), "cr_c", "u_c", "c_c"))
		guard := w.SpawnNpc("Hollow Guard", HollowGuard(), Vec3{0, 0, 0}, 0, 0)
		guard.Health = 50 // below one 90-damage light: the killing hit is applied-capped at 50
		fake, _ := startKillSink(t, w, true, func() [][]string {
			return [][]string{{"cr_a", "cr_b", "cr_c"}}
		})
		w.DrainEvents()
		const tick = uint32(100)
		// A and B swing at the same tick; A (lower net id) resolves first.
		swingingEntity(a, LightCombo[0], tick)
		swingingEntity(b, LightCombo[0], tick)
		w.resolveHits(tick)
		evs := w.DrainEvents()
		hits, deaths, kills := 0, 0, 0
		for _, ev := range evs {
			switch ev.Kind {
			case protocol.EventHit:
				hits++
				if ev.Attacker != a.NetID || ev.Target != guard.NetID || ev.Amount != 50 || ev.HitFlags&HitFlagLethal == 0 {
					t.Fatalf("simultaneous hit event = %+v, want A applied 50 LETHAL only", ev)
				}
			case protocol.EventDeath:
				deaths++
			case protocol.EventKill:
				kills++
			}
		}
		// Health keeps the slice's raw subtraction (overkill may go negative),
		// while the event/contribution use the applied amount (50).
		if !guard.Dead || guard.Health > 0 || guard.Health != 50-90 || hits != 1 || deaths != 1 || kills != 1 {
			t.Fatalf("same-tick kill: dead=%v hp=%d hits=%d deaths=%d kills=%d, want dead/-40/1/1/1",
				guard.Dead, guard.Health, hits, deaths, kills)
		}
		// Contribution counts APPLIED damage only: A 50 (>= 10% of 300 = 30),
		// B dealt no applied damage in this life and never acted -> only A is
		// eligible and paid.
		waitFake(t, fake, 5*time.Second, "single settlement", func(f *fakeNakama) bool {
			return len(f.grants) == 1 && len(f.events) == 1
		})
		fake.mu.Lock()
		if fake.grants[0].CharacterID != "c_a" || fake.grants[0].XP != 40 || fake.grants[0].Gold != 2 {
			t.Fatalf("same-tick grant = %+v, want only A 40/2", fake.grants[0])
		}
		if fake.xp[charKey("u_b", "c_b")] != 0 {
			t.Fatalf("overkill attacker B was credited: %+v", fake.xp)
		}
		fake.mu.Unlock()

		// A late active-window hit after the death tick does nothing.
		swingingEntity(c, LightCombo[0], tick+1)
		w.resolveHits(tick + 1)
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit || ev.Kind == protocol.EventDeath || ev.Kind == protocol.EventKill {
				t.Fatalf("late hit after death emitted %+v", ev)
			}
		}
		if guard.Health != 50-90 || w.Deaths() != 1 {
			t.Fatalf("late hit changed state: hp=%d deaths=%d", guard.Health, w.Deaths())
		}

		// Duplicate reward callback reuses grant/event ids: deduped, no double pay.
		fake.mu.Lock()
		dupesBefore := fake.duplicates
		fake.mu.Unlock()
		w.onNPCKill(a, guard, tick)
		waitFake(t, fake, 4*time.Second, "duplicate reward dedupe", func(f *fakeNakama) bool {
			return f.duplicates >= dupesBefore+1
		})
		fake.mu.Lock()
		if fake.xp[charKey("u_a", "c_a")] != 40 || fake.gold[charKey("u_a", "c_a")] != 2 {
			t.Fatalf("duplicate callback double paid: %d/%d", fake.xp[charKey("u_a", "c_a")], fake.gold[charKey("u_a", "c_a")])
		}
		fake.mu.Unlock()
	})

	t.Run("token recovers when a holder dies mid-fight", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		p := highHealth(w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, 0}, 0, 0))
		def := forcedNpcDef(HollowGuard(), "light", 30)
		def.LeashRadius = 60
		positions := []Vec3{{0, 0, -2}, {1.732, 0, 1}, {-1.732, 0, 1}}
		guards := make([]*Entity, 0, 3)
		for _, pos := range positions {
			guards = append(guards, w.SpawnNpc("Hollow Guard", def, pos, yawToward(pos, p.Char.Pos), 0))
		}
		killer := highHealth(identify(w.SpawnPlayer("K", SideSolmarch, Vec3{8, 0, 8}, 0, 0), "cr_k", "u_k", "c_k"))
		w.DrainEvents()
		// Reach the full two-token state.
		var holder *Entity
		for tick := uint32(1); tick <= 600 && holder == nil; tick++ {
			w.Step(tick, map[uint16]Input{})
			w.DrainEvents()
			if len(w.npcTokens[p.NetID]) == NpcMaxTokensPerTarget {
				for _, g := range guards {
					if g.Npc.tokenTarget == p.NetID && !g.Dead {
						holder = g
						break
					}
				}
			}
		}
		if holder == nil {
			t.Fatal("never reached two token holders")
		}
		// Kill the holder: its claim is released immediately.
		holder.Health = 1
		holder.Combat.Action = ActionNone
		holder.Npc.State = NpcCombat
		killTick := w.Tick + 1
		w.applyHit(killer, holder, LightCombo[0], killTick)
		w.DrainEvents()
		if !holder.Dead {
			t.Fatal("token holder did not die")
		}
		for _, h := range w.npcTokens[p.NetID] {
			if h.npc == holder.NetID {
				t.Fatalf("dead holder %d still in token table", holder.NetID)
			}
		}
		// The waiting guard reclaims the free slot (back to 2 live holders,
		// never including the dead one) and all surviving guards attack.
		recovered := false
		end := w.Tick + 120
		for tick := w.Tick + 1; tick <= end; tick++ {
			w.Step(tick, map[uint16]Input{})
			w.DrainEvents()
			if len(w.npcTokens[p.NetID]) == NpcMaxTokensPerTarget {
				ok := true
				for _, h := range w.npcTokens[p.NetID] {
					if e := w.Entity(h.npc); e == nil || e.Dead {
						ok = false
					}
				}
				if ok {
					recovered = true
					break
				}
			}
		}
		if !recovered {
			t.Fatalf("token slot not recovered after holder death: %+v", w.npcTokens[p.NetID])
		}
		if got := fmt.Sprintf("%d", len(guards)); got != "3" {
			t.Fatal("unreachable")
		}
	})
}
