package partyapp

import "testing"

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
