package game

import "testing"

// KillMembers is the CharRef → legacy identity boundary: every eligible
// character must resolve to THIS zone's entity with (UserID, CharacterID)
// from the join ticket, or the whole kill's settlement aborts explicitly.

func TestKillMembersResolvesIdentities(t *testing.T) {
	w := NewWorld(DefaultArena())
	w.InstanceID = "inst-m"
	a := w.SpawnPlayer("alice", 1, Vec3{}, 0, 1)
	a.CharRef, a.UserID, a.CharacterID = "cr_a", "u_a", "c_a"
	b := w.SpawnPlayer("bob", 1, Vec3{}, 0, 1)
	b.CharRef, b.UserID, b.CharacterID = "cr_b", "u_b", "c_b"

	res := CreditResult{
		Life:     NpcLifeID{Zone: "inst-m", NetID: 5},
		Eligible: []string{"cr_a", "cr_b"},
		XP:       map[string]int{"cr_a": 40, "cr_b": 0},
		Gold:     map[string]int{"cr_a": 2, "cr_b": 2},
		Gray:     []string{"cr_b"},
	}
	members, err := w.KillMembers(res)
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 2 {
		t.Fatalf("members = %d, want2", len(members))
	}
	if members[0].CharRef != "cr_a" || members[0].UserID != "u_a" ||
		members[0].XP != 40 || members[0].Gray {
		t.Fatalf("member0 = %+v", members[0])
	}
	if members[1].CharRef != "cr_b" || members[1].XP != 0 || !members[1].Gray {
		t.Fatalf("member1 = %+v", members[1])
	}
}

func TestKillMembersUnknownMappingIsAnError(t *testing.T) {
	w := NewWorld(DefaultArena())
	w.InstanceID = "inst-m"
	// an eligible character with no entity at all
	res := CreditResult{
		Life:     NpcLifeID{Zone: "inst-m", NetID: 5},
		Eligible: []string{"cr_ghost"},
		XP:       map[string]int{"cr_ghost": 40},
		Gold:     map[string]int{"cr_ghost": 2},
	}
	if _, err := w.KillMembers(res); err == nil {
		t.Fatal("a missing entity must be an explicit error, not a silent skip")
	}

	// an entity without the legacy storage keys (never joined properly)
	e := w.SpawnPlayer("broken", 1, Vec3{}, 0, 1)
	e.CharRef = "cr_broken"
	res.Eligible = []string{"cr_broken"}
	if _, err := w.KillMembers(res); err == nil {
		t.Fatal("an unknown legacy identity must be an explicit error")
	}
}
