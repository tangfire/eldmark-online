package main

// M6-2C-03 §2.1: the SHARED prompt contract — one JSON consumed by
// both sides. The request cases are the exact bodies PartyLink's
// response_payload serializes (the Godot test proves that byte for
// structure); this test substitutes the run-specific identity/id fields
// (server-issued CharRefs and invite ids) and drives the REAL handler
// with those bytes: accept joins, decline does not, a duplicate click
// and a late reply are refused with59, and an explicit contradictory
// target_ref is refused (the server derives the inviter only when the
// field is absent). The wire cases are self-contained messages the
// client reducer consumes — here fed to the reference Receiver: the
// received invitation lands, the reconnect snapshot restores it, the
// revocation retires it.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partywire"
)

type promptContract struct {
	Version int          `json:"version"`
	Cases   []promptCase `json:"cases"`
}

type promptCase struct {
	Label      string   `json:"label"`
	Kind       string   `json:"kind"`
	RPC        string   `json:"rpc"`
	ExpectCode int      `json:"expect_code"`
	Substitute []string `json:"substitute"`
	Payload    string   `json:"payload"`
}

func loadPromptContract(t *testing.T) promptContract {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "testdata", "party_prompt_contract_v1.json"))
	if err != nil {
		t.Fatalf("shared prompt contract: %v", err)
	}
	var c promptContract
	if err := json.Unmarshal(raw, &c); err != nil || len(c.Cases) == 0 {
		t.Fatalf("prompt contract parse: %v (cases=%d)", err, len(c.Cases))
	}
	return c
}

func promptCaseBy(t *testing.T, c promptContract, label string) promptCase {
	t.Helper()
	for _, k := range c.Cases {
		if k.Label == label {
			return k
		}
	}
	t.Fatalf("contract case %q missing", label)
	return promptCase{}
}

