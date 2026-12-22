package game

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"testing"
)

// M6-3C §H: deterministic combat event timeline replay with first-divergence
// reporting. A timeline records, per tick, the player inputs applied, every
// entity's authoritative state (position, yaw, health, action machine,
// stamina, NPC brain state/target/token), the HIT/DEATH/SPAWN/DESPAWN events
// and the token/reinforcement tables. Replaying only the recorded inputs
// against a fresh world must reproduce every tick; the first mismatch
// reports the tick, the field, both values and the input that was applied.

type replayEntity struct {
	NetID       uint16
	Type        EntityType
	Name        string
	X, Y, Z     float64
	Yaw         float64
	Health      int
	MaxHealth   int
	Dead        bool
	Action      CombatAction
	ActionTick  uint32
	AttackID    uint32
	ChargeTicks int
	Stamina     int
	Exhausted   bool
	TokenTarget uint16
	NpcState    NpcState
	TargetID    uint16
	StuckCount  int
	PathLen     int
}

func (e replayEntity) String() string {
	return fmt.Sprintf("id=%d type=%d name=%q pos=(%.9f,%.9f,%.9f) yaw=%.9f hp=%d/%d dead=%v act=%d actTick=%d atk=%d charge=%d stam=%d exh=%v tok=%d state=%d target=%d stuck=%d path=%d",
		e.NetID, e.Type, e.Name, e.X, e.Y, e.Z, e.Yaw, e.Health, e.MaxHealth, e.Dead,
		e.Action, e.ActionTick, e.AttackID, e.ChargeTicks, e.Stamina, e.Exhausted,
		e.TokenTarget, e.NpcState, e.TargetID, e.StuckCount, e.PathLen)
}

type replayTick struct {
	Tick     uint32
	Inputs   map[uint16]Input
	Entities []replayEntity
	Events   []string
	Tokens   string
	Extras   string
}

type replayDiff struct {
	Tick    uint32
	Field   string
	Want    string
	Got     string
	Input   string
	Message string
}

func (d *replayDiff) Error() string {
	if d == nil {
		return "<nil>"
	}
	return fmt.Sprintf("tick=%d field=%s\n  want: %s\n  got:  %s\n  input: %s\n  %s",
		d.Tick, d.Field, d.Want, d.Got, d.Input, d.Message)
}

func replaySnapshot(w *World) []replayEntity {
	out := make([]replayEntity, 0, len(w.order))
	for _, id := range w.order {
		e := w.entities[id]
		re := replayEntity{
			NetID: id, Type: e.Type, Name: e.Name,
			X: e.Char.Pos.X, Y: e.Char.Pos.Y, Z: e.Char.Pos.Z, Yaw: e.Char.Yaw,
			Health: e.Health, MaxHealth: e.MaxHealth, Dead: e.Dead,
		}
		if e.Combat != nil {
			re.Action = e.Combat.Action
			re.ActionTick = e.Combat.ActionTick
			re.AttackID = e.Combat.AttackID
			re.ChargeTicks = e.Combat.ChargeTicks
			re.Stamina = e.Combat.Stamina
			re.Exhausted = e.Combat.Exhausted
		}
		if e.Npc != nil {
			re.TokenTarget = e.Npc.tokenTarget
			re.NpcState = e.Npc.State
			re.TargetID = e.Npc.targetID
			re.StuckCount = e.Npc.stuckCount
			re.PathLen = len(e.Npc.path)
		}
		out = append(out, re)
	}
	return out
}

func replayEvents(events []EventBody) []string {
	out := make([]string, 0, len(events))
	for _, ev := range events {
		out = append(out, fmt.Sprintf("kind=%d tick=%d atk=%d tgt=%d amt=%d dt=%d flags=%d aid=%d killer=%d name=%q reason=%d realm=%d maxhp=%d pos=(%.6f,%.6f,%.6f)",
			ev.Kind, ev.Tick, ev.Attacker, ev.Target, ev.Amount, ev.DamageType, ev.HitFlags,
			ev.AttackID, ev.Killer, ev.Name, ev.Reason, ev.Realm, ev.MaxHealth, ev.X, ev.Y, ev.Z))
	}
	return out
}

