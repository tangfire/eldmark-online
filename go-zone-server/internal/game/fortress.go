package game

import "math"

// Fortress state machine: a faithful Go port of eldmark-original
// scripts/shared/war/fortress_state.gd + fortress_definition.gd and
// fortress_presence.gd (docs/fortress.md sections 1.1-1.5). Pure, tick-based,
// no nodes: World advances it every tick (controller step 4b) and applies the
// effects itself. See architecture/FORTRESS_MIGRATION.md for the table.

// FortressPhase mirrors FortressState.Phase.
type FortressPhase uint8

const (
	PhaseGarrisoned FortressPhase = iota
	PhaseVulnerable
	PhaseCapturing
	PhaseConsolidating
)

// War event ids (war_events.gd): the payload of the broadcast notice.
const (
	WarUnderAttack      = 1
	WarCaptainDown      = 2
	WarCaptureStarted   = 3
	WarCaptureContested = 4
	WarGateBroken       = 5
	WarFortCaptured     = 6
	WarFortReset        = 7
)

// State-machine constants (fortress_state.gd).
const (
	// ProgressPerCaptureTick: P = capture_ticks * 12 (30 s -> 1800 -> 21600).
	ProgressPerCaptureTick = 12
	// EmptyDecayRate is the third of a single attacker's speed.
	EmptyDecayRate = -4
	// ForeignDecayRate applies when only non-capturers are inside.
	ForeignDecayRate = -24
	// Notice throttles: one attack notice a minute, one contest per 10 s.
	WarAttackNoticeTicks    = 3600
	WarContestedNoticeTicks = 600
	// Presence is recounted every 6 ticks and kept in between.
	PresenceRecountTicks = 6
	// NoTick marks "never/none" in tick fields (GDScript's -1).
	NoTick int64 = -1
)

// FortressDefinition mirrors FortressDefinition (.tres data in seconds;
// capture_ticks etc. convert with round(s*60) like CombatCatalog).
type FortressDefinition struct {
	ID                   string
	DisplayName          string
	CaptureSeconds       float64
	DecayAfterEmptySec   float64
	CircleHeightM        float64
	GateHealth           int
	ConsolidationSeconds float64
	CaptainRespawnSec    float64
	GuardRespawnSec      float64
	UnderAttackSeconds   float64
	GateRepairAfterSec   float64
	ResetToNeutralSec    float64 // tests only; 0 = never
	// PassiveDefenders is a slice E2E knob (FORTRESS_MIGRATION section 3):
	// the garrison neither perceives nor attacks and carries 100 HP, so the
	// graphical acceptance can play the capture choreography without a fight.
	// The original has no such flag; combat is covered by the M5 NPC slice.
	PassiveDefenders bool
}

func secondsToTicks(s float64) int64 { return int64(math.Round(s * 60)) }

func (d FortressDefinition) captureTicks() int64 {
	t := secondsToTicks(d.CaptureSeconds)
	if t < 1 {
		t = 1
	}
	return t
}
func (d FortressDefinition) decayAfterEmptyTicks() int64 { return secondsToTicks(d.DecayAfterEmptySec) }
func (d FortressDefinition) consolidationTicks() int64   { return secondsToTicks(d.ConsolidationSeconds) }
func (d FortressDefinition) captainRespawnTicks() int64  { return secondsToTicks(d.CaptainRespawnSec) }
func (d FortressDefinition) guardRespawnTicks() int64    { return secondsToTicks(d.GuardRespawnSec) }
func (d FortressDefinition) underAttackTicks() int64     { return secondsToTicks(d.UnderAttackSeconds) }
func (d FortressDefinition) gateRepairAfterTicks() int64 { return secondsToTicks(d.GateRepairAfterSec) }
func (d FortressDefinition) resetToNeutralTicks() int64  { return secondsToTicks(d.ResetToNeutralSec) }

