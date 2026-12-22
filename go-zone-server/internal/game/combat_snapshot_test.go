package game

import (
	"math"
	"testing"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/auth"
	"github.com/tangfire/tickfire/zone"
)

// M6-4 §E: authoritative combat snapshot applied to the player entity.

func snapshotPlayer(w *World, name, userID, charID, charRef string, pos Vec3, yaw float64) *Entity {
	e := w.SpawnPlayer(name, SideSolmarch, pos, yaw, 0)
	e.UserID, e.CharacterID, e.CharRef = userID, charID, charRef
	return e
}

func TestApplyCombatSnapshotStatsVersionAndIdentity(t *testing.T) {
	w := NewWorld(DefaultArena())
	atk := w.SpawnPlayer("Atk", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	tgt := snapshotPlayer(w, "Twin", "u1", "c1", "cr1", Vec3{0, 0, -2}, math.Pi)
	tgt.MaxHealth, tgt.Health = 100_000, 100_000
	w.DrainEvents()
	light := LightCombo[0]

	// Default slice: no snapshot -> reference armor 393/347, 90 damage.
	if tgt.Stats.PhysicalArmor != 393 || tgt.Stats.ElementalArmor != 347 || tgt.Stats.DamageScale != 1.0 {
		t.Fatalf("default stats = %+v", tgt.Stats)
	}
	if dmg := hitDamage(w, atk, tgt, light, 10); dmg != 90 {
		t.Fatalf("default hit = %d, want 90", dmg)
	}

	// Snapshot with cloth vest + helm (393+91 physical, 347+146 elemental),
	// level 2 and revision 5.
	snap := CombatSnapshot{
		UserID: "u1", CharacterID: "c1", CharRef: "cr1", Version: 5,
		Stats: CombatStats{
			PhysicalArmor: 484, ElementalArmor: 493,
			DamageScale: 1.0, Level: 2,
		},
	}
	if !w.ApplyCombatSnapshot(tgt.NetID, snap) {
		t.Fatal("valid snapshot rejected")
	}
	if tgt.Stats.PhysicalArmor != 484 || tgt.Stats.ElementalArmor != 493 ||
		tgt.Stats.Level != 2 || tgt.Stats.Version != 5 {
		t.Fatalf("applied stats = %+v", tgt.Stats)
	}
	// 90 * (1000+393)/(1000+484) = 84.49 -> 84.
	if dmg := hitDamage(w, atk, tgt, light, 20); dmg != 84 {
		t.Fatalf("armored hit = %d, want 84", dmg)
	}

	// Stale revision and duplicate revision never overwrite newer stats.
	stale := snap
	stale.Version = 4
	stale.Stats.PhysicalArmor = 393
	if w.ApplyCombatSnapshot(tgt.NetID, stale) {
		t.Fatal("stale snapshot applied over a newer version")
	}
	if tgt.Stats.PhysicalArmor != 484 || tgt.Stats.Version != 5 {
		t.Fatalf("stale overwrote stats: %+v", tgt.Stats)
	}
	if w.ApplyCombatSnapshot(tgt.NetID, snap) {
		t.Fatal("duplicate snapshot version applied twice")
	}

	// Newer snapshot: resistance 300 permille slash -> 84 * 0.7 = 58.8 -> 59.
	next := snap
	next.Version = 6
	next.Stats.Resistances[0] = 300
	if !w.ApplyCombatSnapshot(tgt.NetID, next) {
		t.Fatal("newer snapshot rejected")
	}
	if dmg := hitDamage(w, atk, tgt, light, 30); dmg != 59 {
		t.Fatalf("resisted hit = %d, want 59", dmg)
	}

	// Identity scoping: a snapshot for another user/character/charref is
	// rejected even when the display name matches.
	other := next
	other.Version = 99
	other.Stats.PhysicalArmor = 9999
	other.UserID = "u2"
	if w.ApplyCombatSnapshot(tgt.NetID, other) {
		t.Fatal("snapshot for another user applied")
	}
	other = next
	other.Version = 99
	other.CharacterID = "c2"
	if w.ApplyCombatSnapshot(tgt.NetID, other) {
		t.Fatal("snapshot for another character applied")
	}
	other = next
	other.Version = 99
	other.CharRef = "cr2"
	if w.ApplyCombatSnapshot(tgt.NetID, other) {
		t.Fatal("snapshot for another charref applied")
	}
	if tgt.Stats.PhysicalArmor != 484 || tgt.Stats.Version != 6 {
		t.Fatalf("rejected snapshots changed stats: %+v", tgt.Stats)
	}

	// Same display name, different character: only the addressed entity changes.
	twin := snapshotPlayer(w, "Twin", "u2", "c2", "cr2", Vec3{0, 0, -2}, math.Pi)
	if !w.ApplyCombatSnapshot(twin.NetID, CombatSnapshot{
		UserID: "u2", CharacterID: "c2", CharRef: "cr2", Version: 1,
		Stats: CombatStats{PhysicalArmor: 500, ElementalArmor: 400, DamageScale: 1.0, Level: 1},
	}) {
		t.Fatal("twin snapshot rejected")
	}
	if twin.Stats.PhysicalArmor != 500 || tgt.Stats.PhysicalArmor != 484 {
		t.Fatalf("same-name isolation: twin=%+v target=%+v", twin.Stats, tgt.Stats)
	}
	// Non-player entities never accept player snapshots.
	npc := w.SpawnNpc("Hollow Guard", HollowGuard(), Vec3{5, 0, 0}, 0, 0)
	if w.ApplyCombatSnapshot(npc.NetID, next) {
		t.Fatal("snapshot applied to an NPC")
	}
}

func hitDamage(w *World, atk, tgt *Entity, attack *AttackDef, tick uint32) int {
	w.DrainEvents()
	w.applyHitAt(atk, tgt, attack, tick, atk.Char.Pos, tgt.Char.Pos, tgt.Char.Yaw)
	for _, ev := range w.DrainEvents() {
		if ev.Kind == 1 && ev.Target == tgt.NetID {
			return int(ev.Amount)
		}
	}
	return -1
}

func TestApplyCombatSnapshotWeaponsAndSwap(t *testing.T) {
	w := NewWorld(DefaultArena())
	p := snapshotPlayer(w, "Archer", "u3", "c3", "cr3", Vec3{0, 0, 0}, 0)
	if p.Combat.Weapon.CatalogID != 6 || p.Combat.AltWeapon != nil {
		t.Fatalf("default weapon = %+v alt=%v", p.Combat.Weapon, p.Combat.AltWeapon)
	}
	// Sword + bow snapshot: primary 6, alt 1.
	if !w.ApplyCombatSnapshot(p.NetID, CombatSnapshot{
		UserID: "u3", CharacterID: "c3", CharRef: "cr3", Version: 2,
		PrimaryWeapon: 6, AltWeapon: 1,
		Stats: CombatStats{PhysicalArmor: 393, ElementalArmor: 347, DamageScale: 1.0, Level: 1},
	}) {
		t.Fatal("weapon snapshot rejected")
	}
	if p.Combat.Weapon == nil || p.Combat.Weapon.CatalogID != 6 ||
		p.Combat.AltWeapon == nil || p.Combat.AltWeapon.CatalogID != 1 {
		t.Fatalf("weapons after snapshot: primary=%+v alt=%+v", p.Combat.Weapon, p.Combat.AltWeapon)
	}
	// Real input swap: the swap action starts immediately and the bow is in
	// hand while the swap animation locks the action for 24 ticks.
	w.Step(1, map[uint16]Input{p.NetID: {Tick: 1, Buttons: btnSwapWpn}})
	if p.Combat.Action != ActionSwap || p.Combat.Weapon.CatalogID != 1 ||
		p.Combat.AltWeapon.CatalogID != 6 {
		t.Fatalf("swap: action=%v primary=%d alt=%d", p.Combat.Action,
			p.Combat.Weapon.CatalogID, p.Combat.AltWeapon.CatalogID)
	}
	for tick := uint32(2); tick <= 25; tick++ {
		w.Step(tick, map[uint16]Input{})
	}
	if p.Combat.Action != ActionNone || p.Combat.Weapon.CatalogID != 1 {
		t.Fatalf("swap did not settle: action=%v primary=%d", p.Combat.Action, p.Combat.Weapon.CatalogID)
	}

	// Bow-only snapshot: primary 1, no alternate.
	if !w.ApplyCombatSnapshot(p.NetID, CombatSnapshot{
		UserID: "u3", CharacterID: "c3", CharRef: "cr3", Version: 3,
		PrimaryWeapon: 1, AltWeapon: 0,
		Stats: CombatStats{PhysicalArmor: 393, ElementalArmor: 347, DamageScale: 1.0, Level: 1},
	}) {
		t.Fatal("bow snapshot rejected")
	}
	if p.Combat.Weapon.CatalogID != 1 || p.Combat.AltWeapon != nil {
		t.Fatalf("bow-only weapons: primary=%+v alt=%+v", p.Combat.Weapon, p.Combat.AltWeapon)
	}
}

func TestAdapterJoinHookQueueAndStepApplication(t *testing.T) {
	w := NewWorld(DefaultArena())
	adapter := NewAdapter(w, []SpawnPoint{{Pos: Vec3{0, 0, 0}, Yaw: 0}})
	var hooked []CombatSnapshotTarget
	adapter.SetCombatSnapshotHook(func(t CombatSnapshotTarget) { hooked = append(hooked, t) })
	id, ok := adapter.Join(1, zone.Identity{
		UserID: "u9", CharacterID: "cr9", CharacterName: "Nin",
		AppData: auth.EncodeAppData("c9", 1),
	})
	if !ok {
		t.Fatal("join failed")
	}
	e := w.Entity(uint16(id))
	if len(hooked) != 1 || hooked[0].NetID != e.NetID || hooked[0].UserID != "u9" ||
		hooked[0].CharacterID != "c9" || hooked[0].CharRef != "cr9" {
		t.Fatalf("join hook targets = %+v", hooked)
	}
	if targets := adapter.CombatSnapshotTargets(); len(targets) != 1 ||
		targets[0].UserID != "u9" || targets[0].CharacterID != "c9" {
		t.Fatalf("roster targets = %+v", targets)
	}
	// Queue a newer snapshot then an older one (out of order arrival):
	// Step applies the newer and the older is rejected by the version guard.
	adapter.QueueCombatSnapshot(e.NetID, CombatSnapshot{
		UserID: "u9", CharacterID: "c9", CharRef: "cr9", Version: 7,
		Stats: CombatStats{PhysicalArmor: 500, ElementalArmor: 400, DamageScale: 1.0, Level: 3},
	})
	adapter.QueueCombatSnapshot(e.NetID, CombatSnapshot{
		UserID: "u9", CharacterID: "c9", CharRef: "cr9", Version: 6,
		Stats: CombatStats{PhysicalArmor: 420, ElementalArmor: 380, DamageScale: 1.0, Level: 2},
	})
	adapter.Step(2, nil, nil)
	if e.Stats.PhysicalArmor != 500 || e.Stats.Level != 3 || e.Stats.Version != 7 {
		t.Fatalf("step-applied stats = %+v", e.Stats)
	}
	// Leave removes the target from the roster.
	adapter.Leave(id, 0)
	if targets := adapter.CombatSnapshotTargets(); len(targets) != 0 {
		t.Fatalf("roster after leave = %+v", targets)
	}
}