func replayTokens(w *World) string {
	targets := make([]int, 0, len(w.npcTokens))
	for target := range w.npcTokens {
		targets = append(targets, int(target))
	}
	sort.Ints(targets)
	var b strings.Builder
	for _, t := range targets {
		holders := append([]npcToken(nil), w.npcTokens[uint16(t)]...)
		sort.Slice(holders, func(i, j int) bool { return holders[i].npc < holders[j].npc })
		for _, h := range holders {
			fmt.Fprintf(&b, "%d:%d@%d;", t, h.npc, h.tick)
		}
	}
	return b.String()
}

func replayExtras(w *World) string {
	keys := make([]string, 0, len(w.extras))
	for k := range w.extras {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		ids := append([]uint16(nil), w.extras[k]...)
		fmt.Fprintf(&b, "%q=[", k)
		for _, id := range ids {
			fmt.Fprintf(&b, "%d,", id)
		}
		b.WriteString("];")
	}
	return b.String()
}

func replayInputsString(in map[uint16]Input) string {
	ids := make([]int, 0, len(in))
	for id := range in {
		ids = append(ids, int(id))
	}
	sort.Ints(ids)
	var b strings.Builder
	for _, id := range ids {
		v := in[uint16(id)]
		fmt.Fprintf(&b, "%d{tick=%d move=(%d,%d) yaw=%d pitch=%d btn=0x%04x};",
			id, v.Tick, v.MoveX, v.MoveY, v.Yaw, v.Pitch, v.Buttons)
	}
	return b.String()
}

// recordCombatTimeline drives a fresh world built by setup with the script's
// inputs for ticks 1..ticks and returns the recorded timeline.
func recordCombatTimeline(setup func(*World), ticks int, script func(w *World, tick uint32) map[uint16]Input) []replayTick {
	w := NewWorld(DefaultArena())
	setup(w)
	w.DrainEvents()
	out := make([]replayTick, 0, ticks)
	for tick := uint32(1); tick <= uint32(ticks); tick++ {
		in := map[uint16]Input{}
		if script != nil {
			for id, v := range script(w, tick) {
				in[id] = v
			}
		}
		w.Step(tick, in)
		out = append(out, replayTick{
			Tick: tick, Inputs: in,
			Entities: replaySnapshot(w),
			Events:   replayEvents(w.DrainEvents()),
			Tokens:   replayTokens(w),
			Extras:   replayExtras(w),
		})
	}
	return out
}

// replayCombatTimeline rebuilds the world with setup and replays the recorded
// inputs. mutate (optional) may alter the inputs of a tick (the perturbation
// used to prove the comparator reports the FIRST divergence).
func replayCombatTimeline(timeline []replayTick, setup func(*World), mutate func(tick uint32, in map[uint16]Input) map[uint16]Input) *replayDiff {
	w := NewWorld(DefaultArena())
	setup(w)
	w.DrainEvents()
	for _, want := range timeline {
		in := map[uint16]Input{}
		for id, v := range want.Inputs {
			in[id] = v
		}
		if mutate != nil {
			in = mutate(want.Tick, in)
		}
		w.Step(want.Tick, in)
		got := replayTick{
			Tick: want.Tick, Inputs: in,
			Entities: replaySnapshot(w),
			Events:   replayEvents(w.DrainEvents()),
			Tokens:   replayTokens(w),
			Extras:   replayExtras(w),
		}
		if d := compareReplayTick(want, got); d != nil {
			d.Input = replayInputsString(in)
			return d
		}
	}
	return nil
}

