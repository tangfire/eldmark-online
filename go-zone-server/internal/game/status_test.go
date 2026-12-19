package game

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var updateStatusVector = flag.Bool("update-party-status", false,
	"rewrite testdata/party_status_v1.json from the current sampler")

func TestQuantizeHealth(t *testing.T) {
	cases := []struct{ h, max, want int }{
		{0, 100, 0}, {1, 100, 2}, {50, 100, 127}, {100, 100, 255},
		{-5, 100, 0}, {10, 0, 0}, {150, 100, 255}, // over-max clamps
	}
	for _, c := range cases {
		if got := QuantizeHealth(c.h, c.max); got != c.want {
			t.Fatalf("QuantizeHealth(%d,%d) = %d, want %d", c.h, c.max, got, c.want)
		}
	}
}

// The sampler reads the PUBLISHED snapshot (never the live world), is
// immutable to the caller, and carries explicit-unknown stamina.
func TestStatusSamplesImmutableAndExplicitUnknown(t *testing.T) {
	w := NewWorld(DefaultArena())
	a := NewAdapter(w, nil)
	alice := w.SpawnPlayer("alice", 1, Vec3{X: 1, Y: 2, Z: 3}, 0, 1)
	alice.CharRef = "cr_alice"
	alice.Health, alice.MaxHealth = 80, 100
	bob := w.SpawnPlayer("bob", 1, Vec3{X: 4}, 0, 2)
	bob.CharRef = "cr_bob"
	bob.Dead = true
	bob.Health = 0
	a.publishChatSnapshot(7)

	samples := a.StatusSamples()
	if len(samples) != 2 {
		t.Fatalf("samples = %d, want2", len(samples))
	}
	// sorted by CharRef (deterministic goldens)
	if samples[0].CharRef != "cr_alice" || samples[1].CharRef != "cr_bob" {
		t.Fatalf("order = %s, %s", samples[0].CharRef, samples[1].CharRef)
	}
	if samples[0].HealthQ != QuantizeHealth(80, 100) || samples[0].Stamina != nil {
		t.Fatalf("alice = %+v", samples[0])
	}
	if samples[1].HealthQ != 0 || samples[1].Status&4 == 0 {
		t.Fatalf("dead bob = %+v, want health0 + dead bit(4)", samples[1])
	}
	// immutability: a reader mutating its slice cannot reach the
	// published snapshot or the world
	samples[0].HealthQ = 1
	samples[0].X = 999
	again := a.StatusSamples()
	if again[0].HealthQ == 1 || again[0].X == 999 {
		t.Fatal("reader mutation leaked into the published snapshot")
	}
	if alice.Char.Pos.X != 1 {
		t.Fatal("reader mutation reached the world")
	}
}

// The cross-module golden vector: the exact JSON Nakama consumes
// (testdata/party_status_v1.json) — regenerate with -update-party-status.
func TestStatusGoldenVector(t *testing.T) {
	w := NewWorld(DefaultArena())
	a := NewAdapter(w, nil)
	alice := w.SpawnPlayer("alice", 1, Vec3{X: 1.5, Y: 10.2, Z: -3.25}, 0, 1)
	alice.CharRef = "cr_alice"
	alice.Health, alice.MaxHealth = 180, 255
	bob := w.SpawnPlayer("bob", 1, Vec3{X: -2}, 0, 2)
	bob.CharRef = "cr_bob"
	bob.Dead = true
	a.publishChatSnapshot(11)

	// the field names ARE the cross-module contract with nakama-server's
	// zoneStatusPayload (both sides pin the same golden)
	payload := struct {
		ZoneID  string         `json:"zone_id"`
		Gen     uint64         `json:"gen"`
		TS      int64          `json:"ts"`
		Samples []MemberSample `json:"samples"`
	}{ZoneID: "inst-golden", Gen: 1700000000123, TS: 1700000000,
		Samples: a.StatusSamples()}
	out, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	out = append(out, '\n')

	path := filepath.Join("..", "..", "..", "testdata", "party_status_v1.json")
	if *updateStatusVector {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, out, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s", path)
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("missing golden (run: go test -run TestStatusGoldenVector -update-party-status): %v", err)
	}
	if !bytes.Equal(bytes.TrimSpace(want), bytes.TrimSpace(out)) {
		t.Fatalf("golden drift\n--- got ---\n%s\n--- want ---\n%s", out, want)
	}
}
