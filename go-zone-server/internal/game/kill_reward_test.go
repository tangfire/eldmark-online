package game

import "testing"

// The full kill chain behind -party-rewards: real damage → frozen
// eligibility → explicit identity mapping → signed intents with the
// event:charRef keys, one event carrying every participant. Failure is
// total (unknown identity), never partial.
func TestKillRewardIntentsChain(t *testing.T) {
	w := NewWorld(DefaultArena())
	w.InstanceID = "inst-n#1700000000000" // boot-unique (N)
	alice := w.SpawnPlayer("alice", 1, Vec3{X: 1}, 0, 1)
	alice.CharRef, alice.UserID, alice.CharacterID = "cr_alice", "u_a", "c_a"
	bob := w.SpawnPlayer("bob", 1, Vec3{X: 2}, 0, 2)
	bob.CharRef, bob.UserID, bob.CharacterID = "cr_bob", "u_b", "c_b"
	npc := w.SpawnNpc("Bandit Swordsman", BanditSwordsman(), Vec3{X: 5}, 0, 3)

	// real damage chain: both hit, alice lands the killing blow
	atk := &AttackDef{Name: "light", BaseDamage: 90}
	w.applyHit(bob, npc, atk, 100)
	w.applyHit(alice, npc, atk, 110)
	for !npc.Dead {
		w.applyHit(alice, npc, atk, 111)
	}
	killTick := uint32(111)

	// the heartbeat-synced rosters (full membership, cross-zone included)
	rosters := [][]string{{"cr_alice", "cr_bob", "cr_carol"}}

	set, err := w.KillRewardIntents(npc, killTick, rosters, 40, 2, []byte("key"))
	if err != nil {
		t.Fatalf("intents: %v", err)
	}
	if len(set.Grants) != 2 {
		t.Fatalf("grants = %d, want2 (both contributors)", len(set.Grants))
	}
	if set.Grants[0].GrantID == set.Grants[1].GrantID {
		t.Fatal("recipient keys collide")
	}
	if want := "kill:inst-n#1700000000000#3#0:" + "111"; set.EventID != want {
		t.Fatalf("event id = %q, want %q (boot-unique instance embedded)", set.EventID, want)
	}
	if set.Event.Type != "kill_npc" || len(set.Event.Participants) != 2 {
		t.Fatalf("event = %+v", set.Event)
	}
	// deterministic: the same kill evaluated again yields the same keys
	set2, err := w.KillRewardIntents(npc, killTick, rosters, 40, 2, []byte("key"))
	if err != nil || set2.EventID != set.EventID || set2.Grants[0].GrantID != set.Grants[0].GrantID {
		t.Fatalf("re-evaluation diverged: %v %+v", err, set2.Grants)
	}

	// NO rosters → the solo killer only (the party extension needs the
	// authoritative snapshot; without it nothing is invented)
	solo, err := w.KillRewardIntents(npc, killTick, nil, 40, 2, []byte("key"))
	if err != nil {
		t.Fatal(err)
	}
	if len(solo.Grants) != 1 || solo.Grants[0].CharacterID != "c_a" {
		t.Fatalf("solo grants = %+v", solo.Grants)
	}
}

// An eligible character without a legacy identity aborts the WHOLE
// settlement explicitly — no partial payment, no fabricated mapping.
func TestKillRewardIntentsUnknownIdentityAborts(t *testing.T) {
	w := NewWorld(DefaultArena())
	w.InstanceID = "inst-n#1"
	ghost := w.SpawnPlayer("ghost", 1, Vec3{}, 0, 1)
	ghost.CharRef = "cr_ghost" // CharRef but NO UserID/CharacterID
	npc := w.SpawnNpc("Bandit Swordsman", BanditSwordsman(), Vec3{}, 0, 2)
	atk := &AttackDef{Name: "light", BaseDamage: 90}
	w.applyHit(ghost, npc, atk, 1)
	for !npc.Dead {
		w.applyHit(ghost, npc, atk, 2)
	}
	if _, err := w.KillRewardIntents(npc, 2, [][]string{{"cr_ghost"}},
		40, 2, []byte("key")); err == nil {
		t.Fatal("an unknown identity must be an explicit error")
	}
}

