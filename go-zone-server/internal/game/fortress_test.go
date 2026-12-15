package game

import "testing"

// testDef is a fast fortress for the state-machine tests (same shape as
// VadoGris, seconds scaled down where the test needs speed).
func testDef() FortressDefinition {
	return FortressDefinition{
		ID:                   "test_fort",
		DisplayName:          "Test Fort",
		CaptureSeconds:       30, // P = 30*60*12 = 21600
		DecayAfterEmptySec:   5,
		CircleHeightM:        4,
		GateHealth:           9000,
		ConsolidationSeconds: 2,
		CaptainRespawnSec:    5,
		GuardRespawnSec:      3,
		UnderAttackSeconds:   1,
		GateRepairAfterSec:   4,
		ResetToNeutralSec:    0,
	}
}

// TestVadoFortDefinitionMatchesOriginal pins the served fortress table to
// docs/fortress.md section 1.1 and the marker geometry to
// docs/zones/vado_gris.md.
func TestVadoFortDefinitionMatchesOriginal(t *testing.T) {
	def := VadoFortDefinition()
	if def.ID != "vado_gris_fort" || def.DisplayName != "Fuerte del Vado Gris" {
		t.Fatalf("identity = %q/%q", def.ID, def.DisplayName)
	}
	if def.CaptureSeconds != 30 || def.DecayAfterEmptySec != 5 || def.CircleHeightM != 4 ||
		def.GateHealth != 9000 || def.ConsolidationSeconds != 120 ||
		def.CaptainRespawnSec != 300 || def.GuardRespawnSec != 180 ||
		def.UnderAttackSeconds != 30 || def.GateRepairAfterSec != 300 ||
		def.ResetToNeutralSec != 0 {
		t.Fatalf("definition table drifted: %+v", def)
	}
	center, radius := VadoFortCircle()
	if center != (Vec3{X: -8.5, Y: 10.2, Z: 0}) || radius != 5 {
		t.Fatalf("circle = %v r=%v, want (-8.5,10.2,0) r=5", center, radius)
	}
	gateCenter, gateHalf := VadoGate()
	// x=-20 matches the client's FortGate node (visual and damage agree).
	if gateCenter.X != -20 || gateHalf.Z != 2 {
		t.Fatalf("gate = %v half %v", gateCenter, gateHalf)
	}
	if P := int(def.captureTicks()) * ProgressPerCaptureTick; P != 21600 {
		t.Fatalf("progress max = %d, want 21600", P)
	}
}

// TestFortressInitialState: a new fort is neutral, garrisoned by the Hollow,
// with an intact gate and no capture.
func TestFortressInitialState(t *testing.T) {
	def := testDef()
	s := InitialFortressState(def, 100)
	if s.Owner != 0 || s.Phase != PhaseGarrisoned || !s.CaptainAlive {
		t.Fatalf("initial = owner %d phase %d captain %v", s.Owner, s.Phase, s.CaptainAlive)
	}
	if s.GateHealth != 9000 || s.GateMax != 9000 || s.IsGateBroken() {
		t.Fatalf("gate = %d/%d", s.GateHealth, s.GateMax)
	}
	if s.ProgressAt(100) != 0 || s.CaptureRealm != 0 || s.Contested {
		t.Fatalf("capture must start empty: %+v", s)
	}
	if s.PhaseTick != 100 || s.LastResetTick != 100 {
		t.Fatalf("ticks = %d/%d", s.PhaseTick, s.LastResetTick)
	}
}

