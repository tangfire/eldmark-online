package partywire

// Golden wire vectors (M6-2C.1d): the exact compact JSON bytes for the
// messages of a2-member and a5-member party, committed under testdata/.
// Any field rename, reorder or type change breaks the golden; the size
// and bandwidth tests derive from the same pinned content.

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-project-template/internal/party"
)

var updateWireVector = flag.Bool("update-party-wire", false,
	"rewrite testdata/party_wire_v1.json from the current message structs")

var wireNow = time.Unix(1700000000, 0)

func ptrInt(v int) *int { return &v }

// goldenCase is one committed message.
type goldenCase struct {
	Label string `json:"label"`
	Wire  string `json:"wire"` // the exact compact payload
}

// goldenMessages builds the full message set from fixed fixtures.
func goldenMessages() []struct {
	Label string
	Msg   any
} {
	names := map[party.CharRef]string{
		"cr_alice": "Alice", "cr_bob": "Bob", "cr_carol": "Carol",
		"cr_dan": "Dan", "cr_eve": "Eve",
	}
	two := []party.MemberSnapshot{
		{CharRef: "cr_alice", Online: true},
		{CharRef: "cr_bob", Online: false},
	}
	five := []party.MemberSnapshot{
		{CharRef: "cr_alice", Online: true},
		{CharRef: "cr_bob", Online: true},
		{CharRef: "cr_carol", Online: true},
		{CharRef: "cr_dan", Online: false},
		{CharRef: "cr_eve", Online: true},
	}
	statusTwo := []StatusMember{
		{Ref: "cr_alice", HealthQ: 255, Stamina: ptrInt(128), Status: StatusInCombat,
			X: 1.5, Y: 10.2, Z: -3.25, Zone: "inst-1", Online: true},
		{Ref: "cr_bob", HealthQ: 0, Stamina: nil, Status: StatusDead,
			X: 2, Y: 10.2, Z: -4, Zone: "inst-1", Online: false, Stale: true},
	}
	statusFive := []StatusMember{
		{Ref: "cr_alice", HealthQ: 255, Stamina: ptrInt(200), Status: StatusInCombat | StatusProtected,
			X: 1.5, Y: 10.2, Z: -3.25, Zone: "inst-1", Online: true},
		{Ref: "cr_bob", HealthQ: 180, Stamina: nil, Status: 0,
			X: 4, Y: 10.2, Z: -2, Zone: "inst-2", Online: true},
		{Ref: "cr_carol", HealthQ: 90, Stamina: ptrInt(64), Status: StatusDowned,
			X: -2.75, Y: 12, Z: 8.5, Zone: "inst-1", Online: true},
		{Ref: "cr_dan", HealthQ: 0, Stamina: nil, Status: StatusDead,
			X: 0, Y: 0, Z: 0, Zone: "inst-1", Online: false, Stale: true},
		{Ref: "cr_eve", HealthQ: 210, Stamina: ptrInt(33), Status: StatusInCombat,
			X: 9.125, Y: 10.2, Z: 1.75, Zone: "inst-1", Online: true},
	}

	invite := Invitation(party.InviteSnapshot{
		ID: 9, Inviter: "cr_carol", ExpiresAt: wireNow.Add(41 * time.Second),
	}, "Carol", wireNow)

	event := func(ev party.Event) any {
		msg, ok := Event(ev, names, party.InviteTTL, wireNow)
		if !ok {
			panic("event fixture")
		}
		return msg
	}

	return []struct {
		Label string
		Msg   any
	}{
		{"invitation", invite},
		{"invitation_cancelled", InvitationCancelled(9, party.ReasonExpired)},
		{"roster_2", Roster(3, 12, "cr_alice", two, names)},
		{"roster_5", Roster(7, 42, "cr_carol", five, names)},
		{"member_joined", event(party.Event{
			Kind: party.EventMemberJoined, PartyID: 7, Revision: 43,
			Subject: "cr_eve", Recipients: []party.CharRef{"cr_alice"},
		})},
		{"member_left", event(party.Event{
			Kind: party.EventMemberLeft, PartyID: 7, Revision: 44,
			Subject: "cr_dan", Reason: party.ReasonOfflineExpired,
		})},
		{"leader_changed", event(party.Event{
			Kind: party.EventLeaderChanged, PartyID: 7, Revision: 45,
			NewLeader: "cr_eve",
		})},
		{"disbanded", event(party.Event{
			Kind: party.EventPartyDisbanded, PartyID: 7, Revision: 46,
		})},
		{"status_2", PartyStatus{Type: TypeStatus, PartyID: "3", Seq: "41", Members: statusTwo}},
		{"status_5", PartyStatus{Type: TypeStatus, PartyID: "7", Seq: "97", Members: statusFive}},
		{"snapshot_2", func() any {
			snap, ok := Snapshot(party.Snapshot{
				InParty: true,
				Party: &party.PartySnapshot{
					ID: 3, Revision: 12, Leader: "cr_alice", Members: two,
				},
				Invites: []party.InviteSnapshot{{
					ID: 11, Inviter: "cr_carol", ExpiresAt: wireNow.Add(55 * time.Second),
				}},
			}, names, statusTwo, 41, wireNow)
			if !ok {
				panic("snapshot fixture")
			}
			return snap
		}()},
	}
}

