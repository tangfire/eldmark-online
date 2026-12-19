package partyapp

import (
	"testing"

	"github.com/heroiclabs/nakama-project-template/internal/party"
)

func TestReviewOldSessionAfterReconnect(t *testing.T) {
	svc, dir, push, _ := newSvc(t)
	a := Actor{User: "u_a", Ref: "cr_A", Gen: 1}
	b := Actor{User: "u_b", Ref: "cr_B", Gen: 1}
	inv := inviteOK(t, svc, a, b.Ref, "i")
	p := respondOK(t, svc, b, a.Ref, inv.InviteID, true, "r")
	dir.gen[a.Ref] = 2
	before := push.total()
	res, err := svc.Kick(a, b.Ref, p.PartyID, "old-click")
	if !svc.Manager().Snapshot(b.Ref).InParty {
		t.Fatalf("stale gen=1 current=2 kick=%v err=%v pushes=%d", res.Code, err, push.total()-before)
	}
}

func TestReviewPendingInvitationOnReconnect(t *testing.T) {
	svc, _, _, _ := newSvc(t)
	a := Actor{User: "u_a", Ref: "cr_A", Gen: 1}
	b := Actor{User: "u_b", Ref: "cr_B", Gen: 1}
	inviteOK(t, svc, a, b.Ref, "i")
	core, wire, err := svc.Snapshot(b)
	if err != nil || len(core.Invites) != 1 {
		t.Fatal("setup", err)
	}
	if len(wire.Invites) != 1 {
		t.Fatalf("core invites=%d wire invites=%d type=%q", len(core.Invites), len(wire.Invites), wire.Type)
	}
}

// Every GAMEPLAY command refuses a stale session generation with zero
// side effects: the old connection may not change party state or push
// anything (M6-2C-NIGHT-02 H1).
func TestReviewStaleGenerationEveryCommand(t *testing.T) {
	svc, dir, push, _ := newSvc(t)
	a := Actor{User: "u_a", Ref: "cr_A", Gen: 1}
	b := Actor{User: "u_b", Ref: "cr_B", Gen: 1}
	c := Actor{User: "u_c", Ref: "cr_C", Gen: 1}
	inv := inviteOK(t, svc, a, b.Ref, "i")
	respondOK(t, svc, b, a.Ref, inv.InviteID, true, "r") // party {A,B}
	late := inviteOK(t, svc, a, c.Ref, "i2")             // pending invite for C

	// both sessions get taken over: the directory now reports gen2
	dir.gen[a.Ref] = 2
	dir.gen[b.Ref] = 2
	dir.gen[c.Ref] = 2
	staleA := Actor{User: "u_a", Ref: "cr_A", Gen: 1}
	staleB := Actor{User: "u_b", Ref: "cr_B", Gen: 1}
	staleC := Actor{User: "u_c", Ref: "cr_C", Gen: 1}
	before := push.total()

	check := func(what string, _ party.Result, err error) {
		t.Helper()
		if err != ErrWrongSession {
			t.Fatalf("%s: err = %v, want ErrWrongSession", what, err)
		}
	}
	_, err := svc.Invite(staleA, "cr_D", "s1")
	if err != ErrWrongSession {
		t.Fatalf("invite: err = %v", err)
	}
	_, err = svc.Respond(staleC, a.Ref, late.InviteID, true, "s2")
	if err != ErrWrongSession {
		t.Fatalf("respond: err = %v", err)
	}
	res, err := svc.Leave(staleA, 0, "s3")
	check("leave", res, err)
	res, err = svc.Kick(staleA, b.Ref, 0, "s4")
	check("kick", res, err)
	res, err = svc.TransferLeader(staleA, b.Ref, 0, "s5")
	check("transfer", res, err)
	res, err = svc.ZoneSwitch(staleA)
	check("zone switch", res, err)
	if _, err := svc.PartyChatRecipients(staleB); err != ErrWrongSession {
		t.Fatalf("chat: err = %v", err)
	}
	if _, _, err := svc.Snapshot(staleA); err != ErrWrongSession {
		t.Fatalf("snapshot: err = %v", err)
	}

	if push.total() != before {
		t.Fatalf("stale commands pushed %d messages", push.total()-before)
	}
	snap := svc.Manager().Snapshot("cr_A")
	if !snap.InParty || len(snap.Party.Members) != 2 {
		t.Fatalf("stale commands changed the roster: %+v", snap)
	}
	if got := len(svc.Manager().Snapshot("cr_C").Invites); got != 1 {
		t.Fatalf("the pending invitation moved: %d", got)
	}
}

// A session switch that lands DURING the slow fact lookup invalidates
// the command before it reaches the Manager (recheck after the queries).
func TestReviewSlowLookupSessionSwitch(t *testing.T) {
	svc, dir, push, _ := newSvc(t)
	a := Actor{User: "u_a", Ref: "cr_A", Gen: 1}
	// the directory's second Realm read (the actor's own) is where the
	// takeover lands
	dir.bumpAtRealmCall = 2
	dir.bumpRef = "cr_A"

	if _, err := svc.Invite(a, "cr_B", "slow"); err != ErrWrongSession {
		t.Fatalf("slow lookup: err = %v, want ErrWrongSession", err)
	}
	if push.total() != 0 {
		t.Fatalf("the refused command pushed %d messages", push.total())
	}
	if got := len(svc.Manager().Snapshot("cr_B").Invites); got != 0 {
		t.Fatalf("the refused command created %d invitations", got)
	}
}

// J's failure contract at the adapter level: a FAILED world query is
// ErrDirectory with zero side effects — never a negative fact (a blocks
// failure must not deliver past a block, a presence failure must not read
// as "offline").
func TestReviewDirectoryFailureIsNotANegativeFact(t *testing.T) {
	svc, dir, push, _ := newSvc(t)
	a := Actor{User: "u_a", Ref: "cr_A", Gen: 1}

	// a failed blocks lookup must not proceed as "not blocked"
	dir.failBlocks = true
	if _, err := svc.Invite(a, "cr_B", "f1"); err != ErrDirectory {
		t.Fatalf("blocks failure: err = %v, want ErrDirectory", err)
	}
	if push.total() != 0 || len(svc.Manager().Snapshot("cr_B").Invites) != 0 {
		t.Fatalf("a failed query still acted: pushes=%d invites=%d",
			push.total(), len(svc.Manager().Snapshot("cr_B").Invites))
	}

	// a failed realm lookup: same refusal
	dir.failBlocks = false
	dir.failRealm = true
	if _, err := svc.Invite(a, "cr_B", "f2"); err != ErrDirectory {
		t.Fatalf("realm failure: err = %v, want ErrDirectory", err)
	}
	if len(svc.Manager().Snapshot("cr_B").Invites) != 0 {
		t.Fatal("a failed realm lookup still created an invitation")
	}

	// a failed presence lookup: the guard refuses before anything else
	dir.failRealm = false
	dir.failPresence = true
	if _, err := svc.Invite(a, "cr_B", "f3"); err != ErrDirectory {
		t.Fatalf("presence failure: err = %v, want ErrDirectory", err)
	}
	if _, err := svc.Leave(a, 0, "f4"); err != ErrDirectory {
		t.Fatalf("presence failure on leave: err = %v", err)
	}

	// positive control: the same commands succeed once the directory is
	// healthy again (a failure is retryable, not sticky)
	dir.failPresence = false
	inviteOK(t, svc, a, "cr_B", "f5")
	if len(svc.Manager().Snapshot("cr_B").Invites) != 1 {
		t.Fatal("the retry after a healthy directory did not create the invitation")
	}
}
