package reward

import (
	"io"
	"log/slog"
	"testing"
)

// A full queue drops observably (bounded durability, no redelivery):
// the65th item is refused, counted, and the settler never blocks the
// tick.
func TestSettlerFullQueueIsObservable(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := NewSettler("http://127.0.0.1:1", "key", []byte("ticket"), "z1", log)
	// NOTE: Start() is deliberately NOT called — the queue stays full
	// and every Submit beyond the64-item capacity must drop.
	for i := 0; i < 64; i++ {
		s.Submit(Grant{GrantID: "g", CharacterID: "c", UserID: "u"})
	}
	if s.Dropped() != 0 {
		t.Fatalf("dropped before the cap: %d", s.Dropped())
	}
	for i := 0; i < 3; i++ {
		s.Submit(Grant{GrantID: "g2", CharacterID: "c", UserID: "u"})
	}
	if s.Dropped() != 3 {
		t.Fatalf("dropped = %d, want3 (the cap is64)", s.Dropped())
	}
	// gameplay items count too (same bounded queue)
	s.SubmitGameplay(GameplayEvent{EventID: "e", Type: "kill_npc", Target: "t"})
	if s.Dropped() != 4 {
		t.Fatalf("dropped after gameplay = %d, want4", s.Dropped())
	}
}
