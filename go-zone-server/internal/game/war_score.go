package game

// Per-player war counters: the score_keeper.gd subset this slice keeps
// (captures, gate damage, circle time). The rewards of docs/platform.md §8
// (merits, persistent progression) are out of scope; what exists is the
// trigger points those rewards would hang on (architecture/
// FORTRESS_MIGRATION.md).

// WarScore accumulates the war counters of one zone.
type WarScore struct {
	Captures    map[uint16]int
	GateDamage  map[uint16]int
	CircleTicks map[uint16]int
}

// NewWarScore returns an empty scoreboard.
func NewWarScore() *WarScore {
	return &WarScore{
		Captures:    map[uint16]int{},
		GateDamage:  map[uint16]int{},
		CircleTicks: map[uint16]int{},
	}
}

// AwardCaptures is the capture reward trigger: everyone of the new owner who
// was inside the circle when the capture completed gets one capture
// (score_keeper.add_capture + fortress_captured, docs/platform.md §8).
func (s *WarScore) AwardCaptures(inCircle []uint16) {
	for _, id := range inCircle {
		s.Captures[id]++
	}
}

// AddGateDamage records damage dealt to a fortress gate.
func (s *WarScore) AddGateDamage(attacker uint16, amount int) {
	if amount <= 0 {
		return
	}
	s.GateDamage[attacker] += amount
}

// AddCircleTicks accrues presence time in an active circle (one recount =
// PresenceRecountTicks).
func (s *WarScore) AddCircleTicks(player uint16, ticks int) {
	s.CircleTicks[player] += ticks
}