// TestCaptainDeathOpensCircleAndRespawns: the guarding captain's death opens
// the circle exactly once, and the captain returns at its deadline when
// nobody captures (decision table rows 1 and 3).
func TestCaptainDeathOpensCircleAndRespawns(t *testing.T) {
	def := testDef()
	s := InitialFortressState(def, 0)

	evs := s.OnCaptainDied(50)
	if len(evs) != 1 || evs[0] != WarCaptainDown {
		t.Fatalf("events = %v, want [captain_down]", evs)
	}
	if s.Phase != PhaseVulnerable || s.CaptainAlive || s.CaptainRespawnTick != 50+300 {
		t.Fatalf("after death: phase %d captain %v respawn %d",
			s.Phase, s.CaptainAlive, s.CaptainRespawnTick)
	}
	if more := s.OnCaptainDied(51); len(more) != 0 {
		t.Fatalf("second death = %v, want none", more)
	}
	// Before the deadline the fort stays vulnerable.
	if evs := s.Advance(def, 349, [4]int{}); len(evs) != 0 || s.Phase != PhaseVulnerable {
		t.Fatalf("early respawn: evs %v phase %d", evs, s.Phase)
	}
	// At the deadline the captain returns: GARRISONED, alive.
	if evs := s.Advance(def, 350, [4]int{}); len(evs) != 0 {
		t.Fatalf("respawn events = %v", evs)
	}
	if s.Phase != PhaseGarrisoned || !s.CaptainAlive || s.CaptainRespawnTick != NoTick {
		t.Fatalf("respawned: phase %d captain %v", s.Phase, s.CaptainAlive)
	}
	// A captain death while capturing does nothing (only GARRISONED opens).
	s.Phase = PhaseCapturing
	if evs := s.OnCaptainDied(400); len(evs) != 0 {
		t.Fatalf("death while capturing = %v", evs)
	}
}

// TestCaptureProgressRatesAndCompletion: the integer rates12/16/20/24 by
// attacker count, the clamped progress formula and the capture completing at
// P with the owner switch, gate repair and consolidation (rows 7 and 8).
func TestCaptureProgressRatesAndCompletion(t *testing.T) {
	def := testDef()
	s := InitialFortressState(def, 0)
	s.OnCaptainDied(10)
	p1 := [4]int{0: 0, 1: 1}
	if evs := s.Advance(def, 11, p1); len(evs) != 1 || evs[0] != WarCaptureStarted {
		t.Fatalf("start events = %v", evs)
	}
	if s.Phase != PhaseCapturing || s.CaptureRealm != 1 || s.CaptureRate != 12 {
		t.Fatalf("capture start: phase %d realm %d rate %d", s.Phase, s.CaptureRealm, s.CaptureRate)
	}
	// One attacker: +12/tick from the anchor.
	if got := s.ProgressAt(111); got != 12*100 {
		t.Fatalf("progress at 111 = %d, want 1200", got)
	}
	// Two attackers: the rate re-anchors and doubles-ish (16/tick).
	s.Advance(def, 211, [4]int{1: 2})
	if s.CaptureRate != 16 {
		t.Fatalf("rate with 2 attackers = %d, want 16", s.CaptureRate)
	}
	if got := s.ProgressAt(311); got != s.CaptureProgressAtStart+16*100 {
		t.Fatalf("progress after re-anchor = %d, want %d", got, s.CaptureProgressAtStart+16*100)
	}
	// Four or more attackers cap at 24.
	s.Advance(def, 411, [4]int{1: 4})
	if s.CaptureRate != 24 {
		t.Fatalf("rate with 4 attackers = %d, want 24", s.CaptureRate)
	}
	// Damage the gate first so the completion's repair is observable.
	s.GateHealth = 5000
	s.GateLastDamageTick = 400
	// Far in the future the progress clamps at P and the capture completes.
	evs := s.Advance(def, 5000, [4]int{1: 2})
	if len(evs) != 1 || evs[0] != WarFortCaptured {
		t.Fatalf("completion events = %v", evs)
	}
	if s.Owner != 1 || s.Phase != PhaseConsolidating || s.CaptainAlive {
		t.Fatalf("after capture: owner %d phase %d captain %v", s.Owner, s.Phase, s.CaptainAlive)
	}
	if s.GateHealth != s.GateMax || s.GateLastDamageTick != NoTick {
		t.Fatalf("gate not repaired on capture: %d", s.GateHealth)
	}
	if s.CaptureRealm != 0 || s.CaptureRate != 0 || s.ProgressAt(5000) != 0 {
		t.Fatalf("capture not cleared: %+v", s)
	}
	if s.EventRealm(WarFortCaptured, 0) != 1 {
		t.Fatalf("captured notice realm = %d, want the new owner", s.EventRealm(WarFortCaptured, 0))
	}
}