// FortressState is the pure capture/gate/captain state of one fort.
// Tick fields are int64 with NoTick = -1, exactly like the GDScript original.
type FortressState struct {
	Owner                   int
	Phase                   FortressPhase
	PhaseTick               int64
	CaptainAlive            bool
	CaptainRespawnTick      int64
	GuardsAlive             int
	GuardsRespawnTick       int64
	GateHealth              int
	GateMax                 int
	GateLastDamageTick      int64
	CaptureRealm            int
	CaptureStartTick        int64
	CaptureRate             int
	CaptureProgressAtStart  int
	Contested               bool
	EmptySinceTick          int64
	UnderAttackUntilTick    int64
	LastAttackNoticeTick    int64
	LastContestedNoticeTick int64
	Presence                [4]int
	ProgressMax             int
	LastResetTick           int64
	CaptureRateMultiplier   int

	// Definition constants copied at creation (the interface methods do not
	// receive the definition in the original either).
	captainRespawnTicks int64
	underAttackTicks    int64
	gateRepairTicks     int64
	// Largest guard count ever seen in the current garrison: the missing ones
	// are those that respawn.
	guardsExpected int
}

// InitialFortressState is a newly created fort: neutral, Hollow-garrisoned,
// gate intact, no capture.
func InitialFortressState(def FortressDefinition, tick int64) *FortressState {
	s := &FortressState{}
	s.configure(def)
	s.PhaseTick = tick
	s.CaptureStartTick = tick
	s.LastResetTick = tick
	s.GateHealth = def.GateHealth
	s.GateMax = def.GateHealth
	s.CaptainAlive = true
	// The GDScript members default to NO_TICK (-1); Go's zero value (0) would
	// read as "a notice/repair at tick 0" and break the throttles.
	s.CaptainRespawnTick = NoTick
	s.GuardsRespawnTick = NoTick
	s.GateLastDamageTick = NoTick
	s.EmptySinceTick = NoTick
	s.LastAttackNoticeTick = NoTick
	s.LastContestedNoticeTick = NoTick
	return s
}

// RateForCount is the capture speed with n attackers inside: 12/16/20/24.
func RateForCount(n int) int {
	switch {
	case n <= 0:
		return 0
	case n == 1:
		return 12
	case n == 2:
		return 16
	case n == 3:
		return 20
	default:
		return 24
	}
}

// Advance runs one tick of the decision table (section 1.5) with the current
// presence counts and returns the war notices emitted, in order.
func (s *FortressState) Advance(def FortressDefinition, tick int64, presence [4]int) []int {
	s.Presence = presence
	if resetTicks := def.resetToNeutralTicks(); resetTicks > 0 && tick-s.LastResetTick >= resetTicks {
		return s.ResetToNeutral(def, tick)
	}
	s.armGuardsTimer(def, tick)
	switch s.Phase {
	case PhaseVulnerable:
		return s.advanceVulnerable(def, tick)
	case PhaseCapturing:
		return s.advanceCapturing(def, tick)
	case PhaseConsolidating:
		if tick-s.PhaseTick >= def.consolidationTicks() {
			s.enterGarrisoned(tick)
		}
	}
	return nil
}

// OnCaptainDied kills the guarding captain: GARRISONED -> VULNERABLE with the
// respawn deadline armed; any other phase does nothing.
func (s *FortressState) OnCaptainDied(tick int64) []int {
	if s.Phase != PhaseGarrisoned || !s.CaptainAlive {
		return nil
	}
	s.CaptainAlive = false
	s.Phase = PhaseVulnerable
	s.PhaseTick = tick
	s.CaptainRespawnTick = tick + s.captainRespawnTicks
	return []int{WarCaptainDown}
}

// RespawnCaptain is the Hollow's early "full respawn": back to GARRISONED
// with the captain alive, only while VULNERABLE.
func (s *FortressState) RespawnCaptain(tick int64) bool {
	if s.Phase != PhaseVulnerable {
		return false
	}
	s.enterGarrisoned(tick)
	return true
}

