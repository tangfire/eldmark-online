package main

// The stable rate-limit acceptance for chat attempt10 (M6-2C-NIGHT-02
// Q): the server rule measured with an INJECTED clock, independent of
// any client frame rate — the property the old e2e could not pin,
// because typing speed varies with rendering. The rule itself is
// unchanged: talk bucket =1 token/s, burst5 — a rapid burst spanning
// more than three seconds legitimately refills and is NOT a stable
// counter-example; what must hold is the bucket math, the refusal code
// and the recovery.

import (
	"testing"
	"time"
)

func TestChatTalkBucketWithInjectedClock(t *testing.T) {
	f := newChatSendFixture(t, func(sender string, channel int) (bool, []string) {
		return true, []string{sender} // the zone query answers; routing is not this test
	})

	// the injected clock: the ONLY time source the bucket sees
	base := time.Unix(1700000000, 0)
	prevNow := chatRates.now
	now := base
	chatRates.now = func() time.Time { return now }
	defer func() { chatRates.now = prevNow }()
	resetChatRates()

	ana := f.ana.CharRef
	send := func(i int) (int, string) {
		_, code, msg := f.send(t, map[string]any{
			"actor_ref": ana, "channel": 1,
			"text":       "line " + string(rune('a'+i)), // unique: no repetition filter
			"request_id": "burst-" + string(rune('A'+i)),
		})
		return code, msg
	}

	// burst5 at t0: the first five pass, the sixth is refused (code8)
	for i := 0; i < 5; i++ {
		if code, msg := send(i); code != 0 {
			t.Fatalf("message %d at t0: %d %s (burst must admit5)", i, code, msg)
		}
	}
	if code, msg := send(5); code != 8 {
		t.Fatalf("message6: code=%d msg=%q, want8 (rate)", code, msg)
	}

	// +1s: exactly one token refills → the7th passes, the8th refuses
	now = base.Add(time.Second)
	if code, msg := send(6); code != 0 {
		t.Fatalf("message7 after1s: %d %s (one token refilled)", code, msg)
	}
	if code, _ := send(7); code != 8 {
		t.Fatalf("message8: code=%d, want8", code)
	}

	// +4s more: four tokens refill (capped at the burst of5) — the next
	// four pass and the thirteenth refuses again: THE RULE
	now = base.Add(5 * time.Second)
	for i := 8; i < 12; i++ {
		if code, msg := send(i); code != 0 {
			t.Fatalf("message %d after refill: %d %s", i, code, msg)
		}
	}
	if code, _ := send(12); code != 8 {
		t.Fatalf("message13: code=%d, want8", code)
	}

	// after a long idle the bucket is FULL again: an8-message rapid burst
	// is admitted up to the burst — i.e. "8 messages over >3 s" can never
	// be a stable counter-example (documented in the acceptance doc)
	now = base.Add(10 * time.Second)
	admitted := 0
	for i := 0; i < 8; i++ {
		if code, _ := send(20 + i); code == 0 {
			admitted++
		}
	}
	if admitted != 5 {
		t.Fatalf("after idle: %d of8 admitted, want the full burst5", admitted)
	}
}