// render substitutes the run-specific fields listed by the case and
// returns the exact request bytes for the handler.
func renderPrompt(t *testing.T, c promptCase, subs map[string]string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(c.Payload), &m); err != nil {
		t.Fatalf("%s: bad payload: %v", c.Label, err)
	}
	for _, k := range c.Substitute {
		v, ok := subs[k]
		if !ok {
			t.Fatalf("%s: missing substitution for %q", c.Label, k)
		}
		m[k] = v
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func inviteForPrompt(t *testing.T, f *partyRPCFixture) string {
	t.Helper()
	resp := mustRPC(t, f, rpcIDPartyInvite, "u-alice", "sock-alice",
		fmt.Sprintf(`{"actor_ref":%q,"target_ref":%q,"request_id":"contract-inv"}`,
			f.alice.CharRef, f.bob.CharRef))
	if resp.InviteID == "" {
		t.Fatal("no invite id")
	}
	return resp.InviteID
}

func TestPartyPromptContractJourneys(t *testing.T) {
	contract := loadPromptContract(t)

	t.Run("accept_then_duplicate_click", func(t *testing.T) {
		f := newPartyRPCFixture(t)
		inviteID := inviteForPrompt(t, f)
		subs := map[string]string{
			"actor_ref":  f.bob.CharRef,
			"target_ref": f.alice.CharRef,
			"invite_id":  inviteID,
		}
		req := renderPrompt(t, promptCaseBy(t, contract, "accept_request"), subs)
		_, code, msg := f.call(t, rpcIDPartyRespond, "u-bob", "sock-bob", req)
		if code != 0 {
			t.Fatalf("accept: code=%d msg=%s", code, msg)
		}
		snap := f.svc.Manager().Snapshot(party.CharRef(f.bob.CharRef))
		if !snap.InParty || len(snap.Invites) != 0 {
			t.Fatalf("after accept: inParty=%v invites=%d, want joined with the card retired",
				snap.InParty, len(snap.Invites))
		}

		// the second click (new request id, same consumed invite) is
		// refused and must not disturb the joined state
		dup := renderPrompt(t, promptCaseBy(t, contract, "duplicate_click_request"), subs)
		_, code, _ = f.call(t, rpcIDPartyRespond, "u-bob", "sock-bob", dup)
		if code != 59 {
			t.Fatalf("duplicate click: code=%d, want59", code)
		}
		snap = f.svc.Manager().Snapshot(party.CharRef(f.bob.CharRef))
		if !snap.InParty || len(snap.Party.Members) != 2 {
			t.Fatalf("duplicate click disturbed the party: %+v", snap.Party)
		}
	})

	t.Run("decline", func(t *testing.T) {
		f := newPartyRPCFixture(t)
		inviteID := inviteForPrompt(t, f)
		subs := map[string]string{
			"actor_ref":  f.bob.CharRef,
			"target_ref": f.alice.CharRef,
			"invite_id":  inviteID,
		}
		req := renderPrompt(t, promptCaseBy(t, contract, "decline_request"), subs)
		_, code, msg := f.call(t, rpcIDPartyRespond, "u-bob", "sock-bob", req)
		if code != 0 {
			t.Fatalf("decline: code=%d msg=%s", code, msg)
		}
		snap := f.svc.Manager().Snapshot(party.CharRef(f.bob.CharRef))
		if snap.InParty || len(snap.Invites) != 0 {
			t.Fatalf("after decline: inParty=%v invites=%d, want partyless with the card retired",
				snap.InParty, len(snap.Invites))
		}
	})

	t.Run("late_reply_after_expiry", func(t *testing.T) {
		f := newPartyRPCFixture(t)
		inviteID := inviteForPrompt(t, f)
		// the invitation expires and the sweep retires it server-side
		f.clk.Advance(party.InviteTTL + time.Second)
		f.svc.Sweep()
		subs := map[string]string{
			"actor_ref":  f.bob.CharRef,
			"target_ref": f.alice.CharRef,
			"invite_id":  inviteID,
		}
		req := renderPrompt(t, promptCaseBy(t, contract, "late_reply_request"), subs)
		_, code, _ := f.call(t, rpcIDPartyRespond, "u-bob", "sock-bob", req)
		if code != 59 {
			t.Fatalf("late reply: code=%d, want59", code)
		}
		if f.svc.Manager().Snapshot(party.CharRef(f.bob.CharRef)).InParty {
			t.Fatal("a late reply joined the party")
		}
	})

	t.Run("contradiction_target_ref", func(t *testing.T) {
		f := newPartyRPCFixture(t)
		inviteID := inviteForPrompt(t, f)
		// only actor_ref and the id are run-specific: the contract's
		// WRONG target_ref (cr_dave) must survive and be refused
		subs := map[string]string{
			"actor_ref": f.bob.CharRef,
			"invite_id": inviteID,
		}
		req := renderPrompt(t, promptCaseBy(t, contract, "contradiction_request"), subs)
		_, code, _ := f.call(t, rpcIDPartyRespond, "u-bob", "sock-bob", req)
		if code != 59 {
			t.Fatalf("contradictory target_ref: code=%d, want59", code)
		}
		if f.svc.Manager().Snapshot(party.CharRef(f.bob.CharRef)).InParty {
			t.Fatal("a contradictory answer joined the party")
		}
	})

	t.Run("wire_messages_drive_the_reducer", func(t *testing.T) {
		rcv := partywire.NewReceiver()
		apply := func(label string) partywire.Outcome {
			t.Helper()
			c := promptCaseBy(t, contract, label)
			out, _ := rcv.Apply([]byte(c.Payload))
			if out != partywire.Applied {
				t.Fatalf("%s: outcome=%v, want Applied", label, out)
			}
			return out
		}
		hasInvite := func(id string) bool {
			for _, inv := range rcv.Invites() {
				if inv.InviteID == id {
					return true
				}
			}
			return false
		}

		apply("received_invite")
		if !hasInvite("9") {
			t.Fatalf("received invitation not stored: %+v", rcv.Invites())
		}
		// a reconnect snapshot (partless) restores the pending card
		apply("snapshot_restore")
		if !hasInvite("9") {
			t.Fatalf("snapshot did not restore the invitation: %+v", rcv.Invites())
		}
		// the revocation retires it — exactly once, no ghost card
		apply("revoked_invite")
		if hasInvite("9") || len(rcv.Invites()) != 0 {
			t.Fatalf("revocation did not retire the card: %+v", rcv.Invites())
		}
	})
}