// TestCaptureContestFreezes: two sides inside freeze the capture and raise
// the contested notice on entering the contest, throttled to one per 10 s
// (rows 4 and 5 of the table).
func TestCaptureContestFreezes(t *testing.T) {
	def := testDef()
	s := InitialFortressState(def, 0)
	s.OnCaptainDied(10)
	// VULNERABLE with two attacker realms: contested, no capture.
	evs := s.Advance(def, 11, [4]int{1: 1, 2: 1})
	if len(evs) != 1 || evs[0] != WarCaptureContested || s.Phase != PhaseVulnerable {
		t.Fatalf("two realms: evs %v phase %d", evs, s.Phase)
	}
	if !s.Contested {
		t.Fatal("not marked contested")
	}
	// Owner and attacker inside also contests.
	s2 := InitialFortressState(def, 0)
	s2.OnCaptainDied(10)
	s2.Owner = 1
	if evs := s2.Advance(def, 11, [4]int{1: 1, 2: 1}); len(evs) != 1 ||
		evs[0] != WarCaptureContested {
		t.Fatalf("owner present: evs %v", evs)
	}

	// CAPTURING: capturer plus someone else freezes the rate at 0.
	s3 := InitialFortressState(def, 0)
	s3.OnCaptainDied(10)
	s3.Advance(def, 11, [4]int{1: 1})
	s3.Advance(def, 100, [4]int{1: 1, 2: 1})
	if s3.CaptureRate != 0 || !s3.Contested {
		t.Fatalf("frozen: rate %d contested %v", s3.CaptureRate, s3.Contested)
	}
	frozen := s3.ProgressAt(200)
	s3.Advance(def, 200, [4]int{1: 1, 2: 1})
	if got := s3.ProgressAt(300); got != frozen {
		t.Fatalf("progress moved while frozen: %d -> %d", frozen, got)
	}
	// The contested notice fires once on entering and then throttles for 10 s.
	s4 := InitialFortressState(def, 0)
	s4.Contested = false
	if !s4.contest(1000) {
		t.Fatal("first contest must notify")
	}
	s4.Contested = false
	if s4.contest(1001) {
		t.Fatal("contest inside the throttle must not notify")
	}
	s4.Contested = false
	if !s4.contest(1000 + WarContestedNoticeTicks) {
		t.Fatal("contest after the throttle must notify")
	}
}

// TestCaptureEmptyAndForeignDecay: an empty circle freezes for
// decay_after_empty_s and then decays at -4; only non-capturers inside decay
// at -24; at zero the capture falls back or switches capturer (rows 5-7).
func TestCaptureEmptyAndForeignDecay(t *testing.T) {
	def := testDef()
	s := InitialFortressState(def, 0)
	s.OnCaptainDied(10)
	s.Advance(def, 11, [4]int{1: 1}) // capturing, rate 12
	// First empty tick: freeze (rate 0) and stamp empty_since.
	s.Advance(def, 100, [4]int{})
	if s.CaptureRate != 0 || s.EmptySinceTick != 100 {
		t.Fatalf("freeze: rate %d empty_since %d", s.CaptureRate, s.EmptySinceTick)
	}
	// Still inside the delay: frozen.
	s.Advance(def, 100+299, [4]int{})
	if s.CaptureRate != 0 {
		t.Fatalf("decay started early: rate %d", s.CaptureRate)
	}
	// Past decay_after_empty_s (300 ticks): -4 per tick.
	s.Advance(def, 100+300, [4]int{})
	if s.CaptureRate != EmptyDecayRate {
		t.Fatalf("decay rate = %d, want %d", s.CaptureRate, EmptyDecayRate)
	}

	// Only non-capturers inside: fast decay.
	s2 := InitialFortressState(def, 0)
	s2.OnCaptainDied(10)
	s2.Advance(def, 11, [4]int{1: 1})
	s2.Advance(def, 50, [4]int{2: 1})
	if s2.CaptureRate != ForeignDecayRate {
		t.Fatalf("foreign decay = %d, want %d", s2.CaptureRate, ForeignDecayRate)
	}

	// Progress hits zero with no attacker: back to VULNERABLE with a fresh
	// captain deadline.
	s3 := InitialFortressState(def, 0)
	s3.OnCaptainDied(10)
	s3.Advance(def, 11, [4]int{1: 1})
	s3.CaptureProgressAtStart = 0
	s3.CaptureStartTick = 11
	s3.CaptureRate = EmptyDecayRate // decaying from 0
	evs := s3.Advance(def, 500, [4]int{})
	if s3.Phase != PhaseVulnerable || s3.CaptureRealm != 0 {
		t.Fatalf("fallback: phase %d realm %d (evs %v)", s3.Phase, s3.CaptureRealm, evs)
	}
	if s3.CaptainRespawnTick != 500+s3.captainRespawnTicks {
		t.Fatalf("captain deadline = %d", s3.CaptainRespawnTick)
	}

	// Progress zero with exactly one attacker realm: that realm takes over.
	s4 := InitialFortressState(def, 0)
	s4.OnCaptainDied(10)
	s4.Advance(def, 11, [4]int{1: 1})
	s4.CaptureProgressAtStart = 0
	s4.CaptureStartTick = 11
	s4.CaptureRate = EmptyDecayRate
	evs = s4.Advance(def, 500, [4]int{2: 1})
	if len(evs) != 1 || evs[0] != WarCaptureStarted || s4.CaptureRealm != 2 {
		t.Fatalf("capturer switch: evs %v realm %d", evs, s4.CaptureRealm)
	}
}

