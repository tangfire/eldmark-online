package game

import (
	"fmt"
	"math"
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

// M6-3C §C behaviour tests: the production World.Step path drives the NPC
// brain, the shared action machine, hit resolution, defense and events.

// forcedNpcDef derives a definition with deterministic attack choices:
//   - "light":  never blocks or charges,
//   - "heavy":  always the heavy (charge + launch),
//   - "block":  always raises the shield,
//   - "special": never blocks or charges (captains use special_every).
func forcedNpcDef(base NpcDefinition, mode string, gap int) NpcDefinition {
	def := base
	def.FirstAttackMinTicks, def.FirstAttackMaxTicks = 6, 6
	def.ReactionMinTicks, def.ReactionMaxTicks = 1, 1
	def.AttackGapMinTicks, def.AttackGapMaxTicks = gap, gap
	switch mode {
	case "light":
		def.BlockChance, def.HeavyChance = 0, 0
	case "heavy":
		def.BlockChance, def.HeavyChance = 0, 1
	case "block":
		def.BlockChance, def.HeavyChance = 1, 1
	case "special":
		def.BlockChance, def.HeavyChance = 0, 0
	}
	return def
}

type hitRec struct {
	tick uint32
	ev   EventBody
}

// stepCollect advances the world for [from,to] ticks with the given inputs
// (nil = neutral) and collects HIT events.
func stepCollect(w *World, from, to uint32, inputs map[uint16]Input) []hitRec {
	var hits []hitRec
	for tick := from; tick <= to; tick++ {
		in := map[uint16]Input{}
		for id, v := range inputs {
			v.Tick = tick
			in[id] = v
		}
		w.Step(tick, in)
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit {
				hits = append(hits, hitRec{tick: tick, ev: ev})
			}
		}
	}
	return hits
}

func TestNpcLightAttackThroughStep(t *testing.T) {
	w := NewWorld(DefaultArena())
	def := forcedNpcDef(HollowGuard(), "light", 600)
	npc := w.SpawnNpc("Hollow Guard", def, Vec3{0, 0, 0}, 0, 0)
	player := w.SpawnPlayer("P1", SideVardheim, Vec3{0, 0, -2}, math.Pi, 0)
	w.DrainEvents()

	var hits []hitRec
	var startTick uint32
	var sawWindup, sawActive, sawRecovery bool
	windupByte := ActionByteAtTest(ActionLight, PhaseWindup, 0)
	activeByte := ActionByteAtTest(ActionLight, PhaseActive, 0)
	recoveryByte := ActionByteAtTest(ActionLight, PhaseRecovery, 0)
	for tick := uint32(1); tick <= 160; tick++ {
		w.Step(tick, map[uint16]Input{})
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Attacker == npc.NetID {
				hits = append(hits, hitRec{tick, ev})
			}
		}
		if npc.Combat.Action == ActionLight && startTick == 0 {
			startTick = tick
			if tick != npc.Combat.ActionTick {
				t.Fatalf("light started at %d but ActionTick=%d", tick, npc.Combat.ActionTick)
			}
			if npc.Combat.Attack != attackNpcHollowSwipe {
				t.Fatalf("weapon npc_hollow must swing swipe, got %v", npc.Combat.Attack)
			}
		}
		if npc.Combat.Action == ActionLight {
			for _, r := range w.EntityRecords(player.NetID) {
				if r.NetID != npc.NetID {
					continue
				}
				switch {
				case tick < startTick+uint32(attackNpcHollowSwipe.ActiveFrom()):
					if r.Action != windupByte {
						t.Errorf("tick %d action byte 0x%02x, want windup 0x%02x", tick, r.Action, windupByte)
					}
					sawWindup = true
				case tick < startTick+uint32(attackNpcHollowSwipe.ActiveTo()):
					if r.Action != activeByte {
						t.Errorf("tick %d action byte 0x%02x, want active 0x%02x", tick, r.Action, activeByte)
					}
					sawActive = true
				default:
					if r.Action != recoveryByte {
						t.Errorf("tick %d action byte 0x%02x, want recovery 0x%02x", tick, r.Action, recoveryByte)
					}
					sawRecovery = true
				}
			}
		}
	}
	if startTick == 0 {
		t.Fatal("NPC never started the swiping light attack")
	}
	if !sawWindup || !sawActive || !sawRecovery {
		t.Fatalf("action byte phases not all observed: windup=%v active=%v recovery=%v", sawWindup, sawActive, sawRecovery)
	}
	if len(hits) != 1 {
		t.Fatalf("hits = %d, want exactly one per attack: %+v", len(hits), hits)
	}
	h := hits[0]
	wantTick := startTick + uint32(attackNpcHollowSwipe.WindupTicks)
	if h.tick != wantTick {
		t.Fatalf("hit tick = %d, want first active tick %d", h.tick, wantTick)
	}
	if h.ev.Amount != 70 || h.ev.DamageType != 0 || h.ev.AttackID != uint32(AttackIDNpcHollowSwipe) || h.ev.HitFlags != 0 {
		t.Fatalf("hit event = %+v, want 70 dmg slash attackID %d flags 0", h.ev, AttackIDNpcHollowSwipe)
	}
	if player.Health != 30 {
		t.Fatalf("player health = %d, want 30 (100-70 swipe)", player.Health)
	}
	if npc.Combat.Stamina != CombatStaminaMax {
		t.Fatalf("light attack spent stamina: %d", npc.Combat.Stamina)
	}
	// Idle action byte is the original NONE | PHASE_NONE.
	for _, r := range w.EntityRecords(player.NetID) {
		if r.NetID == npc.NetID && r.Action != ActionByteAtTest(ActionNone, PhaseNone, 0) {
			t.Fatalf("idle action byte = 0x%02x, want 0x30", r.Action)
		}
	}
	// Token released once the attack ends (track_attack on the next think).
	end := startTick + uint32(attackNpcHollowSwipe.TotalTicks())
	if npc.Combat.Action != ActionNone {
		t.Fatalf("attack did not end at %d", end)
	}
	stepCollect(w, 161, 161, nil)
	if npc.Npc.tokenTarget != 0 {
		t.Fatalf("token target kept after the attack: %d", npc.Npc.tokenTarget)
	}
	if holders := w.npcTokens[player.NetID]; len(holders) != 0 {
		t.Fatalf("token still held after the attack: %+v", holders)
	}
	if w.AttacksStarted() != 1 {
		t.Fatalf("attacksStarted = %d, want 1", w.AttacksStarted())
	}
}

// ActionByteAtTest builds the expected wire byte from its parts.
func ActionByteAtTest(action CombatAction, phase, step int) uint8 {
	return uint8(action&15) | uint8(phase&3)<<4 | uint8(step&3)<<6
}