// OnGateDamaged subtracts health, records the hit, marks the fort under
// attack and returns the UNDER_ATTACK (throttled) and GATE_BROKEN notices.
func (s *FortressState) OnGateDamaged(tick int64, amount int) []int {
	if amount <= 0 || s.GateHealth <= 0 {
		return nil
	}
	s.GateHealth -= amount
	if s.GateHealth < 0 {
		s.GateHealth = 0
	}
	s.GateLastDamageTick = tick
	s.markUnderAttack(tick)
	var events []int
	if s.ClaimAttackNotice(tick) {
		events = append(events, WarUnderAttack)
	}
	if s.GateHealth == 0 {
		events = append(events, WarGateBroken)
	}
	return events
}

// OnDefenderDamaged only refreshes the under-attack window; the notice is
// requested separately with ClaimAttackNotice.
func (s *FortressState) OnDefenderDamaged(tick int64) { s.markUnderAttack(tick) }

// ClaimAttackNotice grants the UNDER_ATTACK notice at most once a minute.
func (s *FortressState) ClaimAttackNotice(tick int64) bool {
	if s.LastAttackNoticeTick != NoTick && tick-s.LastAttackNoticeTick < WarAttackNoticeTicks {
		return false
	}
	s.LastAttackNoticeTick = tick
	return true
}

// SetGuardsAlive reports the living garrison guards; the highest count ever
// given is the full garrison (the missing ones respawn).
func (s *FortressState) SetGuardsAlive(n int) {
	if n < 0 {
		n = 0
	}
	s.GuardsAlive = n
	if n > s.guardsExpected {
		s.guardsExpected = n
	}
	if s.GuardsAlive >= s.guardsExpected {
		s.GuardsRespawnTick = NoTick
	}
}

// GuardsRespawnDue reports whether the missing guards should be replaced now
// (GARRISONED or VULNERABLE, guard_respawn_s since they were noticed missing).
func (s *FortressState) GuardsRespawnDue(tick int64) bool {
	if s.Phase != PhaseGarrisoned && s.Phase != PhaseVulnerable {
		return false
	}
	return s.GuardsRespawnTick != NoTick && s.GuardsAlive < s.guardsExpected &&
		tick >= s.GuardsRespawnTick
}

// ResetToNeutral returns the fort to the Hollow (periodic reset or command):
// GARRISONED, gate intact, capture cleared; players inside are not moved.
func (s *FortressState) ResetToNeutral(def FortressDefinition, tick int64) []int {
	s.configure(def)
	s.Owner = 0
	s.Phase = PhaseGarrisoned
	s.PhaseTick = tick
	s.CaptainAlive = true
	s.CaptainRespawnTick = NoTick
	s.GuardsAlive = 0
	s.GuardsRespawnTick = NoTick
	s.guardsExpected = 0
	s.GateHealth = def.GateHealth
	s.GateMax = def.GateHealth
	s.GateLastDamageTick = NoTick
	s.clearCapture(tick)
	s.UnderAttackUntilTick = tick
	s.LastAttackNoticeTick = NoTick
	s.LastContestedNoticeTick = NoTick
	s.LastResetTick = tick
	return []int{WarFortReset}
}

// ProgressAt is clamp(p0 + rate*(t - t0), 0, P), floored.
func (s *FortressState) ProgressAt(tick int64) int {
	v := float64(s.CaptureProgressAtStart) + float64(s.CaptureRate)*float64(tick-s.CaptureStartTick)
	p := int(math.Floor(v))
	if p < 0 {
		return 0
	}
	if p > s.ProgressMax {
		return s.ProgressMax
	}
	return p
}

// IsCircleActive reports whether presence counts for capture (VULNERABLE or
// CAPTURING).
func (s *FortressState) IsCircleActive() bool {
	return s.Phase == PhaseVulnerable || s.Phase == PhaseCapturing
}

// IsGateBroken reports gate health 0.
func (s *FortressState) IsGateBroken() bool { return s.GateHealth <= 0 }

