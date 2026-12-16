package control

import (
	"testing"
	"time"
)

// TestGoldenHeartbeat pins the canonical signature shared with
// nakama-server's zone_registry_test.go — any change to the input shape
// must break one of the two suites.
func TestGoldenHeartbeat(t *testing.T) {
	h := Heartbeat{
		ZoneID: "vado_gris_a", Host: "127.0.0.1", Port: 24700, Protocol: 1,
		MaxPlayers: 32, Sessions: 3, Tick: 12345, State: "live", TS: 1700000000,
	}
	got := Sign(h, []byte("shared-zone-key-0123456789abcdef"))
	if got != GoldenHeartbeat {
		t.Fatalf("golden heartbeat changed: got %s want %s", got, GoldenHeartbeat)
	}
}

func TestSignInputShape(t *testing.T) {
	h := Heartbeat{
		ZoneID: "z", Host: "h", Port: 1, Protocol: 2, MaxPlayers: 3,
		Sessions: 4, Tick: 5, State: "draining", TS: 6,
	}
	want := "zone|z|h|1|2|3|4|5|draining|6"
	if got := SigInput(h); got != want {
		t.Fatalf("SigInput = %q want %q", got, want)
	}
}

func TestSignIsDeterministicAndKeySensitive(t *testing.T) {
	h := Heartbeat{ZoneID: "z", Host: "h", Port: 1, State: "live", TS: time.Now().Unix()}
	a := Sign(h, []byte("key-1"))
	b := Sign(h, []byte("key-1"))
	c := Sign(h, []byte("key-2"))
	if a != b {
		t.Fatal("signing must be deterministic")
	}
	if a == c {
		t.Fatal("different keys must produce different signatures")
	}
	if a == "" {
		t.Fatal("empty signature")
	}
}