func TestNpcHeavyChargeReleaseDamageAndStamina(t *testing.T) {
	w := NewWorld(DefaultArena())
	def := forcedNpcDef(BanditSwordsman(), "heavy", 600)
	npc := w.SpawnNpc("Bandit", def, Vec3{0, 0, 0}, 0, 0)
	player := w.SpawnPlayer("P1", SideVardheim, Vec3{0, 0, -2}, math.Pi, 0)
	w.DrainEvents()

	heavy := attackNpcGuardBash
	var hits []hitRec
	var lightAt, chargeAt, heavyAt uint32
	chargeTicksAtLaunch := -1
	staminaAtLaunch := -1
	for tick := uint32(1); tick <= 140; tick++ {
		w.Step(tick, map[uint16]Input{})
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Attacker == npc.NetID {
				hits = append(hits, hitRec{tick, ev})
			}
		}
		switch npc.Combat.Action {
		case ActionLight:
			if lightAt == 0 {
				lightAt = tick
			}
		case ActionCharge:
			if chargeAt == 0 {
				chargeAt = tick
			}
		case ActionHeavy:
			if heavyAt == 0 {
				heavyAt = tick
				chargeTicksAtLaunch = npc.Combat.ChargeTicks
				staminaAtLaunch = npc.Combat.Stamina
			}
		}
	}
	if lightAt == 0 || chargeAt == 0 || heavyAt == 0 {
		t.Fatalf("missing phases: light=%d charge=%d heavy=%d", lightAt, chargeAt, heavyAt)
	}
	// Hold-to-heavy: PRIMARY held CombatHoldToHeavyTicks ticks converts the
	// light into the charge; press_until = press + charge_min + 1 releases it.
	// The press tick sets PrimaryHeld=1; tick+7 reaches hold_to_heavy=8.
	if chargeAt-lightAt != uint32(CombatHoldToHeavyTicks-1) {
		t.Fatalf("charge started %d ticks after the press, want %d", chargeAt-lightAt, CombatHoldToHeavyTicks-1)
	}
	wantRelease := lightAt + uint32(heavy.ChargeMinTicks) + 1
	if heavyAt != wantRelease {
		t.Fatalf("heavy launched at %d, want %d", heavyAt, wantRelease)
	}
	if chargeTicksAtLaunch != heavy.ChargeMinTicks+1 {
		t.Fatalf("charge ticks = %d, want %d", chargeTicksAtLaunch, heavy.ChargeMinTicks+1)
	}
	if len(hits) != 1 {
		t.Fatalf("hits = %d, want 1: %+v", len(hits), hits)
	}
	h := hits[0]
	if h.tick != heavyAt+uint32(heavy.WindupTicks) {
		t.Fatalf("heavy hit tick = %d, want %d", h.tick, heavyAt+uint32(heavy.WindupTicks))
	}
	if h.ev.AttackID != uint32(AttackIDNpcGuardBash) || h.ev.DamageType != 2 {
		t.Fatalf("heavy event attack/type = %d/%d, want %d/2", h.ev.AttackID, h.ev.DamageType, AttackIDNpcGuardBash)
	}
	if h.ev.Amount != 100 || h.ev.HitFlags&HitFlagLethal == 0 {
		t.Fatalf("heavy event = %+v, want 100 applied lethal", h.ev)
	}
	if !player.Dead || player.Health > 0 {
		t.Fatalf("player should be dead from the 150 bash: dead=%v health=%d", player.Dead, player.Health)
	}
	if staminaAtLaunch != CombatStaminaMax-heavy.StaminaCost {
		t.Fatalf("npc stamina at launch = %d, want %d", staminaAtLaunch, CombatStaminaMax-heavy.StaminaCost)
	}
	if got := ComputeDamageFormula(heavy.BaseDamage, heavy.ChargeMinTicks+1, heavy.ChargeMinTicks,
		heavy.ChargeMaxTicks, heavy.ChargeDamageScale, false, false, 0, 0, 0).Damage; got != 150 {
		t.Fatalf("bash formula damage = %d, want 150", got)
	}
	// The charge and heavy phases carry their own action bytes.
	if b := ActionByteAtTest(ActionCharge, PhaseWindup, 0); b != 0x03 {
		t.Fatalf("CHARGE byte = 0x%02x", b)
	}
}

func TestPlayerHeavyChargeScalingAndEarlyRelease(t *testing.T) {
	// Full charge: hold PRIMARY until charge_max_ticks; the heavy launches
	// with ChargeTicks = charge_max and the 1.7 scale of sword_heavy.
	w := NewWorld(DefaultArena())
	attacker := w.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	dummy := w.SpawnDummy(Vec3{0, 0, -2}, math.Pi, 0)
	w.DrainEvents()
	heavy := attackSwordHeavy
	var hits []hitRec
	for tick := uint32(1); tick <= 110; tick++ {
		in := map[uint16]Input{}
		if tick <= 80 {
			in = map[uint16]Input{attacker.NetID: {Tick: tick, Buttons: btnPrimary}}
		}
		w.Step(tick, in)
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Attacker == attacker.NetID {
				hits = append(hits, hitRec{tick, ev})
			}
		}
	}
	if len(hits) != 1 {
		t.Fatalf("full-charge hits = %d, want 1", len(hits))
	}
	h := hits[0]
	wantRaw := ComputeDamageFormula(heavy.BaseDamage, heavy.ChargeMaxTicks, heavy.ChargeMinTicks,
		heavy.ChargeMaxTicks, heavy.ChargeDamageScale, false, false, 0, 0, 0).Damage
	if wantRaw != 306 {
		t.Fatalf("sword_heavy max charge formula = %d, want 306 (180*1.7)", wantRaw)
	}
	if h.ev.AttackID != uint32(AttackIDSwordHeavy) {
		t.Fatalf("attack id = %d, want %d", h.ev.AttackID, AttackIDSwordHeavy)
	}
	if h.ev.Amount != uint16(wantRaw) {
		t.Fatalf("dummy announces full formula %d, got %d", wantRaw, h.ev.Amount)
	}
	if dummy.Health != 1 {
		t.Fatalf("immortal dummy health = %d, want 1", dummy.Health)
	}
	if got := attacker.Combat.ChargeTicks; got != heavy.ChargeMaxTicks {
		t.Fatalf("ChargeTicks = %d, want %d", got, heavy.ChargeMaxTicks)
	}

	// Early release: the charge waits for the minimum and launches with the
	// minimum charge (factor 1.0 -> 180).
	w2 := NewWorld(DefaultArena())
	a2 := w2.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	d2 := w2.SpawnDummy(Vec3{0, 0, -2}, math.Pi, 0)
	w2.DrainEvents()
	var hits2 []hitRec
	var launched uint32
	for tick := uint32(1); tick <= 80; tick++ {
		in := map[uint16]Input{}
		if tick >= 1 && tick <= 10 {
			in = map[uint16]Input{a2.NetID: {Tick: tick, Buttons: btnPrimary}}
		}
		w2.Step(tick, in)
		for _, ev := range w2.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Attacker == a2.NetID {
				hits2 = append(hits2, hitRec{tick, ev})
			}
		}
		if launched == 0 && a2.Combat.Action == ActionHeavy {
			launched = tick
		}
	}
	if launched == 0 {
		t.Fatal("early release never launched the heavy")
	}
	if launched != 1+uint32(heavy.ChargeMinTicks) {
		t.Fatalf("early release launched at %d, want press+charge_min = %d", launched, 1+heavy.ChargeMinTicks)
	}
	if a2.Combat.ChargeTicks != heavy.ChargeMinTicks {
		t.Fatalf("early ChargeTicks = %d, want %d", a2.Combat.ChargeTicks, heavy.ChargeMinTicks)
	}
	if len(hits2) != 1 || hits2[0].ev.Amount != uint16(heavy.BaseDamage) {
		t.Fatalf("early heavy hit = %+v, want 180", hits2)
	}
	if d2.Health != 300-heavy.BaseDamage {
		t.Fatalf("dummy health = %d, want %d", d2.Health, 300-heavy.BaseDamage)
	}
}