// TestGateHealthDamageRepairAndBroken: damage, the throttled attack notice,
// the broken notice, no damage once broken and the timed repair (section 3.3).
func TestGateHealthDamageRepairAndBroken(t *testing.T) {
	def := testDef()
	s := InitialFortressState(def, 0)

	evs := s.OnGateDamaged(100, 1000)
	if s.GateHealth != 8000 || s.GateLastDamageTick != 100 {
		t.Fatalf("after hit: health %d last %d", s.GateHealth, s.GateLastDamageTick)
	}
	if len(evs) != 1 || evs[0] != WarUnderAttack {
		t.Fatalf("first hit events = %v, want [under_attack]", evs)
	}
	if until := s.UnderAttackUntilTick; until != 100+def.underAttackTicks() {
		t.Fatalf("under attack until %d", until)
	}
	// The notice is throttled to one per minute.
	if evs := s.OnGateDamaged(101, 100); len(evs) != 0 {
		t.Fatalf("throttled events = %v", evs)
	}
	if evs := s.OnGateDamaged(100+WarAttackNoticeTicks, 100); len(evs) != 1 ||
		evs[0] != WarUnderAttack {
		t.Fatalf("notice after the minute = %v", evs)
	}
	// Break it: GATE_BROKEN (the attack notice is still throttled), then
	// further hits are no-ops.
	s.GateHealth = 50
	evs = s.OnGateDamaged(100+WarAttackNoticeTicks+100, 100)
	if s.GateHealth != 0 || len(evs) != 1 || evs[0] != WarGateBroken {
		t.Fatalf("break: health %d events %v", s.GateHealth, evs)
	}
	if evs := s.OnGateDamaged(100+WarAttackNoticeTicks+101, 100); len(evs) != 0 {
		t.Fatalf("hits on a broken gate = %v", evs)
	}
	// Repair after gate_repair_after_s without damage; not before.
	lastHit := int64(100 + WarAttackNoticeTicks + 100)
	if s.GateRepairDue(lastHit + def.gateRepairAfterTicks() - 1) {
		t.Fatal("repaired too early")
	}
	if !s.GateRepairDue(lastHit + def.gateRepairAfterTicks()) {
		t.Fatal("repair not due")
	}
	s.RepairGate()
	if s.GateHealth != s.GateMax || s.GateLastDamageTick != NoTick || s.GateRepairDue(9999) {
		t.Fatalf("repair: health %d", s.GateHealth)
	}
	// A hit restarts the no-damage window (a pending repair goes stale).
	s.GateHealth = 8000
	s.OnGateDamaged(10000, 100)
	if s.GateRepairDue(10000 + def.gateRepairAfterTicks() - 1) {
		t.Fatal("repair counted from the wrong hit")
	}
}

