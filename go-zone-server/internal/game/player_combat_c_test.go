package game

import (
	"math"
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

// M6-4 §C: input buffer priority/expiry, action cancellation and swap,
// cooldown halves, death/respawn cleanup, sprint restrictions (player and
// NPC can_sprint) and the remote action byte for every supported action.

func TestSwapWeaponCooldownsAndOutput(t *testing.T) {
	c := NewCombatState()
	c.SetDualWeapon(swordShieldWeapon, bowWeapon)
	if c.weapon() != swordShieldWeapon || c.AltWeapon != bowWeapon {
		t.Fatal("dual weapon setup failed")
	}
	// Light attack at tick 1: swap is refused during windup/active and
	// buffered; it executes on the first tick after the active window
	// (action_tick + active_to = 19) if still inside the 8-tick buffer.
	c.Step(Input{Tick: 1, Buttons: btnPrimary}, true, 1, 0)
	if c.Action != ActionLight || c.Attack != LightCombo[0] {
		t.Fatalf("light not started: %v", c.Action)
	}
	c.Step(Input{Tick: 16, Buttons: btnSwapWpn}, true, 16, 0)
	if c.Action != ActionLight || c.BufferKind() != BufferSwap {
		t.Fatalf("swap during active window: action=%v buffer=%d", c.Action, c.BufferKind())
	}
	started := uint32(0)
	var swapOut ActionOutput
	for tick := uint32(17); tick <= 25; tick++ {
		swapOut = c.Step(Input{Tick: tick}, true, tick, 0)
		if c.Action == ActionSwap {
			started = tick
			break
		}
	}
	if started != 19 {
		t.Fatalf("buffered swap started at %d, want 19 (action_tick+active_to)", started)
	}
	if c.weapon() != bowWeapon || c.AltWeapon != swordShieldWeapon {
		t.Fatal("weapons were not swapped")
	}
	if !swapOut.ScaledMovement || !nearly(swapOut.MoveScale, CombatSwapMoveScale) ||
		swapOut.TurnRate != -1 || swapOut.AllowJump || swapOut.AllowSprint {
		t.Fatalf("swap output = %+v", swapOut)
	}
	if c.ActionByteAt(started) != uint8(ActionSwap)|uint8(PhaseNone)<<4 {
		t.Fatalf("swap action byte = 0x%02x", c.ActionByteAt(started))
	}
	// Swap lasts CombatSwapTicks (24).
	for tick := started + 1; tick < started+24; tick++ {
		c.Step(Input{Tick: tick}, true, tick, 0)
		if c.Action != ActionSwap {
			t.Fatalf("swap ended early at %d", tick)
		}
	}
	c.Step(Input{Tick: started + 24}, true, started+24, 0)
	if c.Action != ActionNone {
		t.Fatalf("swap did not end at %d: %v", started+24, c.Action)
	}
	// Now the bow's light attack is bow_quick (catalog id 2).
	c.Step(Input{Tick: started + 25, Buttons: btnPrimary}, true, started+25, 0)
	if c.Action != ActionLight || c.Attack != attackBowQuick || c.Attack.ID != AttackIDBowQuick {
		t.Fatalf("bow light = %v/%v", c.Action, c.Attack)
	}

	// Cooldown halves swap: sword shield_bash ready at 1018 (slot 0) moves
	// to the other slot's half (index 3).
	c2 := NewCombatState()
	c2.SetDualWeapon(swordShieldWeapon, bowWeapon)
	c2.AbilityReady[0] = 1018
	c2.AbilityReady[4] = 55
	c2.Step(Input{Tick: 1, Buttons: btnSwapWpn}, true, 1, 0)
	if c2.Action != ActionSwap {
		t.Fatalf("immediate swap from NONE failed: %v", c2.Action)
	}
	if c2.AbilityReady[3] != 1018 || c2.AbilityReady[0] != 0 || c2.AbilityReady[1] != 55 || c2.AbilityReady[4] != 0 {
		t.Fatalf("ability cooldown halves not swapped: %v", c2.AbilityReady)
	}

	// Swap with no alternate weapon is dropped (not buffered).
	c3 := NewCombatState()
	c3.Step(Input{Tick: 1, Buttons: btnSwapWpn}, true, 1, 0)
	if c3.Action != ActionNone || c3.Buffered != 0 {
		t.Fatalf("swap without alt weapon: action=%v buffered=%d", c3.Action, c3.Buffered)
	}

	// Swap from a dodge is allowed from cancel_to_attack_from_ticks (18).
	c4 := NewCombatState()
	c4.SetDualWeapon(swordShieldWeapon, bowWeapon)
	c4.Step(dodgeInput(1, 0, 0, 0), true, 1, 0)
	c4.Step(Input{Tick: 11, Buttons: btnSwapWpn}, true, 11, 0)
	if c4.Action != ActionDodge || c4.BufferKind() != BufferSwap {
		t.Fatalf("swap during dodge: action=%v buffer=%d", c4.Action, c4.BufferKind())
	}
	swapped := uint32(0)
	for tick := uint32(12); tick <= 22; tick++ {
		c4.Step(Input{Tick: tick}, true, tick, 0)
		if c4.Action == ActionSwap {
			swapped = tick
			break
		}
	}
	if swapped != 19 {
		t.Fatalf("dodge-buffered swap started at %d, want 19", swapped)
	}
}

func TestBufferedAbilityPriorityDroppedAndBowBlock(t *testing.T) {
	// Both shield abilities on cooldown: ability1 then ability2 pressed ->
	// the last press wins the single buffer slot; it expires after 8 ticks.
	c := NewCombatState()
	c.AbilityReady[0] = 5000
	c.AbilityReady[1] = 5000
	c.Step(Input{Tick: 10, Buttons: btnAbility1}, true, 10, 0)
	if c.Action != ActionNone || c.BufferKind() != BufferAbility1 || c.BufferTicksLeft() != 8 {
		t.Fatalf("ability1 buffer: action=%v kind=%d ticks=%d", c.Action, c.BufferKind(), c.BufferTicksLeft())
	}
	c.Step(Input{Tick: 12, Buttons: btnAbility2}, true, 12, 0)
	if c.BufferKind() != BufferAbility2 {
		t.Fatalf("last press did not replace the buffer: kind=%d", c.BufferKind())
	}
	for tick := uint32(13); tick <= 21; tick++ {
		c.Step(Input{Tick: tick}, true, tick, 0)
	}
	if c.Buffered != 0 || c.Action != ActionNone {
		t.Fatalf("buffered ability did not expire: buffered=%d action=%v", c.Buffered, c.Action)
	}

	// Dropped edges never buffer: ability in an empty slot, bow cannot block.
	c2 := NewCombatState()
	c2.SetWeapon(weaponNpcGuard) // NPC weapon: no abilities, can block true
	c2.Step(Input{Tick: 1, Buttons: btnAbility1}, true, 1, 0)
	if c2.Buffered != 0 || c2.Action != ActionNone {
		t.Fatalf("empty ability slot buffered: %+v", c2.Buffered)
	}
	c3 := NewCombatState()
	c3.SetWeapon(bowWeapon)
	c3.Step(Input{Tick: 1, Buttons: btnBlock}, true, 1, 0)
	if c3.Action != ActionNone {
		t.Fatalf("bow raised a shield: %v", c3.Action)
	}

	// Ability cooldown gate: shield_bash starts, commits at cast tick 18 with
	// cooldown 720 -> ready at tick 738; a second press at 300 is buffered
	// and expires without starting; at 738 it starts again.
	c4 := NewCombatState()
	c4.Step(Input{Tick: 1, Buttons: btnAbility1}, true, 1, 0)
	if c4.Action != ActionAbility || c4.Ability != abilityShieldBash || c4.AbilitySlot != 0 {
		t.Fatalf("shield_bash did not start: %+v", c4)
	}
	if c4.ActionByteAt(1) != uint8(ActionAbility)|uint8(PhaseWindup)<<4 {
		t.Fatalf("ability windup byte = 0x%02x", c4.ActionByteAt(1))
	}
	for tick := uint32(2); tick <= 19; tick++ {
		c4.Step(Input{Tick: tick}, true, tick, 0)
	}
	if c4.AbilityReady[0] != 1+18+720 {
		t.Fatalf("ability ready = %d, want %d", c4.AbilityReady[0], 1+18+720)
	}
	if c4.ActionByteAt(19) != uint8(ActionAbility)|uint8(PhaseActive)<<4 {
		t.Fatalf("ability active byte = 0x%02x", c4.ActionByteAt(19))
	}
	for tick := uint32(20); tick <= 49; tick++ {
		c4.Step(Input{Tick: tick}, true, tick, 0)
	}
	if c4.Action != ActionNone {
		t.Fatalf("shield_bash did not end at total 48: %v", c4.Action)
	}
	// Cooldown: press at tick 300 -> retry -> buffered, expires 8 ticks later.
	c4.Step(Input{Tick: 300, Buttons: btnAbility1}, true, 300, 0)
	if c4.Action != ActionNone || c4.BufferKind() != BufferAbility1 {
		t.Fatalf("cooldown press: action=%v buffer=%d", c4.Action, c4.BufferKind())
	}
	for tick := uint32(301); tick <= 309; tick++ {
		c4.Step(Input{Tick: tick}, true, tick, 0)
		if c4.Action == ActionAbility {
			t.Fatalf("ability started during cooldown at %d", tick)
		}
	}
	if c4.Buffered != 0 {
		t.Fatalf("cooldown buffer did not expire: %d", c4.Buffered)
	}
	// At the ready tick (739) a new press starts the ability.
	c4.Step(Input{Tick: 738}, true, 738, 0)
	c4.Step(Input{Tick: 739, Buttons: btnAbility1}, true, 739, 0)
	if c4.Action != ActionAbility || c4.ActionTick != 739 {
		t.Fatalf("ability after cooldown: action=%v tick=%d", c4.Action, c4.ActionTick)
	}
}

func TestAbilityStaminaRestoreAndChannelWall(t *testing.T) {
	// Shield wall (slot 2): cast 12, active 360 channel, blocks; holding the
	// button keeps the channel; releasing after the cast ends it with its
	// cooldown (1080) starting at the release tick.
	c := NewCombatState()
	c.Stamina = 500
	c.Step(Input{Tick: 1, Buttons: btnAbility3}, true, 1, 0)
	if c.Action != ActionAbility || c.Ability != abilityShieldWall {
		t.Fatalf("shield_wall did not start: %v", c.Action)
	}
	prev := uint16(0)
	for tick := uint32(1); tick <= 20; tick++ {
		in := Input{Tick: tick, Buttons: btnAbility3}
		c.Step(in, true, tick, prev)
		prev = btnAbility3
	}
	if !c.IsBlockingChannel(20) {
		t.Fatal("shield wall not blocking after the cast")
	}
	if c.ActionByteAt(20) != uint8(ActionAbility)|uint8(PhaseActive)<<4|2<<6 {
		t.Fatalf("shield wall byte = 0x%02x", c.ActionByteAt(20))
	}
	// Release at tick 21: ends, cooldown set to 21+1080.
	c.Step(Input{Tick: 21}, true, 21, btnAbility3)
	if c.Action != ActionNone {
		t.Fatalf("released channel did not end: %v", c.Action)
	}
	if c.AbilityReady[2] != 21+1080 {
		t.Fatalf("channel cooldown = %d, want %d", c.AbilityReady[2], 21+1080)
	}

	// Stamina potion restores 400 stamina at commit (cast 24).
	c2 := NewCombatState()
	c2.Stamina = 100
	c2.StaminaRegenTick = 10000
	c2.setCharges(1, 1) // slot 1 = potion_stamina (consumable ids [4,5])
	c2.Step(Input{Tick: 1, Buttons: btnConsum2}, true, 1, 0)
	if c2.Action != ActionAbility || c2.Ability != abilityPotionStamina {
		t.Fatalf("potion did not start: %+v", c2)
	}
	for tick := uint32(2); tick <= 25; tick++ {
		c2.Step(Input{Tick: tick}, true, tick, 0)
	}
	if c2.Stamina != 500 {
		t.Fatalf("stamina after potion commit = %d, want 500", c2.Stamina)
	}
	if c2.chargesOf(1) != 0 || c2.ConsumableReadyTick != 25+CombatConsumableCooldownTicks {
		t.Fatalf("potion charge/cooldown: charges=%d ready=%d", c2.chargesOf(1), c2.ConsumableReadyTick)
	}
	// No charge left: a second press is dropped (not buffered).
	c2.Step(Input{Tick: 1300, Buttons: btnConsum2}, true, 1300, 0)
	if c2.Action == ActionAbility || c2.Buffered != 0 {
		t.Fatalf("empty potion slot acted: action=%v buffered=%d", c2.Action, c2.Buffered)
	}
}

func TestDeathRespawnAndRemovalClearActionState(t *testing.T) {
	// ImposeDeath clears the action, buffer and ability; Reset (respawn)
	// clears cooldowns, stamina and movement effects.
	c := NewCombatState()
	c.Step(Input{Tick: 1, Buttons: btnAbility1}, true, 1, 0)
	c.Step(Input{Tick: 2, Buttons: btnAbility2}, true, 2, 0) // buffered
	c.ImposeDeath(3)
	if c.Action != ActionDead || c.Buffered != 0 || c.Ability != nil || c.Attack != nil || c.PrimaryHeld != 0 {
		t.Fatalf("ImposeDeath left transient state: %+v", c)
	}
	c.AbilityReady[0] = 999
	c.MoveEffectIDs[0] = StatusIDSlowed
	c.Reset()
	if c.Action != ActionNone || c.Stamina != CombatStaminaMax || c.Buffered != 0 ||
		c.AbilityReady != [6]uint32{} || c.MoveEffectIDs != [2]uint8{} || c.Exhausted {
		t.Fatalf("Reset did not clear combat state: %+v", c)
	}

	// World: a player dying mid-ability comes back with a clean machine.
	w := NewWorld(DefaultArena())
	p := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	killer := w.SpawnPlayer("K", SideSolmarch, Vec3{0, 0, -2}, 0, 0)
	p.Combat.SetDualWeapon(swordShieldWeapon, bowWeapon)
	w.DrainEvents()
	w.Step(1, map[uint16]Input{p.NetID: {Tick: 1, Buttons: btnAbility1}})
	if p.Combat.Action != ActionAbility {
		t.Fatalf("player ability did not start: %v", p.Combat.Action)
	}
	p.Health = 1
	w.applyHit(killer, p, LightCombo[0], 2)
	if !p.Dead || p.Combat.Action != ActionDead {
		t.Fatalf("player death: dead=%v action=%v", p.Dead, p.Combat.Action)
	}
	for _, r := range w.EntityRecords(killer.NetID) {
		if r.NetID == p.NetID && r.Action != uint8(ActionDead)|uint8(PhaseNone)<<4 {
			t.Fatalf("dead action byte = 0x%02x, want 0x38", r.Action)
		}
	}
	// Respawn after 300 ticks: full stamina, no action, no cooldowns.
	for tick := uint32(3); tick <= 2+RespawnDelayTicks; tick++ {
		w.Step(tick, map[uint16]Input{})
	}
	if p.Dead || p.Combat.Action != ActionNone || p.Combat.Stamina != CombatStaminaMax ||
		p.Combat.AbilityReady != [6]uint32{} || p.Combat.Buffered != 0 {
		t.Fatalf("respawned player state: dead=%v action=%v stamina=%d ready=%v",
			p.Dead, p.Combat.Action, p.Combat.Stamina, p.Combat.AbilityReady)
	}
	for _, r := range w.EntityRecords(killer.NetID) {
		if r.NetID == p.NetID && r.Action != uint8(ActionNone)|uint8(PhaseNone)<<4 {
			t.Fatalf("respawned action byte = 0x%02x, want 0x30", r.Action)
		}
	}
}

func TestSprintAndNpcCanSprintRestrictions(t *testing.T) {
	// Player sprint: forward at SprintSpeed (7.5 m/s), no stamina cost, not
	// while an action forbids it.
	w := NewWorld(DefaultArena())
	p := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	var maxSpeed float64
	for tick := uint32(1); tick <= 90; tick++ {
		w.Step(tick, map[uint16]Input{p.NetID: {Tick: tick, MoveY: 127, Buttons: btnSprint}})
		if s := math.Hypot(p.Char.Vel.X, p.Char.Vel.Z); s > maxSpeed {
			maxSpeed = s
		}
	}
	if !nearly(maxSpeed, SprintSpeed) {
		t.Fatalf("sprint speed = %.3f, want %.3f", maxSpeed, SprintSpeed)
	}
	if p.Combat.Stamina != CombatStaminaMax {
		t.Fatalf("sprint spent stamina: %d", p.Combat.Stamina)
	}
	// Backward/sideways sprint is not allowed (forward only).
	w2 := NewWorld(DefaultArena())
	p2 := w2.SpawnPlayer("P", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	for tick := uint32(1); tick <= 60; tick++ {
		w2.Step(tick, map[uint16]Input{p2.NetID: {Tick: tick, MoveY: -127, Buttons: btnSprint}})
	}
	if s := math.Hypot(p2.Char.Vel.X, p2.Char.Vel.Z); s >= SprintSpeed-0.01 {
		t.Fatalf("backward sprint allowed: speed %.2f", s)
	}

	// NPC can_sprint: only when the target is farther than 8 m; a sprinting
	// chaser closes the distance faster than a walking one.
	chase := func(canSprint bool, ticks int) (float64, bool) {
		ww := NewWorld(DefaultArena())
		def := BanditSwordsman()
		def.CanSprint = canSprint
		def.PerceptionRadius, def.AwarenessRadius, def.PerceptionConeDeg = 60, 60, 360
		npc := ww.SpawnNpc("Bandit", def, Vec3{0, 0, 0}, 0, 0)
		pl := ww.SpawnPlayer("P", SideVardheim, Vec3{0, 0, -14}, 0, 0)
		pl.MaxHealth, pl.Health = 100000, 100000
		sawSprint := false
		sawNoSprintClose := false
		for tick := uint32(1); tick <= uint32(ticks); tick++ {
			ww.Step(tick, map[uint16]Input{})
			if npc.Npc.State == NpcCombat {
				d := horizontalDist(npc.Char.Pos, pl.Char.Pos)
				if npc.Npc.planSprint && d > 8.0 {
					sawSprint = true
				}
				if d <= 8.0 && !npc.Npc.planSprint {
					sawNoSprintClose = true
				}
			}
		}
		return horizontalDist(npc.Char.Pos, pl.Char.Pos), sawSprint && sawNoSprintClose
	}
	walkDist, _ := chase(false, 110)
	sprintDist, _ := chase(true, 110)
	if sprintDist >= walkDist-0.3 {
		t.Fatalf("can_sprint did not close faster: walk=%.2f sprint=%.2f", walkDist, sprintDist)
	}
	if _, flags := chase(true, 200); !flags {
		t.Fatal("can_sprint NPC did not sprint while >8 m and stop sprinting when close")
	}
}

func TestRemoteActionBytesForAllActions(t *testing.T) {
	w := NewWorld(DefaultArena())
	e := w.SpawnPlayer("P", SideVardheim, Vec3{0, 0, 0}, 0, 0)
	other := w.SpawnPlayer("O", SideSolmarch, Vec3{0, 0, -5}, 0, 0)
	actionByte := func(tick uint32) uint8 {
		for _, r := range w.EntityRecords(other.NetID) {
			if r.NetID == e.NetID {
				return r.Action
			}
		}
		t.Fatalf("no record for player at tick %d", tick)
		return 0
	}
	w.Tick = 100
	c := e.Combat
	c.SetDualWeapon(swordShieldWeapon, bowWeapon)
	if got := actionByte(100); got != 0x30 {
		t.Fatalf("NONE byte = 0x%02x, want 0x30", got)
	}
	c.Action, c.Attack, c.ActionTick, c.ComboStep = ActionLight, LightCombo[1], 100, 2
	if got := actionByte(100); got != 0x01|1<<6 { // step 1 (sword_light_2), windup
		t.Fatalf("light2 windup byte = 0x%02x, want 0x41", got)
	}
	w.Tick = 112 // rel 12: active
	if got := actionByte(112); got != 0x11|1<<6 {
		t.Fatalf("light2 active byte = 0x%02x, want 0x51", got)
	}
	w.Tick = 120 // rel 20: recovery
	if got := actionByte(120); got != 0x21|1<<6 {
		t.Fatalf("light2 recovery byte = 0x%02x, want 0x61", got)
	}
	c.Action, c.Attack, c.ActionTick = ActionHeavy, attackSwordHeavy, 100
	w.Tick = 110
	if got := actionByte(110); got != 0x02 {
		t.Fatalf("heavy windup byte = 0x%02x, want 0x02", got)
	}
	c.Action = ActionCharge
	if got := actionByte(110); got != 0x03 {
		t.Fatalf("charge byte = 0x%02x, want 0x03", got)
	}
	c.Action = ActionBlock
	if got := actionByte(110); got != 0x34 {
		t.Fatalf("block byte = 0x%02x, want 0x34", got)
	}
	c.Action = ActionDodge
	if got := actionByte(110); got != 0x35 {
		t.Fatalf("dodge byte = 0x%02x, want 0x35", got)
	}
	c.Action = ActionStagger
	if got := actionByte(110); got != 0x36 {
		t.Fatalf("stagger byte = 0x%02x, want 0x36", got)
	}
	c.Action = ActionStun
	if got := actionByte(110); got != 0x37 {
		t.Fatalf("stun byte = 0x%02x, want 0x37", got)
	}
	c.Action = ActionDead
	if got := actionByte(110); got != 0x38 {
		t.Fatalf("dead byte = 0x%02x, want 0x38", got)
	}
	c.Action, c.Ability, c.AbilitySlot, c.ActionTick = ActionAbility, abilityShieldBash, 0, 100
	w.Tick = 105
	if got := actionByte(105); got != 0x09 {
		t.Fatalf("ability windup byte = 0x%02x, want 0x09", got)
	}
	w.Tick = 120 // rel 20: active
	if got := actionByte(120); got != 0x19 {
		t.Fatalf("ability active byte = 0x%02x, want 0x19", got)
	}
	w.Tick = 135 // rel 35: recovery
	if got := actionByte(135); got != 0x29 {
		t.Fatalf("ability recovery byte = 0x%02x, want 0x29", got)
	}
	c.Action, c.Ability, c.AbilitySlot, c.ActionTick = ActionAbility, abilityBowSlowingShot, 1, 100
	w.Tick = 105
	if got := actionByte(105); got != 0x09|1<<6 {
		t.Fatalf("ability slot1 windup byte = 0x%02x, want 0x49", got)
	}
	c.Action, c.Ability, c.ActionTick = ActionSwap, nil, 100
	w.Tick = 110
	if got := actionByte(110); got != 0x3A {
		t.Fatalf("swap byte = 0x%02x, want 0x3A", got)
	}
	// OwnState.Action stays the legacy 0/1 (own prediction drives the rest).
	c.Action = ActionDodge
	own := w.BuildOwnState(e, 110)
	if own.Action != protocol.ActionNone {
		t.Fatalf("own legacy action = %d, want 0 (legacy 0/1 contract)", own.Action)
	}
	c.Action = ActionLight
	if own := w.BuildOwnState(e, 110); own.Action != protocol.ActionLight {
		t.Fatalf("own legacy light action = %d, want 1", own.Action)
	}
}