func TestBlockDirectionMitigationAndGuardBreak(t *testing.T) {
	setup := func(base NpcDefinition, weapon *WeaponDef, tick uint32) (*World, *Entity, *Entity) {
		w := NewWorld(DefaultArena())
		atk := w.SpawnPlayer("Atk", SideVardheim, Vec3{0, 0, 0}, 0, 0)
		def := base
		if weapon != nil {
			def.Weapon = weapon
		}
		npc := w.SpawnNpc("Def", def, Vec3{0, 0, -1.5}, math.Pi /* faces +Z, toward atk */, 0)
		npc.Combat.Action = ActionBlock
		npc.Combat.ActionTick = tick
		npc.Combat.Attack = nil
		npc.Combat.Stamina = CombatStaminaMax
		w.DrainEvents()
		return w, atk, npc
	}
	light := LightCombo[0] // 90 slash
	const tick = uint32(100)

	t.Run("front guard mitigation 1.0", func(t *testing.T) {
		w, atk, npc := setup(HollowGuard(), weaponNpcGuard, tick)
		w.applyHitAt(atk, npc, light, tick, atk.Char.Pos, npc.Char.Pos, npc.Char.Yaw)
		evs := w.DrainEvents()
		if npc.Health != 300 || npc.Combat.Stamina != 1000-90 {
			t.Fatalf("guard block: health=%d stamina=%d, want 300 / 910", npc.Health, npc.Combat.Stamina)
		}
		if len(evs) != 1 || evs[0].Amount != 0 || evs[0].HitFlags != HitFlagBlocked {
			t.Fatalf("hit event = %+v, want amount 0 flags BLOCKED", evs)
		}
	})
	t.Run("front hollow mitigation 0.9", func(t *testing.T) {
		w, atk, npc := setup(HollowGuard(), nil, tick)
		w.applyHitAt(atk, npc, light, tick, atk.Char.Pos, npc.Char.Pos, npc.Char.Yaw)
		evs := w.DrainEvents()
		// 90 * 0.9 = 81 absorbed, stamina cost 81, 9 through.
		if npc.Health != 300-9 || npc.Combat.Stamina != 1000-81 {
			t.Fatalf("hollow block: health=%d stamina=%d, want 291 / 919", npc.Health, npc.Combat.Stamina)
		}
		if len(evs) != 1 || evs[0].Amount != 9 || evs[0].HitFlags != HitFlagBlocked {
			t.Fatalf("hit event = %+v, want amount 9 flags BLOCKED", evs)
		}
	})
	t.Run("behind and side are not blocked", func(t *testing.T) {
		// The defender faces +Z (toward the origin): the -Z offset puts the
		// attacker behind it, which is both unblocked and a backstab crit.
		for _, tc := range []struct {
			off   Vec3
			dmg   int
			flags uint8
		}{
			{Vec3{0, 0, -1.5}, 135, HitFlagCritical},
			{Vec3{1.5, 0, 0}, 90, 0},
			{Vec3{-1.5, 0, 0}, 90, 0},
		} {
			w, atk, npc := setup(HollowGuard(), nil, tick)
			attPos := npc.Char.Pos.Add(tc.off)
			w.applyHitAt(atk, npc, light, tick, attPos, npc.Char.Pos, npc.Char.Yaw)
			evs := w.DrainEvents()
			if npc.Health != 300-tc.dmg || npc.Combat.Stamina != 1000 {
				t.Fatalf("off %v: health=%d stamina=%d, want %d / 1000", tc.off, npc.Health, npc.Combat.Stamina, 300-tc.dmg)
			}
			if len(evs) != 1 || evs[0].Amount != uint16(tc.dmg) || evs[0].HitFlags != tc.flags {
				t.Fatalf("off %v: hit event = %+v, want unblocked %d flags=%d", tc.off, evs, tc.dmg, tc.flags)
			}
		}
	})
	t.Run("block cone boundary", func(t *testing.T) {
		// Guard block_angle_deg 120 -> half cone 60 around forward +Z.
		for _, tc := range []struct {
			deg     float64
			blocked bool
		}{{59, true}, {61, false}} {
			rad := tc.deg * math.Pi / 180
			// direction from the target to the attacker: (sin, cos) from +Z
			attPos := Vec3{X: 1.5 * math.Sin(rad), Y: 0, Z: -1.5 + 1.5*math.Cos(rad)}
			w, atk, npc := setup(HollowGuard(), weaponNpcGuard, tick)
			if got := InFront(npc.Char.Pos, npc.Char.Yaw, attPos, 120); got != tc.blocked {
				t.Fatalf("InFront at %.0f deg = %v, want %v", tc.deg, got, tc.blocked)
			}
			w.applyHitAt(atk, npc, light, tick, attPos, npc.Char.Pos, npc.Char.Yaw)
			evs := w.DrainEvents()
			blocked := len(evs) == 1 && evs[0].HitFlags&HitFlagBlocked != 0
			if blocked != tc.blocked {
				t.Fatalf("at %.0f deg blocked=%v, want %v (event %+v)", tc.deg, blocked, tc.blocked, evs)
			}
		}
	})
	t.Run("stamina shortage guard break stun", func(t *testing.T) {
		w, atk, npc := setup(HollowGuard(), nil, tick)
		npc.Combat.Stamina = 40
		w.applyHitAt(atk, npc, light, tick, atk.Char.Pos, npc.Char.Pos, npc.Char.Yaw)
		evs := w.DrainEvents()
		// mitigated 81, cost 81 > 40: absorbed 81*40/81 = 40 of the 90 gross,
		// so 50 go through and the guard breaks.
		if npc.Health != 300-50 || npc.Combat.Stamina != 0 || !npc.Combat.Exhausted {
			t.Fatalf("guard break: health=%d stamina=%d exhausted=%v, want 250/0/true",
				npc.Health, npc.Combat.Stamina, npc.Combat.Exhausted)
		}
		if len(evs) != 1 || evs[0].Amount != 50 || evs[0].HitFlags != HitFlagBlocked|HitFlagGuardBreak {
			t.Fatalf("guard break event = %+v, want amount 50 BLOCKED|GUARD_BREAK", evs)
		}
		if npc.Combat.Action != ActionStun || npc.Combat.CCUntilTick != tick+CombatGuardBreakStunTicks {
			t.Fatalf("guard break control: action=%v until=%d, want STUN until %d",
				npc.Combat.Action, npc.Combat.CCUntilTick, tick+CombatGuardBreakStunTicks)
		}
	})
	t.Run("unblockable crush ignores the shield", func(t *testing.T) {
		w, atk, npc := setup(HollowGuard(), weaponNpcGuard, tick)
		w.applyHitAt(atk, npc, attackNpcCaptainCrush, tick, atk.Char.Pos, npc.Char.Pos, npc.Char.Yaw)
		var evs []EventBody
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit {
				evs = append(evs, ev)
			}
		}
		if npc.Combat.Stamina != 1000 || !npc.Dead {
			t.Fatalf("crush: stamina=%d dead=%v, want 1000 / dead", npc.Combat.Stamina, npc.Dead)
		}
		if len(evs) != 1 || evs[0].Amount != 300 || evs[0].HitFlags != HitFlagLethal {
			t.Fatalf("crush event = %+v, want amount 300 LETHAL only", evs)
		}
	})
	t.Run("elemental is not blocked", func(t *testing.T) {
		w, atk, npc := setup(HollowGuard(), weaponNpcGuard, tick)
		elemental := *light
		elemental.DamageType = 3
		w.applyHitAt(atk, npc, &elemental, tick, atk.Char.Pos, npc.Char.Pos, npc.Char.Yaw)
		evs := w.DrainEvents()
		if npc.Health != 210 || npc.Combat.Stamina != 1000 || len(evs) != 1 || evs[0].HitFlags != 0 {
			t.Fatalf("elemental hit: health=%d stamina=%d event=%+v", npc.Health, npc.Combat.Stamina, evs)
		}
	})
}

