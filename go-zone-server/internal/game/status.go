package game

// Party status samples (M6-2C-NIGHT-02 M): the read-only, immutable
// per-tick view of this zone's players for the party2 Hz frames. Built
// ONLY from the adapter's published snapshot — never from the live World
// on an HTTP handler path, so the tick loop never waits on a reader.
//
// What the zone can honestly know today: health (quantized), death,
// position and the zone instance. Player STAMINA is not tracked by this
// slice and travels as an explicit null (never a fabricated0), and the
// remaining status bits stay0 until a real mechanic produces them.

// MemberSample is one player's status line: value types only (a fresh
// slice per call — the consumer can mutate freely). Seq is the
// response's sample sequence (same value for every sample of one
// response) — the ordering authority for same-second pulls.
type MemberSample struct {
	CharRef string
	// HealthQ is the0..255 quantized health (0 dead,1..255 alive — the
	// original EntityRecord.quantize_health scale).
	HealthQ int
	// Stamina is NULL: this slice has no authoritative stamina source
	// (explicit unknown, never a fake number).
	Stamina *int
	// Status is the partywire Status* bitmask; today only DEAD is set.
	Status  int
	X, Y, Z float64
	// Seq is the zone's per-process sample sequence (see the type doc).
	Seq uint64
}

// QuantizeHealth maps health/maxHealth to the0..255 wire scale
// (0 when dead or maxless,255 at full).
func QuantizeHealth(health, max int) int {
	if max <= 0 || health <= 0 {
		return 0
	}
	if health >= max {
		return 255
	}
	return health * 255 / max
}

// StatusSamples builds this tick's samples from a published chat
// snapshot (nil-safe: no tick has run yet → empty). Each call returns a
// fresh slice: readers never share state with the publisher.
func (a *Adapter) StatusSamples() []MemberSample {
	snap := a.ChatSnapshot()
	if snap == nil {
		return nil
	}
	// one sequence number per response: the consumer orders same-second
	// pulls by it (the request TS it echoes back is second-granular)
	seq := a.sampleSeq.Add(1)
	out := make([]MemberSample, 0, len(snap.Players))
	for _, p := range snap.Players {
		s := MemberSample{
			CharRef: p.CharRef,
			HealthQ: p.HealthQ,
			Stamina: nil, // explicit unknown (M)
			X:       p.Pos.X,
			Y:       p.Pos.Y,
			Z:       p.Pos.Z,
			Seq:     seq,
		}
		if p.Dead {
			// bit layout mirrors partywire.Status* byte for byte:
			// InCombat=1, Protected=2, Dead=4, Downed=8 (the golden
			// vector pins the contract; this module cannot import the
			// nakama internal package, so the constants are mirrored)
			s.Status |= 4 // Dead
		}
		out = append(out, s)
	}
	return out
}
