package partywire

// The2 Hz scheduler: parties spread across the window, one frame each
// per interval, deterministic order, no catch-up bursts, add/remove.

import (
	"testing"
	"time"
)

func TestSchedulerStaggersParties(t *testing.T) {
	start := time.Unix(1700000000, 0)
	ids := []string{"p4", "p1", "p3", "p2"} // deliberately unsorted input
	s := NewStatusScheduler(ids, StatusInterval, start)

	// initial phases are distinct, inside one interval, and input-order
	// independent (the id order does not leak into the phase map)
	seen := map[time.Time]string{}
	for _, id := range ids {
		phase := s.next[id]
		if phase.Before(start) || !phase.Before(start.Add(StatusInterval)) {
			t.Fatalf("%s phase %v outside [%v, %v)", id, phase, start, start.Add(StatusInterval))
		}
		if other, dup := seen[phase]; dup {
			t.Fatalf("%s and %s share the phase %v", other, id, phase)
		}
		seen[phase] = id
	}

	// over two seconds every party fires exactly four times (2 s /500 ms)
	s = NewStatusScheduler(ids, StatusInterval, start)
	fires := map[string]int{}
	last := map[string]time.Time{}
	for d := time.Duration(0); d < 2*time.Second; d += 10 * time.Millisecond {
		now := start.Add(d)
		for _, id := range s.Due(now) {
			fires[id]++
			if prev, ok := last[id]; ok && now.Sub(prev) < StatusInterval {
				t.Fatalf("%s fired again after %v (<500 ms)", id, now.Sub(prev))
			}
			last[id] = now
		}
	}
	for _, id := range ids {
		if fires[id] != 4 {
			t.Fatalf("%s fired %d times in2 s, want4", id, fires[id])
		}
	}
}

// A late caller never triggers a catch-up burst: missing several
// intervals yields ONE frame, and the phase continues afterwards.
func TestSchedulerNoCatchUpBurst(t *testing.T) {
	start := time.Unix(1700000000, 0)
	s := NewStatusScheduler([]string{"p1"}, StatusInterval, start)

	if due := s.Due(start); len(due) != 1 {
		t.Fatalf("first tick = %v", due)
	}
	// the caller slept through three intervals
	late := start.Add(3*StatusInterval + 100*time.Millisecond)
	due := s.Due(late)
	if len(due) != 1 {
		t.Fatalf("late tick returned %d parties, want1 (no burst)", len(due))
	}
	// immediately after: nothing due (phase pushed past now)
	if due := s.Due(late.Add(time.Millisecond)); len(due) != 0 {
		t.Fatalf("back-to-back tick = %v, want none", due)
	}
	// and the next frame lands one interval after the late one
	if due := s.Due(late.Add(StatusInterval)); len(due) != 1 {
		t.Fatalf("next interval = %v, want the party", due)
	}
}

func TestSchedulerAddRemove(t *testing.T) {
	start := time.Unix(1700000000, 0)
	s := NewStatusScheduler([]string{"p1"}, StatusInterval, start)
	s.Add("p2", start) // a fresh party fires immediately
	if due := s.Due(start); len(due) != 2 {
		t.Fatalf("due = %v, want both", due)
	}
	s.Remove("p1")
	if due := s.Due(start.Add(StatusInterval)); len(due) != 1 || due[0] != "p2" {
		t.Fatalf("after remove = %v, want [p2]", due)
	}
	s.Remove("p2")
	if due := s.Due(start.Add(10 * StatusInterval)); len(due) != 0 {
		t.Fatalf("empty scheduler = %v", due)
	}
}