func TestPlayerBlockParryAndGuardBreakAgainstNpcAttack(t *testing.T) {
	slash := attackNpcGuardSlash // 85 slash, attackID 4
	newPair := func() (*World, *Entity, *Entity) {
		w := NewWorld(DefaultArena())
		// Player faces -Z (yaw 0); the NPC stands in front of the player.
		player := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, 0}, 0, 0)
		atk := w.SpawnPlayer("Atk", SideSolmarch, Vec3{0, 0, -1.5}, 0, 0)
		atk.Combat.SetWeapon(weaponNpcGuard)
		w.DrainEvents()
		return w, player, atk
	}

	t.Run("parry inside the window staggers the attacker", func(t *testing.T) {
		w, player, atk := newPair()
		const t0 = uint32(50)
		player.Combat.Step(Input{Tick: t0, Buttons: btnBlock}, true, t0, 0)
		if player.Combat.Action != ActionBlock || player.Combat.BlockParryAt != t0 {
			t.Fatalf("block edge did not open the parry window: %+v", player.Combat)
		}
		w.applyHitAt(atk, player, slash, t0+2, atk.Char.Pos, player.Char.Pos, player.Char.Yaw)
		evs := w.DrainEvents()
		if player.Health != 100 || player.Combat.Stamina != 1000 {
			t.Fatalf("parry damaged or drained the defender: health=%d stamina=%d", player.Health, player.Combat.Stamina)
		}
		if len(evs) != 1 || evs[0].Amount != 0 || evs[0].HitFlags != HitFlagParried {
			t.Fatalf("parry event = %+v, want amount 0 PARRIED", evs)
		}
		if atk.Combat.Action != ActionStagger || atk.Combat.CCUntilTick != t0+2+CombatParryStaggerTicks {
			t.Fatalf("attacker control: action=%v until=%d, want STAGGER until %d",
				atk.Combat.Action, atk.Combat.CCUntilTick, t0+2+CombatParryStaggerTicks)
		}
	})
	t.Run("inside window only the real edge parries", func(t *testing.T) {
		w, player, atk := newPair()
		const t0 = uint32(50)
		player.Combat.Step(Input{Tick: t0, Buttons: btnBlock}, true, t0, 0)
		// Window is ticks [t0, t0+6): a hit at t0+6 is a plain block.
		w.applyHitAt(atk, player, slash, t0+CombatParryWindowTicks, atk.Char.Pos, player.Char.Pos, player.Char.Yaw)
		evs := w.DrainEvents()
		if player.Health != 100 || player.Combat.Stamina != 1000-85 {
			t.Fatalf("plain block: health=%d stamina=%d, want 100 / 915", player.Health, player.Combat.Stamina)
		}
		if len(evs) != 1 || evs[0].Amount != 0 || evs[0].HitFlags != HitFlagBlocked {
			t.Fatalf("block event = %+v, want amount 0 BLOCKED", evs)
		}
	})
	t.Run("block edge within the parry cooldown does not parry", func(t *testing.T) {
		w, player, atk := newPair()
		const t0 = uint32(50)
		player.Combat.Step(Input{Tick: t0, Buttons: btnBlock}, true, t0, 0)
		// Lower and raise the shield again at t0+10 (< parry_ready_tick t0+30).
		player.Combat.Step(Input{Tick: t0 + 10, Buttons: 0}, true, t0+10, btnBlock)
		player.Combat.Step(Input{Tick: t0 + 11, Buttons: btnBlock}, true, t0+11, 0)
		if player.Combat.Action != ActionBlock || player.Combat.BlockParryAt != 0 {
			t.Fatalf("cooldown block must not open the parry window: %+v", player.Combat)
		}
		w.applyHitAt(atk, player, slash, t0+12, atk.Char.Pos, player.Char.Pos, player.Char.Yaw)
		evs := w.DrainEvents()
		if len(evs) != 1 || evs[0].HitFlags != HitFlagBlocked {
			t.Fatalf("event = %+v, want BLOCKED (no parry)", evs)
		}
	})
	t.Run("guard break stuns the blocking player", func(t *testing.T) {
		w, player, atk := newPair()
		const t0 = uint32(50)
		player.Combat.Step(Input{Tick: t0, Buttons: btnBlock}, true, t0, 0)
		// Outside the parry window, stamina below the 85 cost.
		player.Combat.Stamina = 50
		w.applyHitAt(atk, player, slash, t0+20, atk.Char.Pos, player.Char.Pos, player.Char.Yaw)
		evs := w.DrainEvents()
		// full absorb needs 85, only 50 available: 35 through, stamina 0.
		if player.Health != 100-35 || player.Combat.Stamina != 0 || !player.Combat.Exhausted {
			t.Fatalf("player guard break: health=%d stamina=%d exhausted=%v, want 65/0/true",
				player.Health, player.Combat.Stamina, player.Combat.Exhausted)
		}
		if len(evs) != 1 || evs[0].Amount != 35 || evs[0].HitFlags != HitFlagBlocked|HitFlagGuardBreak {
			t.Fatalf("event = %+v, want amount 35 BLOCKED|GUARD_BREAK", evs)
		}
		if player.Combat.Action != ActionStun || player.Combat.CCUntilTick != t0+20+CombatGuardBreakStunTicks {
			t.Fatalf("player control: action=%v until=%d", player.Combat.Action, player.Combat.CCUntilTick)
		}
	})
	t.Run("hit from behind is not blocked and backstabs", func(t *testing.T) {
		w, player, atk := newPair()
		player.MaxHealth, player.Health = 10_000, 10_000
		const t0 = uint32(50)
		player.Combat.Step(Input{Tick: t0, Buttons: btnBlock}, true, t0, 0)
		behind := Vec3{0, 0, 1.5}
		w.applyHitAt(atk, player, slash, t0+20, behind, player.Char.Pos, player.Char.Yaw)
		evs := w.DrainEvents()
		// 85 slash * 1.5 backstab crit = 127.5 -> 128, outside the block cone.
		if player.Health != 10_000-128 || player.Combat.Stamina != 1000 || len(evs) != 1 || evs[0].HitFlags != HitFlagCritical {
			t.Fatalf("back hit: health=%d stamina=%d event=%+v, want -128 CRITICAL", player.Health, player.Combat.Stamina, evs)
		}
	})
}

func TestHitWindowBoundariesAndMultiTarget(t *testing.T) {
	// light_1: windup 12, active 6 (rel 12..17), recovery 18.
	atk := LightCombo[0]
	if atk.ActiveFrom() != 12 || atk.ActiveTo() != 18 {
		t.Fatalf("sword_light_1 window = [%d,%d), want [12,18)", atk.ActiveFrom(), atk.ActiveTo())
	}
	w := NewWorld(DefaultArena())
	attacker := w.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	b := w.SpawnDummy(Vec3{0, 0, -2}, math.Pi, 0)
	c := w.SpawnDummy(Vec3{5, 0, 0}, math.Pi, 0) // out of range, moved in later
	w.DrainEvents()

	const start = uint32(1)
	var hits []hitRec
	step := func(tick uint32, btn bool) {
		in := map[uint16]Input{}
		if btn {
			in = map[uint16]Input{attacker.NetID: {Tick: tick, Buttons: btnPrimary}}
		}
		w.Step(tick, in)
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Attacker == attacker.NetID {
				hits = append(hits, hitRec{tick, ev})
			}
		}
	}
	// Before the active window: C is moved into the sector during the last
	// windup tick and must not be hit yet.
	step(start, true)
	for tick := start + 1; tick < start+uint32(atk.ActiveFrom()); tick++ {
		if tick == start+uint32(atk.ActiveFrom())-1 {
			c.Char.Pos = Vec3{0, 0, -2} // into the sector (behind B's spot is free)
			b.Char.Pos = Vec3{0, 0, -2.1}
		}
		step(tick, false)
	}
	if len(hits) != 0 {
		t.Fatalf("hit during windup: %+v", hits)
	}
	// First active tick: both targets in the sector are hit exactly once.
	step(start+uint32(atk.ActiveFrom()), false)
	if len(hits) != 2 {
		t.Fatalf("hits on the first active tick = %d, want 2 (multi-target): %+v", len(hits), hits)
	}
	for _, h := range hits {
		if h.ev.Amount != 90 || h.ev.AttackID != uint32(AttackIDSwordLight1) {
			t.Fatalf("multi-target hit = %+v", h.ev)
		}
	}
	// Last active tick (rel 17): the same targets are not hit again.
	lastActive := start + uint32(atk.ActiveTo()-1)
	for tick := start + uint32(atk.ActiveFrom()) + 1; tick <= lastActive; tick++ {
		step(tick, false)
	}
	if len(hits) != 2 {
		t.Fatalf("duplicate hit inside the active window: %d hits", len(hits))
	}
	// One tick after the active window: a fresh target moved into the sector
	// on that tick is not hit (the window is over).
	d := w.SpawnDummy(Vec3{0, 0, -2}, math.Pi, lastActive)
	w.DrainEvents()
	step(lastActive+1, false)
	for _, h := range hits {
		if h.ev.Target == d.NetID {
			t.Fatal("hit registered after the active window closed")
		}
	}
	if d.Health != 300 {
		t.Fatalf("target outside the window was hit: health=%d", d.Health)
	}

	// A target that only enters the sector on the LAST active tick is hit
	// there (inclusive end of the active window).
	w2 := NewWorld(DefaultArena())
	a2 := w2.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	late := w2.SpawnDummy(Vec3{5, 0, 0}, math.Pi, 0)
	w2.DrainEvents()
	var lateHit uint32
	for tick := uint32(1); tick <= 40; tick++ {
		in := map[uint16]Input{}
		if tick == 1 {
			in = map[uint16]Input{a2.NetID: {Tick: tick, Buttons: btnPrimary}}
		}
		if tick == 17 {
			late.Char.Pos = Vec3{0, 0, -2}
		}
		w2.Step(tick, in)
		for _, ev := range w2.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Target == late.NetID && lateHit == 0 {
				lateHit = tick
			}
		}
	}
	if lateHit != 17 {
		t.Fatalf("last-active-tick hit = %d, want 17", lateHit)
	}
}

