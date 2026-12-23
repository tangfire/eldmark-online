package game

import (
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

// M7-01 §C: Zone-side consume ordering and disconnect cleanup.
//   1. A snapshot fetched before the consume (or during its pending window)
//      must not roll back the optimistic charge reservation.
//   2. After a confirmed consume the Nakama Revision is a floor: an older
//      snapshot arriving late is rejected, while the post-consume snapshot
//      at the confirmed revision still applies.
//   3. Leaving the zone drops pending consumables so a late confirmation
//      cannot heal or roll back a different body.

func commitPotionConsume(t *testing.T, w *World, p *Entity, events *[]ConsumeEvent, tick uint32) {
	t.Helper()
	in := map[uint16]Input{}
	if tick == 1 {
		in[p.NetID] = Input{Tick: tick, Buttons: btnConsum1}
	}
	w.Step(tick, in)
}

func setupConsumeOrdering(t *testing.T, version int64, charges [2]int) (*World, *Entity, *[]ConsumeEvent) {
	t.Helper()
	w := NewWorld(DefaultArena())
	p := w.SpawnPlayer("Drinker", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	p.UserID, p.CharacterID, p.CharRef = "u1", "c1", "cr1"
	p.MaxHealth, p.Health = 100, 40
	events := &[]ConsumeEvent{}
	w.SetConsumeSink(func(ev ConsumeEvent) { *events = append(*events, ev) })
	if !w.ApplyCombatSnapshot(p.NetID, CombatSnapshot{
		UserID: "u1", CharacterID: "c1", CharRef: "cr1", Version: version,
		Consumables: charges,
		Stats:       CombatStats{PhysicalArmor: 393, ElementalArmor: 347, DamageScale: 1.0, Level: 1},
	}) {
		t.Fatal("initial snapshot rejected")
	}
	return w, p, events
}

func TestConsumeSnapshotOutOfOrderAndRevisionFloor(t *testing.T) {
	// --- Scenario A: a pre-consume snapshot (newer revision due to another
	// mutation) arrives while the consume confirmation is pending.
	w, p, events := setupConsumeOrdering(t, 10, [2]int{3, 2})
	for tick := uint32(1); tick <= 37; tick++ {
		commitPotionConsume(t, w, p, events, tick)
	}
	if len(*events) != 1 || p.Combat.chargesOf(0) != 2 || w.PendingConsumes() != 1 {
		t.Fatalf("commit: events=%d charges=%d pending=%d", len(*events), p.Combat.chargesOf(0), w.PendingConsumes())
	}
	ev := (*events)[0]
	pre := CombatSnapshot{
		UserID: "u1", CharacterID: "c1", CharRef: "cr1", Version: 11,
		Consumables: [2]int{3, 2},
		Stats:       CombatStats{PhysicalArmor: 393, ElementalArmor: 347, DamageScale: 1.0, Level: 1},
	}
	if !w.ApplyCombatSnapshot(p.NetID, pre) {
		t.Fatal("pre-consume snapshot (newer revision) rejected")
	}
	if p.Combat.chargesOf(0) != 2 {
		t.Fatalf("pending snapshot clobbered local reservation: charges=%d, want 2", p.Combat.chargesOf(0))
	}
	if !w.ConfirmConsumeWithRevision(ev.EventID, true, false, 12, 37) {
		t.Fatal("consume confirmation not found")
	}
	if p.Combat.chargesOf(0) != 2 || FindStatus(p, StatusIDPotionRegen) == nil {
		t.Fatalf("after confirm: charges=%d status=%+v", p.Combat.chargesOf(0), FindStatus(p, StatusIDPotionRegen))
	}
	// Older revision 11 is now below the floor (and already applied once).
	if w.ApplyCombatSnapshot(p.NetID, pre) {
		t.Fatal("stale revision 11 accepted after confirmed revision 12")
	}
	post := pre
	post.Version = 12
	post.Consumables = [2]int{2, 2}
	if !w.ApplyCombatSnapshot(p.NetID, post) {
		t.Fatal("post-consume snapshot revision 12 rejected")
	}
	if p.Stats.Version != 12 || p.Combat.chargesOf(0) != 2 {
		t.Fatalf("post snapshot: version=%d charges=%d", p.Stats.Version, p.Combat.chargesOf(0))
	}
	if w.ApplyCombatSnapshot(p.NetID, post) {
		t.Fatal("duplicate revision 12 applied twice")
	}
	if w.ConfirmConsumeWithRevision(ev.EventID, true, false, 12, 38) {
		t.Fatal("duplicate confirmation accepted")
	}
	if confirmed, rejected := w.ConsumeCounters(); confirmed != 1 || rejected != 0 || w.ConsumeStale() != 1 {
		t.Fatalf("counters confirmed=%d rejected=%d stale=%d, want 1/0/1", confirmed, rejected, w.ConsumeStale())
	}

	// --- Scenario B: no snapshot was applied between the local reservation
	// and the confirmation. A late pre-consume snapshot (revision 11 > the
	// entity's current snapshot revision 10) must be rejected by the floor,
	// not applied and then corrected later.
	w2, p2, events2 := setupConsumeOrdering(t, 10, [2]int{2, 1})
	for tick := uint32(1); tick <= 37; tick++ {
		commitPotionConsume(t, w2, p2, events2, tick)
	}
	if len(*events2) != 1 {
		t.Fatalf("scenario B events=%d", len(*events2))
	}
	ev2 := (*events2)[0]
	if !w2.ConfirmConsumeWithRevision(ev2.EventID, true, false, 12, 37) {
		t.Fatal("scenario B confirmation not found")
	}
	latePre := CombatSnapshot{
		UserID: "u1", CharacterID: "c1", CharRef: "cr1", Version: 11,
		Consumables: [2]int{2, 1},
		Stats:       CombatStats{PhysicalArmor: 393, ElementalArmor: 347, DamageScale: 1.0, Level: 1},
	}
	if w2.ApplyCombatSnapshot(p2.NetID, latePre) {
		t.Fatal("late pre-consume snapshot revision 11 accepted after confirmed revision 12")
	}
	if p2.Stats.Version != 10 || p2.Combat.chargesOf(0) != 1 {
		t.Fatalf("late pre snapshot changed state: version=%d charges=%d", p2.Stats.Version, p2.Combat.chargesOf(0))
	}
	post2 := latePre
	post2.Version = 12
	post2.Consumables = [2]int{1, 1}
	if !w2.ApplyCombatSnapshot(p2.NetID, post2) {
		t.Fatal("scenario B post-consume snapshot revision 12 rejected")
	}
	if p2.Stats.Version != 12 || p2.Combat.chargesOf(0) != 1 {
		t.Fatalf("scenario B post snapshot: version=%d charges=%d", p2.Stats.Version, p2.Combat.chargesOf(0))
	}
	t.Logf("consume ordering: pending guard kept charges=2; revision floor rejected stale 11 after confirmed 12; post snapshot applied once")
}

func TestConsumeDisconnectZoneSwitchCleanup(t *testing.T) {
	w, p, events := setupConsumeOrdering(t, 1, [2]int{1, 1})
	for tick := uint32(1); tick <= 37; tick++ {
		commitPotionConsume(t, w, p, events, tick)
	}
	if len(*events) != 1 || w.PendingConsumes() != 1 || p.Combat.chargesOf(0) != 0 {
		t.Fatalf("commit: events=%d pending=%d charges=%d", len(*events), w.PendingConsumes(), p.Combat.chargesOf(0))
	}
	ev := (*events)[0]
	// Zone switch / disconnect: the body leaves the old world while the
	// consume confirmation is still in flight.
	w.RemoveEntity(p.NetID, protocol.DespawnLeave)
	if w.PendingConsumes() != 0 || len(w.consumePre) != 0 {
		t.Fatalf("leave left pending consume state: pending=%d pre=%d", w.PendingConsumes(), len(w.consumePre))
	}
	if w.ConfirmConsumeWithRevision(ev.EventID, true, false, 2, 40) {
		t.Fatal("late confirmation resolved for a removed body")
	}
	if confirmed, rejected := w.ConsumeCounters(); confirmed != 0 || rejected != 0 || w.ConsumeStale() != 1 {
		t.Fatalf("removed body counters confirmed=%d rejected=%d stale=%d, want 0/0/1",
			confirmed, rejected, w.ConsumeStale())
	}

	// Rejoin in a new zone: Nakama's post-consume snapshot (revision 2)
	// reconciles the item count; the old event cannot heal the new body.
	w2 := NewWorld(DefaultArena())
	p2 := w2.SpawnPlayer("Drinker", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	p2.UserID, p2.CharacterID, p2.CharRef = "u1", "c1", "cr1"
	p2.MaxHealth, p2.Health = 100, 40
	events2 := &[]ConsumeEvent{}
	w2.SetConsumeSink(func(ev ConsumeEvent) { *events2 = append(*events2, ev) })
	if !w2.ApplyCombatSnapshot(p2.NetID, CombatSnapshot{
		UserID: "u1", CharacterID: "c1", CharRef: "cr1", Version: 2,
		Consumables: [2]int{0, 1},
		Stats:       CombatStats{PhysicalArmor: 393, ElementalArmor: 347, DamageScale: 1.0, Level: 1},
	}) {
		t.Fatal("rejoin snapshot rejected")
	}
	if p2.Combat.chargesOf(0) != 0 || p2.Combat.chargesOf(1) != 1 || p2.Health != 40 {
		t.Fatalf("rejoin state charges=%d/%d health=%d", p2.Combat.chargesOf(0), p2.Combat.chargesOf(1), p2.Health)
	}
	if w2.ConfirmConsumeWithRevision(ev.EventID, true, false, 2, 41) {
		t.Fatal("old-zone confirmation applied to the rejoined body")
	}
	if FindStatus(p2, StatusIDPotionRegen) != nil || w2.PendingConsumes() != 0 {
		t.Fatalf("old confirmation affected new body: status=%+v pending=%d", FindStatus(p2, StatusIDPotionRegen), w2.PendingConsumes())
	}
	t.Logf("disconnect/zone switch: pending consume dropped, late confirm stale=%d, rejoin snapshot reconciled charges 0/1",
		w.ConsumeStale()+w2.ConsumeStale())
}