// TestConsolidationThenGarrisoned: after a capture the circle stays inactive
// for consolidation_s and then the new owner's garrison arrives (row 8).
func TestConsolidationThenGarrisoned(t *testing.T) {
	def := testDef()
	s := InitialFortressState(def, 0)
	s.OnCaptainDied(10)
	s.Advance(def, 11, [4]int{1: 1})
	s.Advance(def, 5000, [4]int{1: 1}) // completes
	if s.Phase != PhaseConsolidating {
		t.Fatalf("phase = %d, want consolidating", s.Phase)
	}
	capturedAt := s.PhaseTick
	// One tick before the deadline: still consolidating.
	s.Advance(def, capturedAt+def.consolidationTicks()-1, [4]int{})
	if s.Phase != PhaseConsolidating {
		t.Fatalf("consolidated early at %d", capturedAt)
	}
	// At the deadline: GARRISONED with the new owner's captain.
	s.Advance(def, capturedAt+def.consolidationTicks(), [4]int{})
	if s.Phase != PhaseGarrisoned || !s.CaptainAlive || s.Owner != 1 {
		t.Fatalf("garrisoned: phase %d captain %v owner %d", s.Phase, s.CaptainAlive, s.Owner)
	}
}

// TestGuardsRespawnTimer: the missing guards are noticed once, replenished
// after guard_respawn_s in GARRISONED/VULNERABLE only, and the timer clears
// when the garrison is whole (section 1.5 note).
func TestGuardsRespawnTimer(t *testing.T) {
	def := testDef()
	s := InitialFortressState(def, 0)
	s.SetGuardsAlive(4)
	if s.GuardsAlive != 4 || s.GuardsRespawnTick != NoTick {
		t.Fatalf("full garrison: %d/%d", s.GuardsAlive, s.GuardsRespawnTick)
	}
	s.SetGuardsAlive(2)
	// The timer arms on the next advance (first notice they are missing).
	s.Advance(def, 10, [4]int{})
	if want := int64(10) + def.guardRespawnTicks(); s.GuardsRespawnTick != want {
		t.Fatalf("armed at %d, want %d", s.GuardsRespawnTick, want)
	}
	if s.GuardsRespawnDue(s.GuardsRespawnTick - 1) {
		t.Fatal("respawned early")
	}
	if !s.GuardsRespawnDue(s.GuardsRespawnTick) {
		t.Fatal("respawn not due")
	}
	// Not while capturing.
	s.Phase = PhaseCapturing
	if s.GuardsRespawnDue(s.GuardsRespawnTick) {
		t.Fatal("guards must not respawn while capturing")
	}
	s.Phase = PhaseGarrisoned
	s.SetGuardsAlive(4)
	if s.GuardsRespawnTick != NoTick || s.GuardsRespawnDue(1<<20) {
		t.Fatal("timer must clear when the garrison is whole")
	}
}

// TestResetToNeutral: the reset returns every field to the neutral garrison
// and emits FORT_RESET (row "any").
func TestResetToNeutral(t *testing.T) {
	def := testDef()
	s := InitialFortressState(def, 0)
	s.OnCaptainDied(10)
	s.Advance(def, 11, [4]int{1: 1})
	s.OnGateDamaged(12, 500)
	evs := s.ResetToNeutral(def, 77)
	if len(evs) != 1 || evs[0] != WarFortReset {
		t.Fatalf("events = %v", evs)
	}
	if s.Owner != 0 || s.Phase != PhaseGarrisoned || !s.CaptainAlive {
		t.Fatalf("owner %d phase %d captain %v", s.Owner, s.Phase, s.CaptainAlive)
	}
	if s.GateHealth != def.GateHealth || s.GateLastDamageTick != NoTick {
		t.Fatalf("gate = %d", s.GateHealth)
	}
	if s.CaptureRealm != 0 || s.CaptureRate != 0 || s.ProgressAt(77) != 0 || s.Contested {
		t.Fatalf("capture not cleared: %+v", s)
	}
	if s.LastResetTick != 77 || s.EventRealm(WarFortReset, 3) != 0 {
		t.Fatalf("reset bookkeeping: %d", s.LastResetTick)
	}
}