// GateRepairDue reports whether gate_repair_after_s passed since the last hit.
func (s *FortressState) GateRepairDue(tick int64) bool {
	return s.GateHealth < s.GateMax && s.GateLastDamageTick != NoTick &&
		tick-s.GateLastDamageTick >= s.gateRepairTicks
}

// RepairGate fully repairs the gate.
func (s *FortressState) RepairGate() {
	s.GateHealth = s.GateMax
	s.GateLastDamageTick = NoTick
}

// EventRealm is the realm that accompanies a notice: the capturer for the
// capture ones, the owner for FORT_CAPTURED, 0 for the reset and the caller
// (the blow's realm) for the rest (war_events / FortressState.event_realm).
func (s *FortressState) EventRealm(event int, callerRealm int) int {
	switch event {
	case WarCaptureStarted, WarCaptureContested:
		return s.CaptureRealm
	case WarFortCaptured:
		return s.Owner
	case WarFortReset:
		return 0
	}
	return callerRealm
}

// --- internal -----------------------------------------------------------------------------

func (s *FortressState) configure(def FortressDefinition) {
	s.ProgressMax = int(def.captureTicks()) * ProgressPerCaptureTick
	s.captainRespawnTicks = def.captainRespawnTicks()
	s.underAttackTicks = def.underAttackTicks()
	s.gateRepairTicks = def.gateRepairAfterTicks()
}

func (s *FortressState) markUnderAttack(tick int64) {
	until := tick + s.underAttackTicks
	if until > s.UnderAttackUntilTick {
		s.UnderAttackUntilTick = until
	}
}

// armGuardsTimer starts the guards' respawn countdown the first time they are
// noticed missing.
func (s *FortressState) armGuardsTimer(def FortressDefinition, tick int64) {
	if s.GuardsRespawnTick == NoTick && s.GuardsAlive < s.guardsExpected &&
		(s.Phase == PhaseGarrisoned || s.Phase == PhaseVulnerable) {
		s.GuardsRespawnTick = tick + def.guardRespawnTicks()
	}
}

// contest marks the contest; returns whether the CONTESTED notice is due
// (only on entering it, at most once every 10 s).
func (s *FortressState) contest(tick int64) bool {
	if s.Contested {
		return false
	}
	s.Contested = true
	if s.LastContestedNoticeTick == NoTick ||
		tick-s.LastContestedNoticeTick >= WarContestedNoticeTicks {
		s.LastContestedNoticeTick = tick
		return true
	}
	return false
}

func (s *FortressState) enterGarrisoned(tick int64) {
	s.Phase = PhaseGarrisoned
	s.PhaseTick = tick
	s.CaptainAlive = true
	s.CaptainRespawnTick = NoTick
	s.Contested = false
	s.clearCapture(tick)
}

func (s *FortressState) clearCapture(tick int64) {
	s.CaptureRealm = 0
	s.CaptureStartTick = tick
	s.CaptureRate = 0
	s.CaptureProgressAtStart = 0
	s.Contested = false
	s.EmptySinceTick = NoTick
}

// attackerRealms are the realms with players inside that are not the owner.
func (s *FortressState) attackerRealms() []int {
	var out []int
	for realm := 1; realm <= 3; realm++ {
		if realm != s.Owner && s.Presence[realm] > 0 {
			out = append(out, realm)
		}
	}
	return out
}

// ownerPresent reports whether owner-realm players are inside (never for a
// neutral fort).
func (s *FortressState) ownerPresent() bool {
	return s.Owner != 0 && s.Presence[s.Owner] > 0
}