func compareReplayTick(want, got replayTick) *replayDiff {
	if len(want.Entities) != len(got.Entities) {
		return &replayDiff{Tick: want.Tick, Field: "entities.count",
			Want: fmt.Sprintf("%d", len(want.Entities)), Got: fmt.Sprintf("%d", len(got.Entities)),
			Message: "entity count changed"}
	}
	for i := range want.Entities {
		if want.Entities[i].String() != got.Entities[i].String() {
			field := fmt.Sprintf("entity:%d", want.Entities[i].NetID)
			for j := range want.Entities {
				if got.Entities[j].NetID == want.Entities[i].NetID {
					field = fmt.Sprintf("entity:%d(%s)", want.Entities[i].NetID, want.Entities[i].Name)
				}
			}
			return &replayDiff{Tick: want.Tick, Field: field,
				Want: want.Entities[i].String(), Got: got.Entities[i].String(),
				Message: "entity state diverged"}
		}
	}
	if len(want.Events) != len(got.Events) {
		return &replayDiff{Tick: want.Tick, Field: "events.count",
			Want: strings.Join(want.Events, " | "), Got: strings.Join(got.Events, " | "),
			Message: "event count diverged"}
	}
	for i := range want.Events {
		if want.Events[i] != got.Events[i] {
			return &replayDiff{Tick: want.Tick, Field: fmt.Sprintf("events[%d]", i),
				Want: want.Events[i], Got: got.Events[i], Message: "event payload diverged"}
		}
	}
	if want.Tokens != got.Tokens {
		return &replayDiff{Tick: want.Tick, Field: "tokens", Want: want.Tokens, Got: got.Tokens,
			Message: "attack token table diverged"}
	}
	if want.Extras != got.Extras {
		return &replayDiff{Tick: want.Tick, Field: "extras", Want: want.Extras, Got: got.Extras,
			Message: "reinforcement registry diverged"}
	}
	return nil
}

// setupCombatReplayWorld is a fight with every moving part of §C/§D/§E:
// Ford Captain (sweeps, every third attack the unblockable crush, half-health
// reinforcements, respawn as a new body), a Hollow companion, two scripted
// players (taps, kiting, knockbacks, staggers) and the adds.
func setupCombatReplayWorld(w *World) {
	w.InstanceID = "replay#1"
	capDef := FordCaptain()
	capDef.MaxHealth = 2000
	capDef.RespawnTicks = 400
	w.SpawnNpc("Ford Captain", capDef, Vec3{0, 0, 0}, 0, 0)
	compDef := forcedNpcDef(HollowGuard(), "light", 2000)
	compDef.MaxHealth = 100000
	w.SpawnNpc("Hollow Guard", compDef, Vec3{6, 0, 6}, 0, 0)
	a := highHealth(identify(w.SpawnPlayer("Alice", SideVardheim, Vec3{-0.8, 0, -3.5}, math.Pi, 0), "cr_a", "u_a", "c_a"))
	b := highHealth(identify(w.SpawnPlayer("Bob", SideVardheim, Vec3{0.8, 0, -3.5}, math.Pi, 0), "cr_b", "u_b", "c_b"))
	_ = a
	_ = b
}

func combatReplayScript(w *World, tick uint32) map[uint16]Input {
	var players []*Entity
	for _, id := range w.order {
		e := w.entities[id]
		if e.Type == EntityPlayer {
			players = append(players, e)
		}
	}
	if len(players) == 0 {
		return map[uint16]Input{}
	}
	return scriptedPartyInputs(w, players, tick)
}