// wallGeometry builds a single vertical world-blocking box (test walls).
func wallGeometry(center, half Vec3) *Geometry {
	return &Geometry{
		boxes: []orientedBox{{
			center:     center,
			axes:       [3]Vec3{{X: 1}, {Y: 1}, {Z: 1}},
			half:       half,
			vertical:   true,
			worldBlock: true,
			aabbMin:    center.Sub(half),
			aabbMax:    center.Add(half),
		}},
		// Flat floor at y=0 so movement (gravity/ground snap) can run on
		// this synthetic arena too.
		heightfield: &heightfieldDoc{Origin: [2]float64{-100, -100}, Step: 200, Width: 2, Depth: 2,
			Heights: []float64{0, 0, 0, 0}},
	}
}

// swingingEntity sets a player's combat state to the first active tick of a
// light attack (resolveHits is called directly, without movement ticks).
func swingingEntity(e *Entity, atk *AttackDef, tick uint32) {
	e.Combat.Action = ActionLight
	e.Combat.Attack = atk
	e.Combat.ActionTick = tick - uint32(atk.ActiveFrom())
	e.Combat.AttackID = uint32(atk.ID)
	e.Combat.HitTargets = map[uint16]bool{}
	e.Combat.ChargeTicks = 0
}

func TestMeleeOcclusionWallAndCrossFloor(t *testing.T) {
	light := LightCombo[0]
	const tick = uint32(100)

	t.Run("wall blocks the hit", func(t *testing.T) {
		w := NewWorld(Arena{FloorY: 0, Geometry: wallGeometry(Vec3{0, 2, -1}, Vec3{2, 2, 0.2})})
		atk := w.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0)
		target := w.SpawnPlayer("T", SideSolmarch, Vec3{0, 0, -2}, math.Pi, 0)
		swingingEntity(atk, light, tick)
		w.DrainEvents()
		w.resolveHits(tick)
		if target.Health != 100 || len(w.DrainEvents()) != 0 {
			t.Fatalf("hit through the wall: health=%d", target.Health)
		}
		if w.HitsResolved() != 0 {
			t.Fatalf("hitsResolved=%d, want 0", w.HitsResolved())
		}
	})
	t.Run("no wall lands the same hit", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		atk := w.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0)
		target := w.SpawnPlayer("T", SideSolmarch, Vec3{0, 0, -2}, math.Pi, 0)
		swingingEntity(atk, light, tick)
		w.DrainEvents()
		w.resolveHits(tick)
		if target.Health != 10 {
			t.Fatalf("open hit health=%d, want 10", target.Health)
		}
	})
	t.Run("cross-floor target is out of the height window", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		atk := w.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0)
		target := w.SpawnPlayer("T", SideSolmarch, Vec3{0, 3.35, -2}, math.Pi, 0)
		swingingEntity(atk, light, tick)
		w.DrainEvents()
		w.resolveHits(tick)
		if target.Health != 100 {
			t.Fatalf("hit a target 3.35 m above: health=%d", target.Health)
		}
	})
	t.Run("range edge", func(t *testing.T) {
		for _, tc := range []struct {
			dist float64
			hit  bool
		}{{2.95, true}, {3.1, false}} {
			w := NewWorld(DefaultArena())
			atk := w.SpawnPlayer("A", SideVardheim, Vec3{0, 0, 0}, 0, 0)
			target := w.SpawnPlayer("T", SideSolmarch, Vec3{0, 0, -tc.dist}, math.Pi, 0)
			swingingEntity(atk, light, tick)
			w.DrainEvents()
			w.resolveHits(tick)
			if got := target.Health < 100; got != tc.hit {
				t.Fatalf("dist %.2f: hit=%v, want %v", tc.dist, got, tc.hit)
			}
		}
	})
}

func TestNpcTokensCompetitionAndRelease(t *testing.T) {
	w := NewWorld(DefaultArena())
	player := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	player.MaxHealth, player.Health = 1_000_000, 1_000_000
	def := forcedNpcDef(HollowGuard(), "light", 30)
	def.LeashRadius = 60
	positions := []Vec3{{0, 0, -2}, {1.732, 0, 1}, {-1.732, 0, 1}}
	guards := make([]*Entity, 0, 3)
	for _, p := range positions {
		g := w.SpawnNpc("Hollow Guard", def, p, yawToward(p, player.Char.Pos), 0)
		guards = append(guards, g)
	}
	w.DrainEvents()
	maxTokens := 0
	attackers := map[uint16]int{}
	var sawWaiting bool
	for tick := uint32(1); tick <= 900; tick++ {
		w.Step(tick, map[uint16]Input{})
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Target == player.NetID {
				attackers[ev.Attacker]++
			}
		}
		n := len(w.npcTokens[player.NetID])
		if n > maxTokens {
			maxTokens = n
		}
		if n > NpcMaxTokensPerTarget {
			t.Fatalf("tick %d: %d tokens held on one target (max %d)", tick, n, NpcMaxTokensPerTarget)
		}
		// A guard holding no token while another one attacks is waiting.
		attacking := 0
		for _, g := range guards {
			if g.Combat.IsAttackAction() {
				attacking++
			}
		}
		if attacking > 0 && n == NpcMaxTokensPerTarget {
			for _, g := range guards {
				if g.Npc.tokenTarget == 0 && g.Npc.State == NpcCombat && !g.Combat.IsAttackAction() {
					sawWaiting = true
				}
			}
		}
	}
	if maxTokens != NpcMaxTokensPerTarget {
		t.Fatalf("max concurrent tokens = %d, want %d", maxTokens, NpcMaxTokensPerTarget)
	}
	if !sawWaiting {
		t.Fatal("never observed the third guard waiting for a token")
	}
	if len(attackers) != 3 {
		t.Fatalf("distinct attackers = %d (%v), want all 3 guards to get a turn", len(attackers), attackers)
	}

	// Death releases the claim and marks the body DEAD on the wire.
	var victim *Entity
	for _, g := range guards {
		if g.Npc.tokenTarget != 0 {
			victim = g
			break
		}
	}
	if victim == nil {
		// Claim one directly if the sampled tick found none.
		victim = guards[0]
		w.tryClaimNpcToken(player.NetID, victim.NetID, 900)
		victim.Npc.tokenTarget = player.NetID
	}
	victim.Health = 1
	killer := w.SpawnPlayer("Killer", SideSolmarch, Vec3{0, 0, -1}, 0, 900)
	w.applyHit(killer, victim, LightCombo[0], 900)
	for _, holders := range w.npcTokens {
		for _, h := range holders {
			if h.npc == victim.NetID {
				t.Fatalf("dead npc %d still holds a token", victim.NetID)
			}
		}
	}
	if victim.Npc.tokenTarget != 0 || !victim.Dead || victim.Combat.Action != ActionDead {
		t.Fatalf("dead npc state: token=%d dead=%v action=%v", victim.Npc.tokenTarget, victim.Dead, victim.Combat.Action)
	}
	for _, r := range w.EntityRecords(killer.NetID) {
		if r.NetID == victim.NetID && r.Action != ActionByteAtTest(ActionDead, PhaseNone, 0) {
			t.Fatalf("dead npc action byte = 0x%02x, want 0x38", r.Action)
		}
	}
}

