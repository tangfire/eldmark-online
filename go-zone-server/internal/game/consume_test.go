package game

import (
	"testing"
)

func TestConsumableConfirmationHealEffectAndRollback(t *testing.T) {
	// --- Accepted potion_health: effect is deferred until Nakama confirms,
	// then potion_regen heals in pulses exactly once.
	w := NewWorld(DefaultArena())
	p := w.SpawnPlayer("Drinker", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	p.UserID, p.CharacterID, p.CharRef = "u1", "c1", "cr1"
	p.MaxHealth, p.Health = 100, 40
	var events []ConsumeEvent
	w.SetConsumeSink(func(ev ConsumeEvent) { events = append(events, ev) })
	if !w.ApplyCombatSnapshot(p.NetID, CombatSnapshot{
		UserID: "u1", CharacterID: "c1", CharRef: "cr1", Version: 1,
		Consumables: [2]int{1, 1},
		Stats:       CombatStats{PhysicalArmor: 393, ElementalArmor: 347, DamageScale: 1.0, Level: 1},
	}) {
		t.Fatal("snapshot rejected")
	}
	if p.Combat.chargesOf(0) != 1 || p.Combat.chargesOf(1) != 1 {
		t.Fatalf("charges from snapshot = %d/%d, want 1/1", p.Combat.chargesOf(0), p.Combat.chargesOf(1))
	}
	for tick := uint32(1); tick <= 50; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[p.NetID] = Input{Tick: tick, Buttons: btnConsum1}
		}
		w.Step(tick, in)
		if tick == 36 {
			if len(events) != 0 || p.Combat.chargesOf(0) != 1 {
				t.Fatalf("consume fired before commit tick: events=%d charges=%d", len(events), p.Combat.chargesOf(0))
			}
		}
		if tick == 37 {
			if len(events) != 1 {
				t.Fatalf("commit events = %d, want 1", len(events))
			}
			ev := events[0]
			if ev.ItemDefID != "potion_health" || ev.UserID != "u1" || ev.CharacterID != "c1" ||
				ev.CharRef != "cr1" || ev.Slot != 0 || ev.EventID == "" {
				t.Fatalf("consume event = %+v", ev)
			}
			// Before confirmation: charge reserved, cooldown set, no effect.
			if p.Combat.chargesOf(0) != 0 || p.Combat.ConsumableReadyTick != 37+1200 {
				t.Fatalf("local reserve: charges=%d ready=%d", p.Combat.chargesOf(0), p.Combat.ConsumableReadyTick)
			}
			if p.Health != 40 || FindStatus(p, StatusIDPotionRegen) != nil || w.PendingConsumes() != 1 {
				t.Fatalf("effect applied before confirmation: health=%d status=%+v pending=%d",
					p.Health, FindStatus(p, StatusIDPotionRegen), w.PendingConsumes())
			}
			// Confirmation applies the potion_regen status once.
			if !w.ConfirmConsume(ev.EventID, true, false, tick) {
				t.Fatal("ConfirmConsume did not find pending event")
			}
			if w.ConfirmConsume(ev.EventID, true, false, tick) {
				t.Fatal("duplicate confirmation applied twice")
			}
			eff := FindStatus(p, StatusIDPotionRegen)
			if eff == nil || eff.AnchorTick != 37 || eff.SourceID != p.NetID || w.PendingConsumes() != 0 {
				t.Fatalf("potion_regen after confirm = %+v pending=%d", eff, w.PendingConsumes())
			}
		}
		if tick == 66 && p.Health != 40 {
			t.Fatalf("healed before first pulse: %d", p.Health)
		}
		if tick == 67 && p.Health != 90 {
			t.Fatalf("first heal pulse: health=%d, want 90", p.Health)
		}
		if tick == 97 && p.Health != 100 {
			t.Fatalf("second heal pulse: health=%d, want 100", p.Health)
		}
	}
	if confirmed, rejected := w.ConsumeCounters(); confirmed != 1 || rejected != 0 {
		t.Fatalf("consume counters = %d/%d, want 1/0", confirmed, rejected)
	}

	// --- Rejected consumption: no effect, charge and cooldown rolled back,
	// the player can try again and a new event is created.
	w2 := NewWorld(DefaultArena())
	p2 := w2.SpawnPlayer("Drinker", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	p2.UserID, p2.CharacterID, p2.CharRef = "u2", "c2", "cr2"
	p2.MaxHealth, p2.Health = 100, 40
	var events2 []ConsumeEvent
	w2.SetConsumeSink(func(ev ConsumeEvent) { events2 = append(events2, ev) })
	w2.ApplyCombatSnapshot(p2.NetID, CombatSnapshot{
		UserID: "u2", CharacterID: "c2", CharRef: "cr2", Version: 1,
		Consumables: [2]int{1, 0},
		Stats:       CombatStats{PhysicalArmor: 393, ElementalArmor: 347, DamageScale: 1.0, Level: 1},
	})
	var firstEvent string
	for tick := uint32(1); tick <= 45; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[p2.NetID] = Input{Tick: tick, Buttons: btnConsum1}
		}
		w2.Step(tick, in)
		if tick == 37 {
			if len(events2) != 1 {
				t.Fatalf("events = %d", len(events2))
			}
			firstEvent = events2[0].EventID
			if p2.Combat.chargesOf(0) != 0 {
				t.Fatal("charge not reserved before reject")
			}
			if !w2.ConfirmConsume(firstEvent, false, false, tick) {
				t.Fatal("reject confirmation not found")
			}
			if p2.Combat.chargesOf(0) != 1 || p2.Combat.ConsumableReadyTick != 0 {
				t.Fatalf("rollback state: charges=%d ready=%d, want 1/0",
					p2.Combat.chargesOf(0), p2.Combat.ConsumableReadyTick)
			}
			if p2.Health != 40 || FindStatus(p2, StatusIDPotionRegen) != nil || w2.PendingConsumes() != 0 {
				t.Fatalf("rejected consume applied effect: health=%d status=%+v",
					p2.Health, FindStatus(p2, StatusIDPotionRegen))
			}
		}
	}
	// Retry at tick 60: new cast, new event id, accepted this time.
	accepted2 := false
	for tick := uint32(46); tick <= 100; tick++ {
		in := map[uint16]Input{}
		if tick == 60 {
			in[p2.NetID] = Input{Tick: tick, Buttons: btnConsum1}
		}
		w2.Step(tick, in)
		if len(events2) == 2 && !accepted2 {
			if events2[1].EventID == firstEvent {
				t.Fatal("retry reused the rejected event id")
			}
			w2.ConfirmConsume(events2[1].EventID, true, false, tick)
			accepted2 = true
		}
	}
	if !accepted2 || FindStatus(p2, StatusIDPotionRegen) == nil {
		t.Fatalf("retry after rollback did not apply: events=%+v status=%+v",
			events2, FindStatus(p2, StatusIDPotionRegen))
	}
	if confirmed, rejected := w2.ConsumeCounters(); confirmed != 1 || rejected != 1 {
		t.Fatalf("retry counters = %d/%d, want 1/1", confirmed, rejected)
	}
}