// TestPresenceRules: the cylinder and the liveness/input gates of section 1.2.
func TestPresenceRules(t *testing.T) {
	def := VadoFortDefinition()
	center, radius := VadoFortCircle()
	base := PresenceCandidate{Realm: SideVardheim, Feet: center, Alive: true, Connected: true,
		LastInputTick: 100}
	if !IsPresent(def, center, radius, base, 200) {
		t.Fatal("baseline candidate must be present")
	}
	// Radius edge counts in, beyond does not.
	out := base
	out.Feet = Vec3{X: center.X + 5, Y: center.Y, Z: center.Z}
	if !IsPresent(def, center, radius, out, 200) {
		t.Fatal("the radius edge counts as inside")
	}
	out.Feet = Vec3{X: center.X + 5.01, Y: center.Y, Z: center.Z}
	if IsPresent(def, center, radius, out, 200) {
		t.Fatal("outside the radius must not count")
	}
	// Cylinder height: floor margin below, ceiling exclusive above.
	low := base
	low.Feet = Vec3{X: center.X, Y: center.Y - 1, Z: center.Z}
	if !IsPresent(def, center, radius, low, 200) {
		t.Fatal("one meter below counts")
	}
	low.Feet.Y = center.Y - 1.01
	if IsPresent(def, center, radius, low, 200) {
		t.Fatal("below the floor margin must not count")
	}
	high := base
	high.Feet = Vec3{X: center.X, Y: center.Y + def.CircleHeightM - 0.01, Z: center.Z}
	if !IsPresent(def, center, radius, high, 200) {
		t.Fatal("just below the ceiling counts")
	}
	high.Feet.Y = center.Y + def.CircleHeightM
	if IsPresent(def, center, radius, high, 200) {
		t.Fatal("the ceiling is exclusive")
	}
	// Liveness gates.
	for name, mutate := range map[string]func(*PresenceCandidate){
		"dead":         func(c *PresenceCandidate) { c.Alive = false },
		"disconnected": func(c *PresenceCandidate) { c.Connected = false },
		"downed":       func(c *PresenceCandidate) { c.Downed = true },
		"neutral side": func(c *PresenceCandidate) { c.Realm = 0 },
	} {
		c := base
		mutate(&c)
		if IsPresent(def, center, radius, c, 200) {
			t.Fatalf("%s candidate must not count", name)
		}
	}
	// No real input for 60 s stops counting.
	if IsPresent(def, center, radius, base, 100+PresenceInputTimeoutTicks) {
		t.Fatal("stale input must not count")
	}
	// CountPresence aggregates per realm.
	counts := CountPresence(def, center, radius, []PresenceCandidate{
		base, base, // two Vardheim
		{Realm: SideSolmarch, Feet: base.Feet, Alive: true, Connected: true, LastInputTick: 100},
		{Realm: SideVardheim, Feet: Vec3{X: 99, Y: center.Y}, Alive: true, Connected: true,
			LastInputTick: 100}, // outside
	}, 200)
	if counts != [4]int{0, 2, 1, 0} {
		t.Fatalf("counts = %v, want [0 2 1 0]", counts)
	}
}