func TestNpcTargetSwitchReleasesTokenAndPlaysToDeath(t *testing.T) {
	w := NewWorld(DefaultArena())
	def := forcedNpcDef(HollowGuard(), "light", 400)
	npc := w.SpawnNpc("Hollow Guard", def, Vec3{0, 0, 0}, 0, 0)
	a := w.SpawnPlayer("A", SideVardheim, Vec3{0, 0, -2}, 0, 0)
	b := w.SpawnPlayer("B", SideVardheim, Vec3{0.5, 0, -2.1}, 0, 0)
	b.MaxHealth, b.Health = 1_000_000, 1_000_000
	w.DrainEvents()

	// Let the NPC start its attack on A.
	var started uint32
	for tick := uint32(1); tick <= 80; tick++ {
		w.Step(tick, map[uint16]Input{})
		w.DrainEvents()
		if npc.Combat.IsAttackAction() {
			started = tick
			break
		}
	}
	if started == 0 {
		t.Fatal("NPC never started an attack")
	}
	if npc.Npc.targetID != a.NetID || npc.Npc.tokenTarget != a.NetID {
		t.Fatalf("token/target = %d/%d, want A=%d", npc.Npc.tokenTarget, npc.Npc.targetID, a.NetID)
	}
	// B builds a damage ledger big enough to beat A's stickiness + proximity.
	w.applyHit(b, npc, LightCombo[0], started+1)
	w.DrainEvents()
	// Next think (6-tick cadence) switches target even mid-attack and
	// releases A's token.
	next := started + 1
	for next%NpcThinkIntervalTicks != uint32(npc.NetID)%NpcThinkIntervalTicks || next <= started+1 {
		next++
	}
	w.Step(next, map[uint16]Input{})
	if npc.Npc.targetID != b.NetID {
		t.Fatalf("target = %d, want B=%d after B overtook the threat score", npc.Npc.targetID, b.NetID)
	}
	if npc.Npc.tokenTarget != 0 {
		t.Fatalf("old token target kept after switch: %d", npc.Npc.tokenTarget)
	}
	for _, h := range w.npcTokens[a.NetID] {
		if h.npc == npc.NetID {
			t.Fatal("stale claim on A after the target switch")
		}
	}
	// The attack in progress still resolves on A (it was already started),
	// then the next attack is claimed against B.
	var hitA, hitB bool
	for tick := next + 1; tick <= next+700; tick++ {
		w.Step(tick, map[uint16]Input{})
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventHit && ev.Attacker == npc.NetID {
				if ev.Target == a.NetID {
					hitA = true
				}
				if ev.Target == b.NetID {
					hitB = true
				}
			}
		}
		if hitA && hitB {
			break
		}
	}
	if !hitA {
		t.Fatal("the attack already started did not resolve on A")
	}
	if !hitB {
		t.Fatal("no attack on the new target B")
	}

	// All targets gone: the NPC loses its target, drops its claim and goes
	// home (it never keeps a token without a target).
	a.Health, b.Health = 1, 1
	killTick := w.Tick + 1
	killer := w.SpawnPlayer("Killer", SideSolmarch, Vec3{40, 0, 0}, 0, killTick)
	for _, p := range []*Entity{a, b} {
		w.applyHit(killer, p, LightCombo[0], killTick)
	}
	w.DrainEvents()
	nextThink := killTick + 1
	for nextThink%NpcThinkIntervalTicks != uint32(npc.NetID)%NpcThinkIntervalTicks {
		nextThink++
	}
	w.Step(nextThink, map[uint16]Input{})
	w.DrainEvents()
	if npc.Npc.State == NpcCombat || npc.Npc.targetID != 0 || npc.Npc.tokenTarget != 0 {
		t.Fatalf("no targets left: state=%d target=%d token=%d", npc.Npc.State, npc.Npc.targetID, npc.Npc.tokenTarget)
	}
	for _, holders := range w.npcTokens {
		for _, h := range holders {
			if h.npc == npc.NetID {
				t.Fatal("token kept after losing every target")
			}
		}
	}
	_ = def
}

// TestNpcDeathAndLeashCancelAttack covers the cancels: a lethal hit on an
// attacking NPC (DEAD, no further hits, no tokens) and the leash/disengage
// (RETURN: no new attacks, plan cleared, immune while returning).
func TestNpcDeathAndLeashCancelAttack(t *testing.T) {
	t.Run("death mid-charge", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		def := forcedNpcDef(BanditSwordsman(), "heavy", 600)
		npc := w.SpawnNpc("Bandit", def, Vec3{0, 0, 0}, 0, 0)
		player := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, -2}, 0, 0)
		killer := w.SpawnPlayer("K", SideSolmarch, Vec3{1.5, 0, 0}, 0, 0)
		w.DrainEvents()
		var charged bool
		for tick := uint32(1); tick <= 80; tick++ {
			w.Step(tick, map[uint16]Input{})
			w.DrainEvents()
			if npc.Combat.Action == ActionCharge {
				charged = true
				break
			}
		}
		if !charged {
			t.Fatal("NPC never charged the heavy")
		}
		npc.Health = 1
		killTick := w.Tick + 1
		w.applyHit(killer, npc, LightCombo[0], killTick)
		w.DrainEvents()
		if !npc.Dead || npc.Combat.Action != ActionDead || npc.Npc.tokenTarget != 0 || npc.Npc.pressUntil != 0 {
			t.Fatalf("dead charging npc: dead=%v action=%v token=%d pressUntil=%d",
				npc.Dead, npc.Combat.Action, npc.Npc.tokenTarget, npc.Npc.pressUntil)
		}
		if npc.Npc.wasAttacking || len(npc.Npc.path) != 0 {
			t.Fatalf("dead npc kept attack/nav state: wasAttacking=%v path=%v", npc.Npc.wasAttacking, npc.Npc.path)
		}
		hitsAfter := stepCollect(w, killTick+1, killTick+180, nil)
		if len(hitsAfter) != 0 {
			t.Fatalf("dead NPC produced hits: %+v", hitsAfter)
		}
		if player.Dead {
			t.Fatal("the player died after the NPC was cancelled by death")
		}
	})
	t.Run("leash disengage stops new attacks", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		def := forcedNpcDef(HollowGuard(), "light", 30)
		npc := w.SpawnNpc("Hollow Guard", def, Vec3{0, 0, 0}, 0, 0)
		player := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, -2}, math.Pi, 0)
		w.DrainEvents()
		// Step until the first attack lands.
		var firstHit uint32
		for tick := uint32(1); tick <= 100; tick++ {
			w.Step(tick, map[uint16]Input{})
			for _, ev := range w.DrainEvents() {
				if ev.Kind == protocol.EventHit && ev.Attacker == npc.NetID {
					firstHit = tick
				}
			}
			if firstHit != 0 {
				break
			}
		}
		if firstHit == 0 {
			t.Fatal("no first hit")
		}
		if player.Health != 100-70 {
			t.Fatalf("player health after the swipe = %d, want 30", player.Health)
		}
		// Move the NPC beyond its 12 m leash and the player out of the lose
		// radius: the next think goes RETURN and stops planning attacks.
		npc.Char.Pos = Vec3{20, 0, 0}
		player.Char.Pos = Vec3{0, 0, -80}
		attacksBefore := w.AttacksStarted()
		hits := stepCollect(w, firstHit+1, firstHit+400, nil)
		if npc.Npc.State != NpcReturn && npc.Npc.State != NpcRest {
			t.Fatalf("state = %v after leash", npc.Npc.State)
		}
		for _, h := range hits {
			if h.ev.Attacker == npc.NetID {
				t.Fatalf("returning NPC attacked at tick %d: %+v", h.tick, h.ev)
			}
		}
		if w.AttacksStarted() != attacksBefore {
			t.Fatalf("returning NPC started %d new attacks", w.AttacksStarted()-attacksBefore)
		}
		if npc.Npc.tokenTarget != 0 {
			t.Fatalf("returning NPC kept token target %d", npc.Npc.tokenTarget)
		}
	})
}

