package control

import (
	"testing"
	"time"
)

// The /party_status query signature: round-trip, wrong key, stale
// timestamp, and a distinct intent from the chat_peers query (a captured
// query cannot cross protocols).
func TestPartystatusQuerySignature(t *testing.T) {
	key := []byte("test-ticket-key-0123456789abcdef")
	ts := time.Now().Unix()

	sig := SignPartystatus(ts, key)
	if !VerifyPartystatus(ts, sig, key) {
		t.Fatal("valid signature rejected")
	}
	if VerifyPartystatus(ts, sig, []byte("other-key-0123456789abcdef000")) {
		t.Fatal("wrong key accepted")
	}
	if VerifyPartystatus(ts-120, sig, key) {
		t.Fatal("stale timestamp accepted (outside the ±60 s window)")
	}
	if PartystatusSigInput(ts) == ChatPeersSigInput("sender", 1, ts) {
		t.Fatal("the two query intents collide (cross-protocol replay)")
	}
}