func TestStaminaPotionConfirmationAndRollback(t *testing.T) {
	setup := func() (*World, *Entity, *[]ConsumeEvent) {
		w := NewWorld(DefaultArena())
		p := w.SpawnPlayer("Runner", SideVardheim, Vec3{0, 0, 0}, 0, 0)
		p.UserID, p.CharacterID, p.CharRef = "u3", "c3", "cr3"
		p.Combat.Stamina = 100
		p.Combat.StaminaRegenTick = 1_000_000
		p.Combat.Exhausted = true
		events := &[]ConsumeEvent{}
		w.SetConsumeSink(func(ev ConsumeEvent) { *events = append(*events, ev) })
		w.ApplyCombatSnapshot(p.NetID, CombatSnapshot{
			UserID: "u3", CharacterID: "c3", CharRef: "cr3", Version: 1,
			Consumables: [2]int{0, 1},
			Stats:       CombatStats{PhysicalArmor: 393, ElementalArmor: 347, DamageScale: 1.0, Level: 1},
		})
		return w, p, events
	}
	// Accepted: stamina stays reserved until confirmation, then restores 400.
	w, p, events := setup()
	for tick := uint32(1); tick <= 30; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[p.NetID] = Input{Tick: tick, Buttons: btnConsum2}
		}
		w.Step(tick, in)
		if tick == 24 {
			if len(*events) != 0 || p.Combat.Stamina != 100 {
				t.Fatalf("before commit tick24: events=%d stamina=%d", len(*events), p.Combat.Stamina)
			}
		}
		if tick == 25 {
			if len(*events) != 1 || (*events)[0].ItemDefID != "potion_stamina" || (*events)[0].Slot != 1 {
				t.Fatalf("stamina consume events = %+v", *events)
			}
			if p.Combat.Stamina != 100 || p.Combat.chargesOf(1) != 0 {
				t.Fatalf("stamina restored before confirm: stamina=%d charges=%d",
					p.Combat.Stamina, p.Combat.chargesOf(1))
			}
			w.ConfirmConsume((*events)[0].EventID, true, false, tick)
			if p.Combat.Stamina != 500 || p.Combat.Exhausted {
				t.Fatalf("after confirm: stamina=%d exhausted=%v, want 500/false",
					p.Combat.Stamina, p.Combat.Exhausted)
			}
		}
	}
	// Rejected: stamina unchanged, charge and cooldown restored.
	w2, p2, events2 := setup()
	for tick := uint32(1); tick <= 30; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in[p2.NetID] = Input{Tick: tick, Buttons: btnConsum2}
		}
		w2.Step(tick, in)
		if tick == 25 {
			w2.ConfirmConsume((*events2)[0].EventID, false, false, tick)
			if p2.Combat.Stamina != 100 || p2.Combat.chargesOf(1) != 1 ||
				p2.Combat.ConsumableReadyTick != 0 || !p2.Combat.Exhausted {
				t.Fatalf("rejected stamina rollback: stamina=%d charges=%d ready=%d exhausted=%v",
					p2.Combat.Stamina, p2.Combat.chargesOf(1), p2.Combat.ConsumableReadyTick, p2.Combat.Exhausted)
			}
		}
	}
}
