package partywire

// The2 Hz status scheduler (M6-2C.1d): one injected-clock driver, parties
// spread evenly across the500 ms window so a dozen live parties never
// burst on the same tick. No goroutine and no ticker of its own — the
// integration layer calls Due(now) from its single loop (the same
// discipline as the party core's Expire).

import (
	"sort"
	"time"
)

// StatusInterval is the original2 Hz cadence (SOC-06/SOC-09: health,
// stamina and position of each member twice a second).
const StatusInterval = 500 * time.Millisecond

// StatusScheduler hands out the parties due for a status frame.
type StatusScheduler struct {
	interval time.Duration
	next     map[string]time.Time
	order    []string // deterministic iteration and eviction
}

// NewStatusScheduler spreads the given parties evenly across one
// interval starting at start: party i first fires at
// start + i*interval/len(ids), then every interval after that.
func NewStatusScheduler(ids []string, interval time.Duration, start time.Time) *StatusScheduler {
	if interval <= 0 {
		interval = StatusInterval
	}
	s := &StatusScheduler{interval: interval, next: map[string]time.Time{}}
	n := len(ids)
	if n == 0 {
		return s
	}
	share := interval / time.Duration(n)
	for i, id := range ids {
		if _, dup := s.next[id]; dup {
			continue
		}
		s.next[id] = start.Add(time.Duration(i) * share)
		s.order = append(s.order, id)
	}
	return s
}

// Add registers a new party (its first frame goes out on the next call
// with now at or after its due time — immediate, because a fresh party
// has no state to stagger).
func (s *StatusScheduler) Add(id string, now time.Time) {
	if _, ok := s.next[id]; ok {
		return
	}
	s.next[id] = now
	s.order = append(s.order, id)
}

// PartyIDs returns the scheduled party ids (insertion order copy) so a
// caller can diff the live set without reaching into the struct.
func (s *StatusScheduler) PartyIDs() []string {
	out := make([]string, len(s.order))
	copy(out, s.order)
	return out
}

// Remove drops a party (disbanded / the receiver left).
func (s *StatusScheduler) Remove(id string) {
	delete(s.next, id)
	for i, v := range s.order {
		if v == id {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
}

// Due returns the parties whose frame is due at now (sorted — the
// caller's iteration order must not depend on map randomness) and
// reschedules each strictly after now, so a late caller never triggers a
// catch-up burst: every party still fires once per interval, in its own
// phase.
func (s *StatusScheduler) Due(now time.Time) []string {
	var due []string
	for _, id := range s.order {
		t, ok := s.next[id]
		if !ok || now.Before(t) {
			continue
		}
		due = append(due, id)
		for !t.After(now) {
			t = t.Add(s.interval)
		}
		s.next[id] = t
	}
	sort.Strings(due)
	return due
}