// M6-2C-03 §4.1: the Levels trace. KillRewardIntents constructs its
// CreditRequest WITHOUT Levels — traced to its only source: the zone
// never receives a player level (no join/auth field, no entity field),
// and fabricating one is forbidden (PARTY_MIGRATION §9.2). The neutral
// contract is pinned here at the CHAIN level: an unknown level
// neutralises the modifier and the grey rule (full base XP, nobody
// grey) while eligibility and the party extension still apply — and
// the SAME kill with a KNOWN out-of-level-range player IS grey, which
// proves the neutral result comes from the missing level rather than
// from a broken rule.
func TestKillRewardLevelsAbsentIsNeutral(t *testing.T) {
	w := NewWorld(DefaultArena())
	w.InstanceID = "inst-n#1700000000001"
	alice := w.SpawnPlayer("alice", 1, Vec3{X: 1}, 0, 1)
	alice.CharRef, alice.UserID, alice.CharacterID = "cr_alice", "u_a", "c_a"
	bob := w.SpawnPlayer("bob", 1, Vec3{X: 2}, 0, 2)
	bob.CharRef, bob.UserID, bob.CharacterID = "cr_bob", "u_b", "c_b"
	npc := w.SpawnNpc("Bandit Swordsman", BanditSwordsman(), Vec3{X: 5}, 0, 3)

	atk := &AttackDef{Name: "light", BaseDamage: 90}
	w.applyHit(bob, npc, atk, 100)
	w.applyHit(alice, npc, atk, 110)
	for !npc.Dead {
		w.applyHit(alice, npc, atk, 111)
	}
	killTick := uint32(111)
	parties := [][]string{{"cr_alice", "cr_bob"}}

	//1. the production call: NO Levels → unknown = neutral
	res, ok := w.NPCKillCredit(npc, killTick, CreditRequest{
		BaseXP: 40, BaseGold: 2, Parties: parties,
	})
	if !ok {
		t.Fatal("kill not evaluable")
	}
	if len(res.Gray) != 0 {
		t.Fatalf("gray = %v, want none (an unknown level is neutral)", res.Gray)
	}
	for _, ref := range res.Eligible {
		if res.XP[ref] != 40 {
			t.Fatalf("XP[%s] = %d, want the full base40 (no level modifier)", ref, res.XP[ref])
		}
	}
	eligible := map[string]bool{}
	for _, ref := range res.Eligible {
		eligible[ref] = true
	}
	if !eligible["cr_alice"] || !eligible["cr_bob"] {
		t.Fatalf("eligible = %v, want both contributors (extension unaffected)", res.Eligible)
	}

	//2. contrast: the SAME kill with a known player eight levels above
	// the NPC IS grey (npc-player <= -8) — proving the neutral result
	// above came from the MISSING level, not from a broken rule
	hi := npc.Npc.Def.Level + 8
	res2, ok := w.NPCKillCredit(npc, killTick, CreditRequest{
		BaseXP: 40, BaseGold: 2, Parties: parties,
		Levels: map[string]int{"cr_alice": hi},
	})
	if !ok {
		t.Fatal("kill not evaluable with levels")
	}
	if res2.XP["cr_alice"] != 0 {
		t.Fatalf("grey XP[alice] = %d, want0 (player level %d vs npc %d)",
			res2.XP["cr_alice"], hi, npc.Npc.Def.Level)
	}
	if len(res2.Gray) != 1 || res2.Gray[0] != "cr_alice" {
		t.Fatalf("gray = %v, want [cr_alice]", res2.Gray)
	}
	if res2.XP["cr_bob"] != 40 {
		t.Fatalf("XP[bob] = %d, want40 (his level stays unknown/neutral)", res2.XP["cr_bob"])
	}

	//3. the intents chain consumes the neutral result without inventing
	// levels either: both contributors are still paid
	set, err := w.KillRewardIntents(npc, killTick, parties, 40, 2, []byte("key"))
	if err != nil {
		t.Fatalf("intents: %v", err)
	}
	if len(set.Grants) != 2 {
		t.Fatalf("grants = %d, want2", len(set.Grants))
	}
}
