package game

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"testing"
)

// M6-4 §C: Go vs Godot action-machine parity. godot-client/tools/
// dump_player_combat_trace.gd runs the real Godot ActionMachine on a fixed
// wire-quantized input script (dodge, light combo, held charged heavy, block,
// shield abilities, swap to bow, bow abilities, substituted ticks, bow draw)
// and writes testdata/player_combat_trace_v1.json. This test replays the
// same inputs through CombatState.Step and compares the state and movement
// output every tick.

//go:embed testdata/player_combat_trace_v1.json
var playerCombatTraceJSON []byte

type traceRow struct {
	Tick         uint32     `json:"tick"`
	Buttons      uint16     `json:"buttons"`
	MX           int8       `json:"mx"`
	MY           int8       `json:"my"`
	YawQ         uint16     `json:"yaw_q"`
	Sub          bool       `json:"sub"`
	Action       int        `json:"action"`
	ActionTick   uint32     `json:"action_tick"`
	ActionID     uint32     `json:"action_id"`
	Stamina      int        `json:"stamina"`
	ComboStep    int        `json:"combo_step"`
	Buffered     uint8      `json:"buffered"`
	PrimaryHeld  int        `json:"primary_held"`
	ActionDir    uint16     `json:"action_dir"`
	CCUntilTick  uint32     `json:"cc_until_tick"`
	Knockback    [2]float64 `json:"knockback"`
	AbilityReady []int64    `json:"ability_ready"`
	ActionByte   uint8      `json:"action_byte"`
	Scaled       bool       `json:"scaled"`
	MoveScale    float64    `json:"move_scale"`
	Lunge        float64    `json:"lunge"`
	TurnRate     float64    `json:"turn_rate"`
	Snap         bool       `json:"snap"`
	Forced       bool       `json:"forced"`
	VX           float64    `json:"vx"`
	VZ           float64    `json:"vz"`
	AllowJump    bool       `json:"allow_jump"`
	AllowSprint  bool       `json:"allow_sprint"`
}

type traceFile struct {
	Ticks int        `json:"ticks"`
	Rows  []traceRow `json:"rows"`
}

func goActionID(c *CombatState) uint32 {
	switch c.Action {
	case ActionLight, ActionHeavy, ActionCharge:
		if c.Attack != nil {
			return uint32(c.Attack.ID)
		}
	case ActionAbility:
		if c.Ability != nil {
			return uint32(c.Ability.ID)
		}
	}
	return 0
}

func TestPlayerCombatTraceParity(t *testing.T) {
	var tf traceFile
	if err := json.Unmarshal(playerCombatTraceJSON, &tf); err != nil {
		t.Fatalf("trace fixture: %v", err)
	}
	if len(tf.Rows) != tf.Ticks || tf.Ticks == 0 {
		t.Fatalf("trace fixture rows=%d ticks=%d", len(tf.Rows), tf.Ticks)
	}
	c := NewCombatState()
	c.SetDualWeapon(swordShieldWeapon, bowWeapon)
	prevButtons := uint16(0)
	checked := 0
	for _, want := range tf.Rows {
		in := Input{Tick: want.Tick, MoveX: want.MX, MoveY: want.MY, Yaw: want.YawQ, Buttons: want.Buttons}
		out := c.Step(in, true, want.Tick, prevButtons)
		prevButtons = in.Buttons &^ btnSubstituted

		diff := func(field string, g, w any) {
			t.Helper()
			t.Fatalf("tick %d %s: go=%v godot=%v (action=%d tick=%d gapSinceAction=%d)\ninput=%+v",
				want.Tick, field, g, w, c.Action, c.ActionTick, int(want.Tick)-int(c.ActionTick), in)
		}
		if int(c.Action) != want.Action {
			diff("action", int(c.Action), want.Action)
		}
		if c.ActionTick != want.ActionTick {
			diff("action_tick", c.ActionTick, want.ActionTick)
		}
		if id := goActionID(c); id != want.ActionID {
			diff("action_id", id, want.ActionID)
		}
		if c.Stamina != want.Stamina {
			diff("stamina", c.Stamina, want.Stamina)
		}
		if c.ComboStep != want.ComboStep {
			diff("combo_step", c.ComboStep, want.ComboStep)
		}
		if c.Buffered != want.Buffered {
			diff("buffered", c.Buffered, want.Buffered)
		}
		if c.PrimaryHeld != want.PrimaryHeld {
			diff("primary_held", c.PrimaryHeld, want.PrimaryHeld)
		}
		if c.ActionDir != want.ActionDir {
			diff("action_dir", c.ActionDir, want.ActionDir)
		}
		if c.CCUntilTick != want.CCUntilTick {
			diff("cc_until_tick", c.CCUntilTick, want.CCUntilTick)
		}
		if c.KnockbackX != want.Knockback[0] || c.KnockbackZ != want.Knockback[1] {
			diff("knockback", fmt.Sprintf("(%v,%v)", c.KnockbackX, c.KnockbackZ), want.Knockback)
		}
		for i := 0; i < 6 && i < len(want.AbilityReady); i++ {
			if int64(c.AbilityReady[i]) != want.AbilityReady[i] {
				diff(fmt.Sprintf("ability_ready[%d]", i), c.AbilityReady[i], want.AbilityReady[i])
			}
		}
		if b := c.ActionByteAt(want.Tick); b != want.ActionByte {
			diff("action_byte", b, want.ActionByte)
		}
		if out.ScaledMovement != want.Scaled {
			diff("out.scaled", out.ScaledMovement, want.Scaled)
		}
		if !nearly(out.MoveScale, want.MoveScale) {
			diff("out.move_scale", out.MoveScale, want.MoveScale)
		}
		if !nearly(out.LungeSpeed, want.Lunge) {
			diff("out.lunge", out.LungeSpeed, want.Lunge)
		}
		if !nearly(out.TurnRate, want.TurnRate) {
			diff("out.turn_rate", out.TurnRate, want.TurnRate)
		}
		if out.SnapYaw != want.Snap {
			diff("out.snap", out.SnapYaw, want.Snap)
		}
		if out.ForcedVelocity != want.Forced {
			diff("out.forced", out.ForcedVelocity, want.Forced)
		}
		if math.Abs(out.Velocity.X-want.VX) > 1e-6 || math.Abs(out.Velocity.Z-want.VZ) > 1e-6 {
			diff("out.velocity", fmt.Sprintf("(%v,%v)", out.Velocity.X, out.Velocity.Z), fmt.Sprintf("(%v,%v)", want.VX, want.VZ))
		}
		if out.AllowJump != want.AllowJump {
			diff("out.allow_jump", out.AllowJump, want.AllowJump)
		}
		if out.AllowSprint != want.AllowSprint {
			diff("out.allow_sprint", out.AllowSprint, want.AllowSprint)
		}
		checked++
	}
	t.Logf("player combat trace parity: %d ticks identical to the Godot ActionMachine", checked)
}
