package reward

import "testing"

// The kill identity must separate respawns (generation), zone instances
// and — with a boot-unique instance id — process restarts; the grant key
// is per recipient per kill. See kill_intents.go for the contract.

func TestKillEventIDSeparatesLives(t *testing.T) {
	base := KillEventID("z#3#0", 1430)
	if base != "kill:z#3#0:1430" {
		t.Fatalf("event id = %q", base)
	}
	if KillEventID("z#3#1", 1430) == base {
		t.Fatal("a respawn (generation bump) reused the kill id")
	}
	if KillEventID("z2#3#0", 1430) == base {
		t.Fatal("another zone instance reused the kill id")
	}
	if KillEventID("z#3#0", 1431) == base {
		t.Fatal("another tick reused the kill id")
	}
	if GrantIDFor(base, "c1") == GrantIDFor(base, "c2") {
		t.Fatal("grant ids must differ per recipient")
	}
}

func TestBuildKillIntentsErrors(t *testing.T) {
	key := []byte("k")
	if _, err := BuildKillIntents("z#1#0", "Bandit", 10, nil, key); err != ErrNoRecipients {
		t.Fatalf("empty list: err = %v, want ErrNoRecipients", err)
	}
	noUser := []KillMember{{CharRef: "cr_a", UserID: "", CharacterID: "c1", XP: 40}}
	if _, err := BuildKillIntents("z#1#0", "Bandit", 10, noUser, key); err == nil {
		t.Fatal("a missing legacy identity must be an explicit error")
	}
	noRef := []KillMember{{CharRef: "", UserID: "u1", CharacterID: "c1", XP: 40}}
	if _, err := BuildKillIntents("z#1#0", "Bandit", 10, noRef, key); err == nil {
		t.Fatal("a missing char ref must be an explicit error")
	}
	// the SAME ref twice is a duplicate recipient
	sameRef := []KillMember{
		{CharRef: "cr_a", UserID: "u1", CharacterID: "c1", XP: 40},
		{CharRef: "cr_a", UserID: "u1", CharacterID: "c1", XP: 40},
	}
	if _, err := BuildKillIntents("z#1#0", "Bandit", 10, sameRef, key); err == nil {
		t.Fatal("a duplicated char ref must be rejected")
	}
	// two DIFFERENT refs pointing at ONE storage record would pay it twice
	sameRecord := []KillMember{
		{CharRef: "cr_a", UserID: "u1", CharacterID: "c1", XP: 40},
		{CharRef: "cr_b", UserID: "u1", CharacterID: "c1", XP: 40},
	}
	if _, err := BuildKillIntents("z#1#0", "Bandit", 10, sameRecord, key); err == nil {
		t.Fatal("two refs sharing one storage record must be rejected")
	}
	// two accounts sharing one legacy CharacterID are DISTINCT payees
	// (H6 — see TestReviewDistinctAccountsSameLegacyKey)
}

func TestBuildKillIntentsSignsAndOrders(t *testing.T) {
	key := []byte("shared-zone-key-0123456789abcdef")
	members := []KillMember{
		{CharRef: "cr_a", UserID: "u1", CharacterID: "c1", XP: 40, Gold: 2},
		{CharRef: "cr_b", UserID: "u2", CharacterID: "c2", XP: 16, Gold: 2, Gray: true},
	}
	set, err := BuildKillIntents("z#9#2", "Bandit Swordsman", 77, members, key)
	if err != nil {
		t.Fatal(err)
	}
	if set.EventID != "kill:z#9#2:77" {
		t.Fatalf("event id = %q", set.EventID)
	}
	if len(set.Grants) != 2 || set.Grants[0].XP != 40 || set.Grants[1].XP != 16 {
		t.Fatalf("grants = %+v", set.Grants)
	}
	// order mirrors the frozen member list
	if set.Grants[0].CharacterID != "c1" || set.Grants[1].CharacterID != "c2" {
		t.Fatalf("grant order drifted: %+v", set.Grants)
	}
	// the per-recipient idempotency key is the GLOBAL CharRef: two
	// accounts with one legacy CharacterID must never collide on it
	if set.Grants[0].GrantID != set.EventID+":cr_a" {
		t.Fatalf("grant id = %q", set.Grants[0].GrantID)
	}
	if set.Grants[1].GrantID != set.EventID+":cr_b" {
		t.Fatalf("grant id = %q", set.Grants[1].GrantID)
	}
	for _, g := range set.Grants {
		want := Sign(Grant{
			GrantID: g.GrantID, CharacterID: g.CharacterID, UserID: g.UserID,
			XP: g.XP, Gold: g.Gold,
		}, key)
		if want != g.Sig {
			t.Fatalf("grant signature mismatch: got %q want %q (%+v)", g.Sig, want, g)
		}
	}
	if set.Event.Type != "kill_npc" || set.Event.Target != "Bandit Swordsman" {
		t.Fatalf("quest event = %+v", set.Event)
	}
	if len(set.Event.Participants) != 2 || set.Event.Participants[1].CharacterID != "c2" {
		t.Fatalf("participants = %+v", set.Event.Participants)
	}
}