// TestRespawnRules: camps are realm-locked, fort markers need ownership, the
// garrisoned phase and a quiet fort (section 5).
func TestRespawnRules(t *testing.T) {
	def := testDef()
	forts := map[string]*FortressState{VadoFortID: InitialFortressState(def, 0)}
	points := append(VadoCamps(), RespawnPoint{Pos: Vec3{X: 1, Y: 10.2, Z: 1},
		Fortress: VadoFortID})

	// Neutral fort: only the realm's camp is valid.
	if got := PointsFor(SideVardheim, points, forts, 0); len(got) != 1 || got[0] != 0 {
		t.Fatalf("neutral fort: valid %v, want only the camp", got)
	}
	// Owned and garrisoned: the fort marker joins for the owner only.
	forts[VadoFortID].Owner = SideVardheim
	if got := PointsFor(SideVardheim, points, forts, 0); len(got) != 2 {
		t.Fatalf("owner: valid %v, want camp+fort", got)
	}
	if got := PointsFor(SideSolmarch, points, forts, 0); len(got) != 1 || got[0] != 1 {
		t.Fatalf("other realm: valid %v, want only their camp (index 1)", got)
	}
	// Under attack: the fort marker drops out until the window passes.
	forts[VadoFortID].UnderAttackUntilTick = 100
	if got := PointsFor(SideVardheim, points, forts, 99); len(got) != 1 {
		t.Fatalf("under attack: valid %v", got)
	}
	if got := PointsFor(SideVardheim, points, forts, 100); len(got) != 2 {
		t.Fatalf("after the window: valid %v", got)
	}
	// Not garrisoned: invalid even for the owner.
	forts[VadoFortID].Phase = PhaseVulnerable
	if got := PointsFor(SideVardheim, points, forts, 200); len(got) != 1 {
		t.Fatalf("vulnerable fort: valid %v", got)
	}
	// A fort missing from the map is never valid.
	if IsPointValid(SideVardheim, RespawnPoint{Fortress: "ghost"}, forts, 0) {
		t.Fatal("unknown fort must be invalid")
	}
	// Neither marker: never offered.
	if IsPointValid(SideVardheim, RespawnPoint{}, forts, 0) {
		t.Fatal("markerless point must be invalid")
	}
	// RespawnPointFor prefers the fort, falls back to the camp.
	forts[VadoFortID].Phase = PhaseGarrisoned
	forts[VadoFortID].UnderAttackUntilTick = NoTick
	p, ok := RespawnPointFor(SideVardheim, points, forts, 0)
	if !ok || p.Fortress != VadoFortID {
		t.Fatalf("fort pick = %+v ok=%v", p, ok)
	}
	forts[VadoFortID].Owner = SideSolmarch
	p, ok = RespawnPointFor(SideVardheim, points, forts, 0)
	if !ok || p.Realm != SideVardheim {
		t.Fatalf("camp fallback = %+v ok=%v", p, ok)
	}
}

// TestWarScoreRewards: the capture reward trigger pays everyone of the new
// owner who was inside the circle, and the counters accumulate
// (score_keeper subset; docs/platform.md §8).
func TestWarScoreRewards(t *testing.T) {
	s := NewWarScore()
	s.AwardCaptures([]uint16{3, 5, 8})
	s.AwardCaptures([]uint16{3})
	if s.Captures[3] != 2 || s.Captures[5] != 1 || s.Captures[8] != 1 {
		t.Fatalf("captures = %v", s.Captures)
	}
	s.AddGateDamage(5, 350)
	s.AddGateDamage(5, 10)
	s.AddGateDamage(3, -5) // ignored
	if s.GateDamage[5] != 360 || s.GateDamage[3] != 0 {
		t.Fatalf("gate damage = %v", s.GateDamage)
	}
	s.AddCircleTicks(5, 6)
	s.AddCircleTicks(5, 6)
	if s.CircleTicks[5] != 12 {
		t.Fatalf("circle ticks = %d", s.CircleTicks[5])
	}
}

// TestCanDamageAndStructureMultiplier: the faction matrix (section 5 of
// combat.md) and the structure multiplier table (fortress.md3.3).
func TestCanDamageAndStructureMultiplier(t *testing.T) {
	cases := []struct {
		a, b int
		want bool
	}{
		{SideVardheim, SideVardheim, false}, // no friendly fire
		{SideNeutral, SideNeutral, false},   // not even among the Hollow
		{SideNeutral, SideVardheim, true},   // the Hollow vs everyone
		{SideVardheim, SideNeutral, true},
		{SideVardheim, SideSolmarch, true}, // RvR zone
		{SideVardheim, SideAskarra, true},
		{9, SideVardheim, false}, // not a side
		{SideVardheim, -1, false},
	}
	for _, c := range cases {
		if got := CanDamage(c.a, c.b); got != c.want {
			t.Fatalf("CanDamage(%d,%d) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
	multipliers := map[uint8]float64{0: 0.35, 1: 0.2, 2: 1.0, 3: 0.6, 9: 1.0}
	for dtype, want := range multipliers {
		if got := StructureDamageMultiplier(dtype); got != want {
			t.Fatalf("multiplier[%d] = %v, want %v", dtype, got, want)
		}
	}
}