// TestPlannedAttackRetainedUntilExecuted: the decision is kept across the
// approach thoughts (no per-think re-roll), then spent by the attack.
func TestPlannedAttackRetainedUntilExecuted(t *testing.T) {
	w := NewWorld(DefaultArena())
	def := forcedNpcDef(HollowGuard(), "heavy", 30)
	npc := w.SpawnNpc("Hollow Guard", def, Vec3{0, 0, 0}, 0, 0)
	// Player far (inside perception, outside melee): the NPC decides the
	// attack while closing in and must keep the same decision every think.
	w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, -12}, 0, 0)
	w.DrainEvents()
	decided := npcPlanNone
	thinks := 0
	var startTick uint32
	for tick := uint32(1); tick <= 600; tick++ {
		w.Step(tick, map[uint16]Input{})
		w.DrainEvents()
		if npc.Npc.State == NpcCombat {
			if decided == npcPlanNone && npc.Npc.planned != npcPlanNone {
				decided = npc.Npc.planned
			}
			if npc.Npc.planned != npcPlanNone && npc.Npc.planned != decided {
				t.Fatalf("tick %d: plan changed from %d to %d without executing", tick, decided, npc.Npc.planned)
			}
			thinks++
		}
		if npc.Combat.IsAttackAction() {
			startTick = tick
			break
		}
	}
	if decided != npcAttackHeavy {
		t.Fatalf("planned = %d, want HEAVY (heavy_chance 1)", decided)
	}
	if startTick == 0 {
		t.Fatal("the retained heavy was never executed")
	}
	if npc.Npc.planned != npcPlanNone || npc.Npc.attacksDone != 1 {
		t.Fatalf("after execution: planned=%d attacksDone=%d, want none/1", npc.Npc.planned, npc.Npc.attacksDone)
	}
	if thinks == 0 {
		t.Fatal("no combat thoughts observed")
	}
}

// TestBlockPlanStartsShield: a BLOCK decision raises the shield for the
// rolled block_s window, then the next attack is scheduled after the gap.
func TestBlockPlanStartsShield(t *testing.T) {
	w := NewWorld(DefaultArena())
	def := forcedNpcDef(HollowGuard(), "block", 30)
	def.BlockTicksMin, def.BlockTicksMax = 60, 60
	npc := w.SpawnNpc("Hollow Guard", def, Vec3{0, 0, 0}, 0, 0)
	w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, -2}, 0, 0)
	w.DrainEvents()
	var blockStart, blockEnd uint32
	for tick := uint32(1); tick <= 300; tick++ {
		w.Step(tick, map[uint16]Input{})
		w.DrainEvents()
		if npc.Combat.Action == ActionBlock && blockStart == 0 {
			blockStart = tick
		}
		if blockStart != 0 && blockEnd == 0 && npc.Combat.Action == ActionNone {
			blockEnd = tick
		}
	}
	if blockStart == 0 {
		t.Fatal("planned BLOCK never raised the shield")
	}
	if blockEnd-blockStart != 60 {
		t.Fatalf("block lasted %d ticks, want 60", blockEnd-blockStart)
	}
	if npc.Npc.attacksDone != 0 {
		t.Fatalf("block counted as an attack: attacksDone=%d", npc.Npc.attacksDone)
	}
}

// TestCombatStateBlockParryExhaustionRules pins the ActionMachine subset
// directly (block level, parry window/cooldown, stamina regen pause,
// exhaustion, charge interrupt, action bytes).
func TestCombatStateBlockParryExhaustionRules(t *testing.T) {
	c := NewCombatState()
	// Block edge opens the parry window; holding does not reopen it.
	c.Step(Input{Tick: 10, Buttons: btnBlock}, true, 10, 0)
	if c.Action != ActionBlock || c.BlockParryAt != 10 || !c.ParryWindowAt(10) || !c.ParryWindowAt(15) || c.ParryWindowAt(16) {
		t.Fatalf("block/parry window wrong: %+v", c)
	}
	c.Step(Input{Tick: 11, Buttons: btnBlock}, true, 11, btnBlock)
	if c.BlockParryAt != 10 || c.ActionTick != 10 {
		t.Fatalf("holding block reopened the window: %+v", c)
	}
	if b := c.ActionByteAt(11); b != ActionByteAtTest(ActionBlock, PhaseNone, 0) {
		t.Fatalf("block byte = 0x%02x", b)
	}
	// Release ends the block.
	c.Step(Input{Tick: 12}, true, 12, btnBlock)
	if c.Action != ActionNone {
		t.Fatalf("released block still active: %v", c.Action)
	}
	// Primary edge while blocking lowers the shield and starts the light.
	c2 := NewCombatState()
	c2.Step(Input{Tick: 20, Buttons: btnBlock}, true, 20, 0)
	c2.Step(Input{Tick: 21, Buttons: btnBlock | btnPrimary}, true, 21, btnBlock)
	if c2.Action != ActionLight || c2.Attack != LightCombo[0] {
		t.Fatalf("primary from block: action=%v attack=%v", c2.Action, c2.Attack)
	}
	if b := c2.ActionByteAt(21); b != ActionByteAtTest(ActionLight, PhaseWindup, 0) {
		t.Fatalf("light byte = 0x%02x", b)
	}
	// Stamina does not regenerate while blocking or charging.
	c3 := NewCombatState()
	c3.Stamina = 500
	c3.Step(Input{Tick: 1, Buttons: btnBlock}, true, 1, 0)
	// Step 2's regeneration runs before the block is re-confirmed; from the
	// block being held the stamina must not recover at all.
	c3.Step(Input{Tick: 2, Buttons: btnBlock}, true, 2, btnBlock)
	held := c3.Stamina
	for tick := uint32(3); tick <= 80; tick++ {
		c3.Step(Input{Tick: tick, Buttons: btnBlock}, true, tick, btnBlock)
	}
	if c3.Stamina != held {
		t.Fatalf("stamina regenerated while blocking: %d -> %d", held, c3.Stamina)
	}
	// Exhaustion: blocked from blocking; 1/tick regen until the exit threshold.
	c4 := NewCombatState()
	c4.drainStamina(1000, 1)
	if !c4.Exhausted || c4.Stamina != 0 {
		t.Fatalf("drain to zero: exhausted=%v stamina=%d", c4.Exhausted, c4.Stamina)
	}
	c4.Step(Input{Tick: 2, Buttons: btnBlock}, true, 2, 0)
	if c4.Action != ActionNone {
		t.Fatalf("exhausted character raised the shield: %v", c4.Action)
	}
	// Regen starts after the 36-tick delay: at tick 37 stamina is 1.
	for tick := uint32(3); tick <= 37; tick++ {
		c4.Step(Input{Tick: tick}, true, tick, 0)
	}
	if c4.Stamina != 1 || !c4.Exhausted {
		t.Fatalf("exhausted regen: stamina=%d exhausted=%v, want 1/true", c4.Stamina, c4.Exhausted)
	}
	for tick := uint32(38); tick <= 337; tick++ {
		c4.Step(Input{Tick: tick}, true, tick, 0)
	}
	if c4.Stamina != 301 || c4.Exhausted {
		t.Fatalf("exhaustion exit: stamina=%d exhausted=%v, want 301/false", c4.Stamina, c4.Exhausted)
	}
	// Stagger interrupts a charge.
	c5 := NewCombatState()
	for tick := uint32(1); tick <= 8; tick++ {
		c5.Step(Input{Tick: tick, Buttons: btnPrimary}, true, tick, func() uint16 {
			if tick == 1 {
				return 0
			}
			return btnPrimary
		}())
	}
	if c5.Action != ActionCharge {
		t.Fatalf("expected CHARGE after 8 held ticks, got %v", c5.Action)
	}
	c5.ImposeStagger(9, 9+20, Vec3{})
	if c5.Action != ActionStagger || c5.Attack != nil {
		t.Fatalf("stagger did not interrupt the charge: %+v", c5)
	}
	if b := c5.ActionByteAt(10); b != ActionByteAtTest(ActionStagger, PhaseNone, 0) {
		t.Fatalf("stagger byte = 0x%02x", b)
	}
	for tick := uint32(10); tick < 29; tick++ {
		c5.Step(Input{Tick: tick}, true, tick, 0)
	}
	if c5.Action != ActionStagger {
		t.Fatalf("stagger ended early: %v", c5.Action)
	}
	c5.Step(Input{Tick: 29}, true, 29, 0)
	if c5.Action != ActionNone {
		t.Fatalf("stagger did not end at its deadline: %v", c5.Action)
	}
	// Damage formula helpers: charge factor and backstab edge.
	if f := ChargeFactor(0, 21, 72, 1.7); f != 1.0 {
		t.Fatalf("charge factor below min = %v", f)
	}
	if f := ChargeFactor(72, 21, 72, 1.7); math.Abs(f-1.7) > 1e-9 {
		t.Fatalf("charge factor at max = %v", f)
	}
	if !IsBackstab(Vec3{0, 0, 2}, Vec3{0, 0, 0}, 0, 120) {
		t.Fatal("attacker behind the victim (yaw 0 faces -Z) must be a backstab")
	}
	if IsBackstab(Vec3{0, 0, -2}, Vec3{0, 0, 0}, 0, 120) {
		t.Fatal("attacker in front must not be a backstab")
	}
}