func TestGoldenPartyWire(t *testing.T) {
	path := filepath.Join("testdata", "party_wire_v1.json")
	var committed []goldenCase

	if *updateWireVector {
		out := make([]goldenCase, 0)
		for _, c := range goldenMessages() {
			wire, err := Marshal(c.Msg)
			if err != nil {
				t.Fatalf("%s: %v", c.Label, err)
			}
			out = append(out, goldenCase{Label: c.Label, Wire: string(wire)})
		}
		buf, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(buf, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s", path)
		return
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("missing golden (run: go test -run TestGoldenPartyWire -update-party-wire): %v", err)
	}
	if err := json.Unmarshal(raw, &committed); err != nil {
		t.Fatalf("parse golden: %v", err)
	}
	built := goldenMessages()
	if len(committed) != len(built) {
		t.Fatalf("golden has %d cases, built %d", len(committed), len(built))
	}
	for i, c := range built {
		if committed[i].Label != c.Label {
			t.Fatalf("case %d label = %q, want %q", i, committed[i].Label, c.Label)
		}
		wire, err := Marshal(c.Msg)
		if err != nil {
			t.Fatalf("%s: %v", c.Label, err)
		}
		if string(wire) != committed[i].Wire {
			t.Fatalf("%s drifted\n got: %s\nwant: %s\n(rerun with -update-party-wire if intentional)",
				c.Label, wire, committed[i].Wire)
		}
	}
}

// The wire carries no net id anywhere — CharRef is the only member key,
// so "the same net id in another zone" cannot misattribute a member.
func TestWireHasNoNetIDs(t *testing.T) {
	for _, c := range goldenMessages() {
		wire, err := Marshal(c.Msg)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(wire, []byte("net_id")) || bytes.Contains(wire, []byte("netid")) {
			t.Fatalf("%s carries a net id: %s", c.Label, wire)
		}
	}
}

// The status frame is linear in the member count: identical members add
// an identical number of bytes, which is the basis of the bandwidth
// formula in PARTY_MIGRATION §11.
func TestStatusSizeLinearity(t *testing.T) {
	member := StatusMember{
		Ref: "cr_a", HealthQ: 200, Stamina: nil, Status: 0,
		X: 0, Y: 0, Z: 0, Zone: "z1", Online: true, Stale: false,
	}
	size := func(n int) int {
		members := make([]StatusMember, n)
		for i := range members {
			members[i] = member
		}
		wire, err := Marshal(PartyStatus{Type: TypeStatus, PartyID: "3", Seq: "41", Members: members})
		if err != nil {
			t.Fatal(err)
		}
		return len(wire)
	}
	one, two, five := size(1), size(2), size(5)
	perMember := two - one // header +1 member vs header +2 members
	if perMember <= 0 {
		t.Fatal("size did not grow with members")
	}
	if five-two != 3*perMember {
		t.Fatalf("non-linear: size(1)=%d size(2)=%d size(5)=%d (per member %d)",
			one, two, five, perMember)
	}
	// the wire cost of ONE party at2 Hz is exactly2 frames a second
	perPartyPerSec := 2 * two
	if perPartyPerSec != 2*(one+perMember) {
		t.Fatal("bandwidth formula mismatch")
	}
	t.Logf("status bytes:1 member=%d, step per member=%d,2-member=%d,5-member=%d → %d B/s per party at2 Hz",
		one, perMember, two, five, perPartyPerSec)
}

// The invitation countdown rounds UP to whole seconds (a fresh invite
// shows60, never59) and clamps at0.
func TestTTLSeconds(t *testing.T) {
	if got := TTLSeconds(wireNow.Add(60*time.Second), wireNow); got != 60 {
		t.Fatalf("fresh = %d, want60", got)
	}
	if got := TTLSeconds(wireNow.Add(60*time.Second+time.Millisecond), wireNow); got != 61 {
		t.Fatalf("60.001s = %d, want61 (ceil)", got)
	}
	if got := TTLSeconds(wireNow.Add(-time.Second), wireNow); got != 0 {
		t.Fatalf("past = %d, want0", got)
	}
}
