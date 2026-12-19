package control

// M6-2B — cross-repo golden vectors: these HMAC values are pinned in
// nakama-server/chat_test.go (TestChatGoldenVectors) as well. Both
// sides MUST produce them byte-for-byte or a zone's rosters and peer
// queries are rejected by the other end. base64url (RawURLEncoding),
// same as the heartbeat Sign.

import "testing"

func TestPresenceGoldenVectors(t *testing.T) {
	key := []byte("golden-chat-key-0123456789")
	got := SignPresence("vado_gris", "127.0.0.1:24701",
		[]string{"cr_Bravo", "cr_Alpha"}, 1700000000, 1700000000000, 42, key)
	const wantPresence = "Uzi0mSItpsfg8FHwev3R0nKy9suw7-fMzSV0vVrIdh4"
	if got != wantPresence {
		t.Fatalf("presence sig = %q, want %q", got, wantPresence)
	}
	gotPeers := SignChatPeers("cr_Sender", 0, 1700000000, key)
	const wantPeers = "PE7rfiASxA8unU8oZmOJazwjilNzoJfH2IWzwcacIas"
	if gotPeers != wantPeers {
		t.Fatalf("chatpeers sig = %q, want %q", gotPeers, wantPeers)
	}
	// The verify path accepts what the sign path produces (±60 s).
	p := &Presence{ZoneID: "vado_gris", QueryAddr: "127.0.0.1:24701",
		CharRefs: []string{"cr_Alpha", "cr_Bravo"}, TS: 1700000000,
		Gen: 1700000000000, Seq: 42, Sig: wantPresence}
	if !VerifyPresence(p, key) {
		t.Fatal("VerifyPresence rejected the golden payload")
	}
}