// TestNpcCombatDeterminismTwoWorlds: identical worlds, spawns and inputs
// replay the same NPC actions, hits and positions tick by tick.
func TestNpcCombatDeterminismTwoWorlds(t *testing.T) {
	run := func() []string {
		w := NewWorld(DefaultArena())
		def := BanditSwordsman()
		def.FirstAttackMinTicks, def.FirstAttackMaxTicks = 6, 6
		def.AttackGapMinTicks, def.AttackGapMaxTicks = 40, 80
		npc := w.SpawnNpc("Bandit", def, Vec3{0, 0, 0}, 0, 0)
		player := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, -3}, math.Pi, 0)
		player.MaxHealth, player.Health = 5000, 5000
		w.DrainEvents()
		var log []string
		for tick := uint32(1); tick <= 700; tick++ {
			// The player attacks every 90 ticks facing the NPC (+Z).
			in := map[uint16]Input{}
			if tick%90 == 1 {
				in = map[uint16]Input{player.NetID: {Tick: tick, Buttons: btnPrimary, Yaw: quantizeYaw(math.Pi)}}
			}
			w.Step(tick, in)
			for _, ev := range w.DrainEvents() {
				if ev.Kind == protocol.EventHit {
					log = append(log, fmtEvent(tick, ev))
				}
			}
			log = append(log, fmtTick(tick, npc, player))
		}
		return log
	}
	a, b := run(), run()
	if len(a) != len(b) {
		t.Fatalf("trace length %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("first divergence at sample %d:\n  world1: %s\n  world2: %s", i, a[i], b[i])
		}
	}
}

func fmtEvent(tick uint32, ev EventBody) string {
	return fmt.Sprintf("HIT t=%d atk=%d tgt=%d amt=%d dt=%d flags=%d aid=%d",
		tick, ev.Attacker, ev.Target, ev.Amount, ev.DamageType, ev.HitFlags, ev.AttackID)
}

func fmtTick(tick uint32, npc, player *Entity) string {
	return fmt.Sprintf("t=%d state=%d act=%d actT=%d hp=%d pos=%.4f,%.4f,%.4f ppos=%.4f,%.4f,%.4f php=%d",
		tick, npc.Npc.State, npc.Combat.Action, npc.Combat.ActionTick, npc.Health,
		npc.Char.Pos.X, npc.Char.Pos.Y, npc.Char.Pos.Z,
		player.Char.Pos.X, player.Char.Pos.Y, player.Char.Pos.Z, player.Health)
}

// TestSubstitutedInputRules pins the zone's neutral-substitute input: it
// repeats the last buttons (so a held shield stays up) but must not count as
// a real hold to heavy nor launch a charge when the client goes silent.
func TestSubstitutedInputRules(t *testing.T) {
	in := FromProtocol(protocol.Input{Tick: 5, Buttons: protocol.BtnPrimary | protocol.BtnSubstitut})
	if in.Buttons&btnSubstituted == 0 || in.Buttons&btnPrimary == 0 {
		t.Fatalf("FromProtocol dropped the substituted marker: 0x%04x", in.Buttons)
	}
	c := NewCombatState()
	for tick := uint32(1); tick <= 3; tick++ {
		prev := uint16(0)
		if tick > 1 {
			prev = btnPrimary
		}
		c.Step(Input{Tick: tick, Buttons: btnPrimary}, true, tick, prev)
	}
	if c.Action != ActionLight || c.PrimaryHeld != 3 {
		t.Fatalf("real hold of 3 ticks: action=%v held=%d", c.Action, c.PrimaryHeld)
	}
	for tick := uint32(4); tick <= 20; tick++ {
		c.Step(Input{Tick: tick, Buttons: btnPrimary | btnSubstituted}, true, tick, btnPrimary)
		if c.Action == ActionCharge {
			t.Fatalf("substituted ticks charged the light at tick %d", tick)
		}
	}
	if c.PrimaryHeld != 3 {
		t.Fatalf("PrimaryHeld = %d after substituted ticks, want 3", c.PrimaryHeld)
	}
	// Silent client at maximum charge: no launch at max, canceled at
	// max + input_buffer_ticks without spending stamina.
	c2 := NewCombatState()
	for tick := uint32(1); tick <= 8; tick++ {
		prev := uint16(0)
		if tick > 1 {
			prev = btnPrimary
		}
		c2.Step(Input{Tick: tick, Buttons: btnPrimary}, true, tick, prev)
	}
	if c2.Action != ActionCharge {
		t.Fatalf("charge not started: %v", c2.Action)
	}
	staminaBefore := c2.Stamina
	wantCancel := uint32(1) + uint32(attackSwordHeavy.ChargeMaxTicks) + CombatInputBufferTicks
	var canceled uint32
	for tick := uint32(9); tick <= wantCancel+2; tick++ {
		c2.Step(Input{Tick: tick, Buttons: btnPrimary | btnSubstituted}, true, tick, btnPrimary)
		if c2.Action == ActionHeavy {
			t.Fatalf("silent client launched the heavy at tick %d", tick)
		}
		if c2.Action == ActionNone {
			canceled = tick
			break
		}
	}
	if canceled != wantCancel {
		t.Fatalf("charge cancel tick = %d, want %d", canceled, wantCancel)
	}
	if c2.Stamina != staminaBefore {
		t.Fatalf("canceled charge spent stamina: %d -> %d", staminaBefore, c2.Stamina)
	}
	// Block is level-based: the substitute keeps the shield up, a real
	// release lowers it.
	c3 := NewCombatState()
	c3.Step(Input{Tick: 1, Buttons: btnBlock}, true, 1, 0)
	for tick := uint32(2); tick <= 10; tick++ {
		c3.Step(Input{Tick: tick, Buttons: btnBlock | btnSubstituted}, true, tick, btnBlock)
		if c3.Action != ActionBlock {
			t.Fatalf("block dropped on a substituted tick %d", tick)
		}
	}
	c3.Step(Input{Tick: 11}, true, 11, btnBlock)
	if c3.Action != ActionNone {
		t.Fatalf("real release kept the block: %v", c3.Action)
	}
}
