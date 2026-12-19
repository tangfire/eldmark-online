package control

import "testing"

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
	// an empty response changes nothing either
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
