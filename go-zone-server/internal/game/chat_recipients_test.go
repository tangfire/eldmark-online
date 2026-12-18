package game

// M6-2B §3 — the say/zone routing boundary with FIXED coordinates:
// B at29.9 m and exactly30.0 m are delivered,30.1 m is not, a height
// difference counts in3D, the enemy is never delivered (the zone only
// ever returns same-realm candidates), and zone channel ignores distance.

import "testing"

func chatSnap(players ...ChatPlayer) *ChatSnapshot {
	return &ChatSnapshot{Tick: 7, Players: players}
}

func TestChatRecipientsDistanceBoundary(t *testing.T) {
	const refA, refB, refC = "cr_A", "cr_B", "cr_C"
	// B on a circle around A at the three distances (X axis) + a height
	// twin of the30 m case (Y axis, exactly30 m including the drop).
	snap := chatSnap(
		ChatPlayer{CharRef: refA, Side: 1, Pos: Vec3{X: 0, Y: 10, Z: 0}},
		ChatPlayer{CharRef: refB, Side: 1, Pos: Vec3{X: 29.9, Y: 10, Z: 0}},
		ChatPlayer{CharRef: refC, Side: 1, Pos: Vec3{X: 30.0, Y: 10, Z: 0}},
		ChatPlayer{CharRef: "cr_D", Side: 1, Pos: Vec3{X: 30.1, Y: 10, Z: 0}},
		ChatPlayer{CharRef: "cr_H", Side: 1, Pos: Vec3{X: 0, Y: 10 + 30.0, Z: 0}},
		ChatPlayer{CharRef: "cr_E", Side: 1, Pos: Vec3{X: 0, Y: 10 + 30.1, Z: 0}},
	)
	got := ChatRecipients(snap, refA, 0, 30.0)
	want := map[string]bool{"cr_B": true, "cr_C": true, "cr_H": true}
	if len(got) != len(want) {
		t.Fatalf("say recipients = %v, want the29.9/30.0/height-30.0 set", got)
	}
	for _, r := range got {
		if !want[r] {
			t.Fatalf("unexpected recipient %s in %v", r, got)
		}
	}
	// The zone channel ignores distance (same realm, whole instance).
	gotZone := ChatRecipients(snap, refA, 1, 30.0)
	if len(gotZone) != 5 {
		t.Fatalf("zone recipients = %v, want all5 others", gotZone)
	}
	// An enemy next to the sender is never returned (the realm filter is
	// structural: Side differs).
	enemy := chatSnap(
		ChatPlayer{CharRef: refA, Side: 1, Pos: Vec3{X: 0, Y: 10, Z: 0}},
		ChatPlayer{CharRef: "cr_Foe", Side: 2, Pos: Vec3{X: 1, Y: 10, Z: 0}},
	)
	if got := ChatRecipients(enemy, refA, 1, 30.0); len(got) != 0 {
		t.Fatalf("enemy delivered: %v", got)
	}
	// The sender is excluded (echo is chat_send's job): six players
	// minus the sender = five.
	if got := ChatRecipients(snap, refB, 1, 30.0); len(got) != 5 {
		t.Fatalf("sender not excluded: %v", got)
	}
	// No sender in the snapshot → no list (retryable upstream, never a
	// stale expansion).
	if got := ChatRecipients(snap, "cr_Nobody", 0, 30.0); got != nil {
		t.Fatalf("unknown sender: %v", got)
	}
}