func TestCombatTimelineReplayIsIdentical(t *testing.T) {
	const ticks = 1700
	timeline := recordCombatTimeline(setupCombatReplayWorld, ticks, combatReplayScript)
	if len(timeline) != ticks {
		t.Fatalf("timeline ticks = %d, want %d", len(timeline), ticks)
	}
	// The recorded scenario must actually contain the interesting events,
	// otherwise an identical replay proves nothing.
	counts := map[string]int{}
	for _, rt := range timeline {
		for _, ev := range rt.Events {
			switch {
			case strings.Contains(ev, "kind=1 ") && strings.Contains(ev, "aid=1 "):
				counts["crush_hit"]++
			case strings.Contains(ev, "kind=1 ") && strings.Contains(ev, "aid=2 "):
				counts["sweep_hit"]++
			case strings.HasPrefix(ev, "kind=1 "):
				counts["other_hit"]++
			case strings.HasPrefix(ev, "kind=2 "):
				counts["death"]++
			case strings.HasPrefix(ev, "kind=32 "):
				counts["spawn"]++
			case strings.HasPrefix(ev, "kind=33 "):
				counts["despawn"]++
			}
		}
		if rt.Tokens != "" {
			counts["token_ticks"]++
		}
		if strings.Contains(rt.Extras, "=[") && !strings.Contains(rt.Extras, "=[]") {
			counts["extra_ticks"]++
		}
	}
	for _, need := range []string{"crush_hit", "sweep_hit", "death", "spawn", "despawn", "token_ticks", "extra_ticks"} {
		if counts[need] == 0 {
			t.Fatalf("timeline lacks %s (counts=%v)", need, counts)
		}
	}
	diff := replayCombatTimeline(timeline, setupCombatReplayWorld, nil)
	if diff != nil {
		t.Fatalf("replay diverged from the recorded timeline:\n%s", diff.Error())
	}
	// A second independent recording with the same fixed setup is identical.
	again := recordCombatTimeline(setupCombatReplayWorld, ticks, combatReplayScript)
	for i := range timeline {
		if d := compareReplayTick(timeline[i], again[i]); d != nil {
			d.Input = replayInputsString(again[i].Inputs)
			t.Fatalf("two runs diverged:\n%s", d.Error())
		}
	}
	t.Logf("combat replay: %d ticks identical, counts=%v", ticks, counts)
}

func TestCombatTimelineReplayReportsFirstDivergence(t *testing.T) {
	const ticks = 600
	timeline := recordCombatTimeline(setupCombatReplayWorld, ticks, combatReplayScript)
	// Find the first recorded tick with a real PRIMARY press by a player.
	var pressTick uint32
	var pressID uint16
	for _, rt := range timeline {
		for id, in := range rt.Inputs {
			if in.Buttons&btnPrimary != 0 && pressTick == 0 {
				pressTick = rt.Tick
				pressID = id
			}
		}
		if pressTick != 0 {
			break
		}
	}
	if pressTick == 0 {
		t.Fatal("no PRIMARY press recorded in the timeline")
	}
	// Perturbation: drop that press. The replay must report that exact tick,
	// the player's action machine state change and the input applied.
	diff := replayCombatTimeline(timeline, setupCombatReplayWorld, func(tick uint32, in map[uint16]Input) map[uint16]Input {
		if tick == pressTick {
			v := in[pressID]
			v.Buttons &^= btnPrimary
			in[pressID] = v
		}
		return in
	})
	if diff == nil {
		t.Fatal("the dropped press was not detected as a divergence")
	}
	if diff.Tick != pressTick {
		t.Fatalf("first divergence reported at tick %d, want %d (the perturbed tick)\n%s", diff.Tick, pressTick, diff.Error())
	}
	if !strings.Contains(diff.Field, fmt.Sprintf("entity:%d", pressID)) {
		t.Fatalf("divergence field = %q, want the perturbed player entity %d\n%s", diff.Field, pressID, diff.Error())
	}
	if strings.Contains(diff.Got, "btn=0x0008") || !strings.Contains(diff.Input, fmt.Sprintf("%d{", pressID)) {
		t.Fatalf("divergence input not reported correctly:\n%s", diff.Error())
	}
	if diff.Want == diff.Got || !strings.Contains(diff.Input, "btn=0x0000") {
		t.Fatalf("perturbed input/state not shown:\n%s", diff.Error())
	}
	// Sanity: a mutation at a later tick reports that later tick.
	diff2 := replayCombatTimeline(timeline, setupCombatReplayWorld, func(tick uint32, in map[uint16]Input) map[uint16]Input {
		if tick == pressTick+1 {
			v := in[pressID]
			v.MoveY = 0
			v.Yaw = (v.Yaw + 1234) & 0xFFFF
			in[pressID] = v
		}
		return in
	})
	if diff2 == nil || diff2.Tick != pressTick+1 {
		t.Fatalf("second perturbation: %v", diff2)
	}
	t.Logf("first divergence: %s", diff.Error())
}