func (s *FortressState) advanceVulnerable(_ FortressDefinition, tick int64) []int {
	if s.CaptainRespawnTick != NoTick && tick >= s.CaptainRespawnTick {
		s.enterGarrisoned(tick)
		return nil
	}
	attackers := s.attackerRealms()
	ownerHere := s.ownerPresent()
	switch {
	case len(attackers) == 1 && !ownerHere:
		s.Contested = false
		s.startCapture(tick, attackers[0])
		return []int{WarCaptureStarted}
	case len(attackers) >= 2 || (len(attackers) == 1 && ownerHere):
		if s.contest(tick) {
			return []int{WarCaptureContested}
		}
	default:
		s.Contested = false
	}
	return nil
}

// startCapture begins (or switches) the capture by realm at progress 0.
func (s *FortressState) startCapture(tick int64, realm int) {
	if s.Phase != PhaseCapturing {
		s.Phase = PhaseCapturing
		s.PhaseTick = tick
	}
	s.CaptureRealm = realm
	s.CaptureStartTick = tick
	s.CaptureProgressAtStart = 0
	mult := s.CaptureRateMultiplier
	if mult < 1 {
		mult = 1
	}
	s.CaptureRate = RateForCount(s.Presence[realm]) * mult
	s.Contested = false
	s.EmptySinceTick = NoTick
}

func (s *FortressState) advanceCapturing(def FortressDefinition, tick int64) []int {
	progress := s.ProgressAt(tick)
	if progress >= s.ProgressMax {
		s.completeCapture(tick)
		return []int{WarFortCaptured}
	}

	captors := s.Presence[s.CaptureRealm]
	others := 0
	for realm := 1; realm <= 3; realm++ {
		if realm != s.CaptureRealm {
			others += s.Presence[realm]
		}
	}
	var events []int
	newRate := s.CaptureRate
	mult := s.CaptureRateMultiplier
	if mult < 1 {
		mult = 1
	}
	switch {
	case captors > 0 && others == 0:
		s.Contested = false
		s.EmptySinceTick = NoTick
		newRate = RateForCount(captors) * mult
	case captors > 0:
		s.EmptySinceTick = NoTick
		if s.contest(tick) {
			events = append(events, WarCaptureContested)
		}
		newRate = 0
	case others > 0:
		s.Contested = false
		s.EmptySinceTick = NoTick
		newRate = ForeignDecayRate
	default:
		s.Contested = false
		if s.EmptySinceTick == NoTick {
			s.EmptySinceTick = tick
		}
		if tick-s.EmptySinceTick >= def.decayAfterEmptyTicks() {
			newRate = EmptyDecayRate
		} else {
			newRate = 0
		}
	}
	if newRate != s.CaptureRate {
		s.CaptureProgressAtStart = progress
		s.CaptureStartTick = tick
		s.CaptureRate = newRate
	}

	// At progress 0 and not advancing: the single attacker realm takes the
	// capture; otherwise it falls back to VULNERABLE.
	if progress <= 0 && newRate <= 0 {
		attackers := s.attackerRealms()
		if len(attackers) == 1 && !s.ownerPresent() {
			s.startCapture(tick, attackers[0])
			events = append(events, WarCaptureStarted)
		} else {
			s.fallBackToVulnerable(tick)
		}
	}
	return events
}

func (s *FortressState) fallBackToVulnerable(tick int64) {
	s.Phase = PhaseVulnerable
	s.PhaseTick = tick
	s.CaptainRespawnTick = tick + s.captainRespawnTicks
	wasContested := s.Contested
	s.clearCapture(tick)
	s.Contested = wasContested
}

// completeCapture: the capturer becomes the owner, the gate is repaired and
// consolidation begins (the previous owner's defenders are withdrawn by the
// controller).
func (s *FortressState) completeCapture(tick int64) {
	s.Owner = s.CaptureRealm
	s.Phase = PhaseConsolidating
	s.PhaseTick = tick
	s.CaptainAlive = false
	s.CaptainRespawnTick = NoTick
	s.GuardsAlive = 0
	s.GuardsRespawnTick = NoTick
	s.guardsExpected = 0
	s.GateHealth = s.GateMax
	s.GateLastDamageTick = NoTick
	s.clearCapture(tick)
}
