package main

// M6-2C-05 findings3-6 (business regressions; the fixed-string
// status-line diagnostic of the review was REPLACED by the real
// cross-language loop in review04_endpoint_test.go — wrong formats are
// now rejected by Go's own HTTP parser talking to the REAL endpoint):
//
//   - TestReview04Snapshot: the server keeps refusing a party_snapshot
//     without actor_ref (code13 — never weaken the server to make an
//     empty request succeed) while the well-formed body succeeds. The
//     probe's three empty-JSON calls are fixed client-side and asserted
//     by the journey tests.
//   - TestReview04ZoneReturn: presence is a FULL replace per zone — a
//     single-ref report for a zone legitimately drops everyone else
//     (this is why the client must always report the whole roster), and
//     a full-roster report keeps both characters.
//   - TestReview04GenerationGap: once the presence directory confirms a
//     NEW instance generation, late old-instance status can neither be
//     applied nor surfaced as fresh in a frame; the new generation's
//     sample recovers normally.
//   - TestReview04CacheBatch: one batch past the cap must evict down to
//     statusEntryCap exactly (the old loop bound shrank while deleting).

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-project-template/internal/party"
)

// The snapshot contract: {} is refused (the handler unmarshals a real
// body — code13), the body the PROPER client serialization produces
// succeeds. Driven from the fixture's real CharRef, not a fixed string.
func TestReview04Snapshot(t *testing.T) {
	f := newShareFixture(t)

	out, code, msg := f.call(t, rpcIDPartySnapshot, "u-bob", "sock-bob", "{}")
	if code == 0 {
		t.Fatalf("empty body accepted (out=%s msg=%s) — the server must refuse it", out, msg)
	}
	if code != 13 {
		t.Fatalf("empty body code=%d msg=%s, want13", code, msg)
	}

	body := fmt.Sprintf(`{"actor_ref":%q}`, f.bob.CharRef)
	out, code, msg = f.call(t, rpcIDPartySnapshot, "u-bob", "sock-bob", body)
	if code != 0 || !strings.Contains(out, "party_snapshot") {
		t.Fatalf("well-formed snapshot: code=%d msg=%s out=%s", code, msg, out)
	}
}

// Zone presence is a FULL replace per zone (chat.go upsert): a report
// listing only [B] for z1 legitimately drops A — which is exactly why
// the probe must always send the zone's whole roster (finding4). The
// control half: a full-roster report keeps both characters.
func TestReview04ZoneReturn(t *testing.T) {
	resetChatPresence(t)
	f := newShareFixture(t)
	a, b := f.alice.CharRef, f.bob.CharRef
	markChatCharAuth(b, "z2")
	if !upsertChatPresence("z2", "z2", []string{b}, time.Now().Unix(), 1, 1) {
		t.Fatal("initial transfer")
	}
	if !upsertChatPresence("z1", "z1", []string{a}, time.Now().Unix(), 1, 2) {
		t.Fatal("initial A")
	}
	markChatCharAuth(b, "z1")
	// B returns to z1 reporting ONLY itself: the full-replace removes A.
	// Documented server contract — the CLIENT must send [A, B].
	if !upsertChatPresence("z1", "z1", []string{b}, time.Now().Unix(), 1, 3) {
		t.Fatal("return")
	}
	if chatPresenceOf(a) != nil {
		t.Error("single-ref report for z1 must replace the roster (A removed)")
	}
	if chatPresenceOf(b) == nil {
		t.Error("B must be present after its own report")
	}
	// Control: the full roster brings everyone back.
	if !upsertChatPresence("z1", "z1", []string{a, b}, time.Now().Unix(), 1, 4) ||
		chatPresenceOf(a) == nil || chatPresenceOf(b) == nil {
		t.Fatal("control full roster failed")
	}
	t.Log("full roster: both present")
}

// Once the presence directory confirms a NEW instance generation, a
// late status report from the old instance must not be applied, and an
// entry that PREDATES the bump must not surface as fresh in a frame
// (finding5). The new generation's sample recovers normally.
func TestReview04GenerationGap(t *testing.T) {
	resetChatPresence(t)
	f := newShareFixture(t)
	a, b := f.alice.CharRef, f.bob.CharRef
	now := time.Now()
	tab := newZoneStatusTable()
	tab.Apply("z1", 1, now.Unix(), []StatusSample{{CharRef: b, HealthQ: 200, Seq: 1}}, now)
	if !upsertChatPresence("z1", "fresh", []string{a, b}, now.Unix(), 2, 1) {
		t.Fatal("new instance failed")
	}
	// the OLD instance's late report arrives after the takeover
	tab.Apply("z1", 1, now.Unix(), []StatusSample{{CharRef: b, HealthQ: 13, Seq: 2}}, now.Add(time.Millisecond))
	if s := tab.Stats(); s.DroppedOldGen == 0 {
		t.Fatalf("late old-instance report was not dropped: %+v", s)
	}
	pid := f.svc.Manager().Snapshot(party.CharRef(b)).Party.ID
	frame, _, _, _ := buildPartyStatus(f.svc, tab, pid, now.Add(2*time.Millisecond))
	for _, m := range frame.Members {
		if m.Ref == b && !m.Stale {
			t.Errorf("new presence gen=2, old status gen=1 surfaced as fresh hp=%d", m.HealthQ)
		}
	}
	// control: the new instance's sample flows normally
	tab.Apply("z1", 2, now.Unix(), []StatusSample{{CharRef: b, HealthQ: 202, Seq: 1}}, now.Add(3*time.Millisecond))
	frame, _, _, _ = buildPartyStatus(f.svc, tab, pid, now.Add(4*time.Millisecond))
	if len(frame.Members) != 1 || frame.Members[0].HealthQ != 202 {
		t.Fatalf("control: new sample missing, frame=%+v", frame.Members)
	}
	if frame.Members[0].Stale {
		t.Fatal("control: the fresh sample must not be stale")
	}
}

// One batch past the cap must evict down to statusEntryCap exactly
// (finding6: the old loop bound shrank while deleting —4106 written,
// 4101 left).
func TestReview04CacheBatch(t *testing.T) {
	resetChatPresence(t)
	refs := make([]string, statusEntryCap+10)
	samples := make([]StatusSample, len(refs))
	for i := range refs {
		refs[i] = fmt.Sprintf("cr_%04d", i)
		samples[i] = StatusSample{CharRef: refs[i], Seq: 1}
	}
	now := time.Now()
	upsertChatPresence("z1", "x", refs, now.Unix(), 1, 1)
	tab := newZoneStatusTable()
	tab.Apply("z1", 1, now.Unix(), samples, now)
	if n := len(tab.entries); n > statusEntryCap {
		t.Fatalf("after one batch: entries=%d cap=%d", n, statusEntryCap)
	}
	if n := len(tab.entries); n != statusEntryCap {
		t.Fatalf("after one batch: entries=%d, want exactly %d", n, statusEntryCap)
	}
}
