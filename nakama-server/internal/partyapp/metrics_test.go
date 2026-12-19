package partyapp

// M6-2C-NIGHT-02 S: refusal counters under fault injection. Every
// refusal reason is a FIXED label (no player ids, no payloads): the
// test scripts each failure and asserts the matching counter moved —
// the observability that lets a real incident be reproduced from
// numbers alone.

import (
	"strings"
	"testing"

	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partywire"
)

func TestStatsCountRefusalsByFixedReason(t *testing.T) {
	svc, dir, _, _ := newSvc(t)
	a := Actor{User: "u_a", Ref: "cr_A", Gen: 1}
	b := Actor{User: "u_b", Ref: "cr_B", Gen: 1}
	if got := svc.Stats(); got != (Stats{}) {
		t.Fatalf("fresh service already counts: %+v", got)
	}

	// WrongSession: every gameplay command after a takeover (H1)
	inv := inviteOK(t, svc, a, b.Ref, "i")
	respondOK(t, svc, b, a.Ref, inv.InviteID, true, "r")
	dir.gen[a.Ref] = 2
	if _, err := svc.Leave(Actor{User: "u_a", Ref: "cr_A", Gen: 1}, 0, "s1"); err != ErrWrongSession {
		t.Fatalf("stale leave: %v", err)
	}
	if got := svc.Stats().WrongSession; got != 1 {
		t.Fatalf("WrongSession = %d, want1", got)
	}

	// Directory: a FAILED lookup refuses and counts (J: fail closed)
	dir.gen[a.Ref] = 1
	dir.failPresence = true
	if _, err := svc.PartyChatRecipients(a); err != ErrDirectory {
		t.Fatalf("failed lookup: %v", err)
	}
	dir.failPresence = false
	if got := svc.Stats().Directory; got != 1 {
		t.Fatalf("Directory = %d, want1", got)
	}

	// NotInWorld: presence says absent — refused, counted, no push
	dir.inWorld[a.Ref] = false
	if _, err := svc.Leave(a, 0, "s2"); err != ErrNotInWorld {
		t.Fatalf("absent leave: %v", err)
	}
	dir.inWorld[a.Ref] = true
	if got := svc.Stats().NotInWorld; got != 1 {
		t.Fatalf("NotInWorld = %d, want1", got)
	}

	// NotOwned: another account's session may not command the character
	if _, err := svc.Leave(Actor{User: "u_z", Ref: "cr_A", Gen: 1}, 0, "s3"); err != ErrNotOwned {
		t.Fatalf("foreign leave: %v", err)
	}
	if got := svc.Stats().NotOwned; got != 1 {
		t.Fatalf("NotOwned = %d, want1", got)
	}

	// NotInParty: a party-only command from a partyless actor
	alone := Actor{User: "u_c", Ref: "cr_C", Gen: 1}
	if _, err := svc.PartyChatRecipients(alone); err != ErrNotInParty {
		t.Fatalf("partyless chat: %v", err)
	}
	if got := svc.Stats().NotInParty; got != 1 {
		t.Fatalf("NotInParty = %d, want1", got)
	}

	// refusals never touched party state or pushed anything
	if s := svc.Manager().Stats(); s.PartiesCreated != 1 || s.Kicks != 0 {
		t.Fatalf("refusals mutated the core: %+v", s)
	}
}

// The leaver's terminal clear must serialize as "members":[] — a nil
// slice would emit "members":null and break the client's JSON reducer
// (M6-2C-NIGHT-02 T). Partyless recipients only: a live roster always
// carries its members.
func TestPartlessRosterEncodesEmptyArray(t *testing.T) {
	svc, _, _, _ := newSvc(t)
	wire, err := partywire.Marshal(svc.rosterMessage("cr_A", party.PartyID(7)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wire), `"members":[]`) {
		t.Fatalf("partless roster = %s, want an explicit empty members array", wire)
	}
	if strings.Contains(string(wire), "null") {
		t.Fatalf("partless roster carries a null: %s", wire)
	}
}
