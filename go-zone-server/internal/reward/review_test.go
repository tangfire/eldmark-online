package reward

import "testing"

func TestReviewDistinctAccountsSameLegacyKey(t *testing.T) {
	members := []KillMember{
		{CharRef: "cr_A", UserID: "u1", CharacterID: "char-Twin", XP: 40},
		{CharRef: "cr_B", UserID: "u2", CharacterID: "char-Twin", XP: 40},
	}
	got, err := BuildKillIntents("zone#1#1", "Bandit Swordsman", 12, members, []byte("test"))
	if err != nil || len(got.Grants) != 2 {
		t.Fatalf("grants=%d err=%v", len(got.Grants), err)
	}
}
