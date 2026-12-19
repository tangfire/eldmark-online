package game

// The shared golden vector of M6-2C.1c (testdata/kill_rewards_v1.json):
// THIS test constructs it from a real contribution computation plus the
// real identity mapping, and nakama-server/kill_vector_test.go consumes
// the very same file with the existing settlement and quest functions.
// Run with -update-kill-vector after an intentional contract change.

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/reward"
)

var updateKillVector = flag.Bool("update-kill-vector", false,
	"rewrite testdata/kill_rewards_v1.json from the current computation")

// goldenZoneKey signs the vector; the nakama-side consumer mirrors this
// literal in nakama-server/kill_vector_test.go (out-of-band test key —
// NOT a production secret; the vector is testdata).
const goldenZoneKey = "m6-2c1c-kill-vector-v1"

func TestGoldenKillRewardVector(t *testing.T) {
	// Fixed scenario: two players of one instance, a normal1000-HP
	// level-10 bandit killed at tick1430,40 XP /2 gold base (the
	// Hollow Guard row of reward.ForVictim), levels neutral.
	w := NewWorld(DefaultArena())
	w.InstanceID = "inst-golden"
	alice := w.SpawnPlayer("alice", 1, Vec3{X: 1}, 0, 1)
	alice.CharRef, alice.UserID, alice.CharacterID = "cr_alice", "u_gold_alice", "c_gold_alice"
	bob := w.SpawnPlayer("bob", 1, Vec3{X: 2}, 0, 1)
	bob.CharRef, bob.UserID, bob.CharacterID = "cr_bob", "u_gold_bob", "c_gold_bob"

	kill := KillFacts{
		Life:      NpcLifeID{Zone: "inst-golden", NetID: 3, Generation: 0},
		Pos:       Vec3{},
		NpcLevel:  10,
		Rank:      RankNormal,
		MaxHealth: 1000,
		Tick:      1430,
		BaseXP:    40, // reward.ForVictim("Hollow Guard") — pinned in the vector test below
		BaseGold:  2,
	}
	l := NewContributionLedger(kill.Life)
	l.RecordDamage(1430, "cr_alice", 400) // direct
	l.RecordDamage(1330, "cr_bob", 1)     // party partner: under threshold, action fresh

	res := l.Evaluate(kill, []ParticipantState{
		{CharRef: "cr_alice", Zone: "inst-golden", Alive: true, InWorld: true, Level: 10},
		{CharRef: "cr_bob", Zone: "inst-golden", Alive: true, InWorld: true, Level: 10},
	}, [][]string{{"cr_alice", "cr_bob"}})
	if len(res.Direct) != 1 || res.Direct[0] != "cr_alice" {
		t.Fatalf("direct = %v, want [cr_alice]", res.Direct)
	}
	mustEligible(t, res, "cr_alice", "cr_bob")

	members, err := w.KillMembers(res)
	if err != nil {
		t.Fatalf("KillMembers: %v", err)
	}
	set, err := reward.BuildKillIntents(kill.Life.String(), "Bandit Swordsman",
		kill.Tick, members, []byte(goldenZoneKey))
	if err != nil {
		t.Fatalf("BuildKillIntents: %v", err)
	}
	out, err := json.MarshalIndent(set, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	out = append(out, '\n')

	path := filepath.Join("..", "..", "..", "testdata", "kill_rewards_v1.json")
	if *updateKillVector {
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
		t.Fatalf("missing golden vector (run: go test -run TestGoldenKillRewardVector -update-kill-vector): %v", err)
	}
	if !bytes.Equal(bytes.TrimSpace(want), bytes.TrimSpace(out)) {
		t.Fatalf("golden vector drift — rerun with -update-kill-vector if intentional\n--- got ---\n%s\n--- want ---\n%s", out, want)
	}
}
