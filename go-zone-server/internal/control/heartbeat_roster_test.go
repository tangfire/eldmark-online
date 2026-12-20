package control

import (
	"log/slog"
	"testing"
	"time"
)

// The heartbeat response's party roster sync: absorbed wholesale (one
// consistent version per beat), malformed/empty bodies never clear the
// previous snapshot, and the conversion into the kill path's party
// snapshots copies defensively.
func TestHeartbeatRosterAbsorption(t *testing.T) {
	r := &Reporter{}

	// nothing yet
	if got := r.Rosters(); got != nil {
		t.Fatalf("initial rosters = %v", got)
	}

	// a beat response with rosters
	r.absorbHeartbeatResponse([]byte(`{"ok":true,"party_rosters":[` +
		`{"party_id":"3","leader":"cr_a","members":["cr_a","cr_b"]}]}`))
	got := r.Rosters()
	if len(got) != 1 || got[0].PartyID != "3" || len(got[0].Members) != 2 {
		t.Fatalf("rosters = %+v", got)
	}

	// the conversion is a deep copy: mutating it cannot reach the snapshot
	parties := RosterParties(got)
	parties[0][0] = "HACK"
	if r.Rosters()[0].Members[0] != "cr_a" {
		t.Fatal("conversion aliased the snapshot")
	}

	// a malformed response keeps the previous snapshot (a failed beat
	// never clears the roster)
	r.absorbHeartbeatResponse([]byte(`{not json`))
	if len(r.Rosters()) != 1 {
		t.Fatal("a malformed response cleared the roster")
	}
	// a field-less response (older Nakama) changes nothing either — only
	// an EXPLICIT party_rosters (even []) replaces (M6-2C-04 D)
	r.absorbHeartbeatResponse([]byte(`{"ok":true}`))
	if len(r.Rosters()) != 1 {
		t.Fatal("an empty response cleared the roster")
	}
	// the next real beat replaces it wholesale
	r.absorbHeartbeatResponse([]byte(`{"ok":true,"party_rosters":[` +
		`{"party_id":"7","leader":"cr_x","members":["cr_x"]}]}`))
	got = r.Rosters()
	if len(got) != 1 || got[0].PartyID != "7" {
		t.Fatalf("replacement = %+v", got)
	}
	if RosterParties(nil) != nil {
		t.Fatal("nil conversion must stay nil")
	}
}

// M6-2C-04 D: an explicit empty list is an AUTHORITATIVE clear for
// THIS zone's snapshot. The old code kept the last non-empty roster on
// every empty/malformed beat, so a dissolved party stayed kill-eligible
// indefinitely. Field-absent responses (older Nakama) and malformed
// bodies still keep the snapshot, and another zone's reporter — a
// separate cache — is never touched.
func TestHeartbeatRosterAuthoritativeClear(t *testing.T) {
	a := &Reporter{}
	b := &Reporter{}

	// both zones have rosters
	a.absorbHeartbeatResponse([]byte(`{"ok":true,"party_rosters":[` +
		`{"party_id":"3","leader":"cr_a","members":["cr_a","cr_b"]}]}`))
	b.absorbHeartbeatResponse([]byte(`{"ok":true,"party_rosters":[` +
		`{"party_id":"9","leader":"cr_x","members":["cr_x"]}]}`))

	// zone A's parties all left/dissolved: the beat succeeds with an
	// EXPLICIT empty list → A clears…
	a.absorbHeartbeatResponse([]byte(`{"ok":true,"party_rosters":[]}`))
	if got := a.Rosters(); len(got) != 0 {
		t.Fatalf("A rosters = %+v, want the explicit [] to clear", got)
	}
	// …while zone B's cache survives untouched
	if got := b.Rosters(); len(got) != 1 || got[0].PartyID != "9" {
		t.Fatalf("B rosters = %+v — another zone's cache must survive", got)
	}
	// the kill path's input (main.go: RosterParties(reporter.Rosters()))
	// is empty too — no indefinitely stale party eligibility
	if parties := RosterParties(a.Rosters()); len(parties) != 0 {
		t.Fatalf("kill-path parties = %v, want none after the clear", parties)
	}

	// a re-formed party replaces wholesale
	a.absorbHeartbeatResponse([]byte(`{"ok":true,"party_rosters":[` +
		`{"party_id":"7","leader":"cr_c","members":["cr_c","cr_d"]}]}`))
	got := a.Rosters()
	if len(got) != 1 || got[0].PartyID != "7" || len(got[0].Members) != 2 {
		t.Fatalf("replacement = %+v", got)
	}

	// field ABSENT (older Nakama): keep — no information, no destruction
	a.absorbHeartbeatResponse([]byte(`{"ok":true}`))
	if len(a.Rosters()) != 1 {
		t.Fatal("a field-less response must keep the snapshot (old-RPC compat)")
	}
	// explicit null: treated as absent → keep
	a.absorbHeartbeatResponse([]byte(`{"ok":true,"party_rosters":null}`))
	if len(a.Rosters()) != 1 {
		t.Fatal("an explicit null must keep the snapshot")
	}
	// malformed body (a failed beat): keep
	a.absorbHeartbeatResponse([]byte(`{not json`))
	if len(a.Rosters()) != 1 {
		t.Fatal("a malformed response cleared the roster")
	}
}

// M6-2C-05 finding1 (long-outage policy): a roster cache whose last
// successful replace is older than rosterMaxAge degrades to empty —
// the kill path must not read membership from a cache that outlived
// its heartbeats. A fresh cache and a never-absorbed one are untouched.
func TestHeartbeatRosterExpiresOnOutage(t *testing.T) {
	r := New("localhost:1", "", []byte("fixture"), "z1", "localhost", 24700,
		1, 32, time.Second, nil, slog.Default())
	r.rosterMaxAge = 30 * time.Second
	r.rosters = []PartyRosterSync{{PartyID: "7", Leader: "a", Members: []string{"a", "b"}}}

	// stale: older than the max age → cleared
	r.lastAbsorb = time.Now().Add(-31 * time.Second)
	r.expireRosters(time.Now())
	if got := r.Rosters(); got != nil {
		t.Fatalf("stale cache = %+v, want cleared", got)
	}

	// fresh: within the max age → kept
	r2 := New("localhost:1", "", []byte("fixture"), "z1", "localhost", 24700,
		1, 32, time.Second, nil, slog.Default())
	r2.rosterMaxAge = 30 * time.Second
	r2.rosters = []PartyRosterSync{{PartyID: "7", Leader: "a", Members: []string{"a", "b"}}}
	r2.lastAbsorb = time.Now()
	r2.expireRosters(time.Now())
	if got := r2.Rosters(); len(got) != 1 {
		t.Fatalf("fresh cache = %+v, want kept", got)
	}

	// never absorbed (empty cache): no-op, no panic
	r3 := New("localhost:1", "", []byte("fixture"), "z1", "localhost", 24700,
		1, 32, time.Second, nil, slog.Default())
	r3.expireRosters(time.Now())
	if got := r3.Rosters(); got != nil {
		t.Fatalf("never-absorbed cache = %+v, want nil", got)
	}
}
