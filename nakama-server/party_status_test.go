package main

// M: the cross-zone status pipeline in process — table merge rules
// (instance generations, reorder, latest-wins), frame assembly (omit
// without sample, explicit stale, roster authoritative), the golden
// vector consumption from the ZONE side's sampler, and the single
// ticker lifecycle (fetch errors counted, dissolved parties stop,
// duplicate start refused, stop ends it). No external network: the
// fetch is injected, the push is the fake stream.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partywire"
)

func TestZoneStatusTableMergeRules(t *testing.T) {
	// the confirmed-ownership gate (M6-2C-03 §2.3) needs live presence
	// in the reporting zone — seed it for both sampled characters
	resetChatPresence(t)
	if !upsertChatPresence("z1", "127.0.0.1:1",
		[]string{"cr_a", "cr_b"}, time.Now().Unix(), 1, 1) {
		t.Fatal("presence seed rejected")
	}
	table := newZoneStatusTable()
	now := time.Unix(1700000000, 0)
	sample := func(ref string) []StatusSample {
		return []StatusSample{{CharRef: ref, HealthQ: 200}}
	}

	// first report: applied
	table.Apply("z1", 5, 100, sample("cr_a"), now)
	// a newer timestamp for the same character: merged (latest wins)
	table.Apply("z1", 5, 101, sample("cr_a"), now.Add(time.Second))
	// an OLDER timestamp (reordered frame): dropped
	table.Apply("z1", 5, 99, sample("cr_a"), now.Add(2*time.Second))
	// an OLD process reporting: the whole report is rejected
	table.Apply("z1", 4, 200, sample("cr_a"), now.Add(3*time.Second))
	table.Apply("z1", 4, 200, sample("cr_b"), now.Add(3*time.Second))

	s := table.Stats()
	if s.Applied != 1 || s.Merged != 1 || s.DroppedReorder != 1 || s.DroppedOldGen != 2 {
		t.Fatalf("stats = %+v", s)
	}
	// the merged value survived every rejected write
	table.mu.Lock()
	e := table.entries["cr_a"]
	ts, health := e.ts, e.sample.HealthQ
	table.mu.Unlock()
	if ts != 101 || health != 200 {
		t.Fatalf("entry = ts%d health%d, want the newest", ts, health)
	}

	// a RESTARTED process (greater gen) reports: accepted again (the
	// existing entry is MERGED — the reject above never stored it)
	table.Apply("z1", 6, 500, sample("cr_a"), now.Add(4*time.Second))
	s = table.Stats()
	if s.Merged != 2 || s.Applied != 1 {
		t.Fatalf("after restart stats = %+v, want merged2 applied1", s)
	}
}

// Frame assembly: members without a sample are omitted (the roster stays
// authoritative), offline members are stale, and a sample that went quiet
// is explicitly stale — never presented as live.
func TestBuildPartyStatusOmitsAndMarksStale(t *testing.T) {
	f := newPartyRPCFixture(t)
	// form the party {alice, bob} through the handlers
	aRef, bRef := f.alice.CharRef, f.bob.CharRef
	mustRPC(t, f, rpcIDPartyInvite, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","target_ref":"`+bRef+`","request_id":"i1"}`)
	mustRPC(t, f, rpcIDPartyRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","target_ref":"`+aRef+`","invite_id":"1","accept":true,"request_id":"r1"}`)
	pid := partyPIDOf(f, aRef)

	table := newZoneStatusTable()
	now := time.Unix(1700000000, 0)
	// only alice reported (bob's zone has no sample for him yet)
	table.Apply("z1", 1, 10, []StatusSample{{CharRef: aRef, HealthQ: 128}}, now)

	msg, recips, omitted, ok := buildPartyStatus(f.svc, table, pid, now)
	if !ok {
		t.Fatal("party not found")
	}
	if len(msg.Members) != 1 || msg.Members[0].Ref != aRef || omitted != 1 {
		t.Fatalf("members = %+v omitted=%d, want alice only", msg.Members, omitted)
	}
	if len(recips) != 2 {
		t.Fatalf("recips = %v, want both members (push reaches the roster)", recips)
	}
	if msg.Members[0].Stale || !msg.Members[0].Online {
		t.Fatalf("fresh frame = %+v", msg.Members[0])
	}

	// the sample goes quiet beyond the threshold: stale, still delivered
	later := now.Add(statusStaleAfter + time.Second)
	msg2, _, _, ok := buildPartyStatus(f.svc, table, pid, later)
	if !ok || len(msg2.Members) != 1 || !msg2.Members[0].Stale {
		t.Fatalf("quiet frame = %+v ok=%v, want stale", msg2.Members, ok)
	}
	// a dissolved party stops producing frames
	mustRPC(t, f, rpcIDPartyLeave, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","party_id":"`+msg.PartyID+`","request_id":"l1"}`)
	if _, _, _, ok := buildPartyStatus(f.svc, table, pid, later); ok {
		t.Fatal("a dissolved party still builds a frame")
	}
}

// partyPIDOf reads the server-side party id of a member.
func partyPIDOf(f *partyRPCFixture, ref string) party.PartyID {
	snap := f.svc.Manager().Snapshot(party.CharRef(ref))
	return snap.Party.ID
}

// The cross-module golden vector: the ZONE sampler's JSON (written by
// go-zone-server's TestStatusGoldenVector) is consumed here, mapped into
// a frame and applied to a receiver — the field contract of both ends.
func TestPartyStatusGoldenVectorConsumption(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "testdata", "party_status_v1.json"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var payload zoneStatusPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("parse golden: %v", err)
	}
	if payload.ZoneID != "inst-golden" || payload.Gen != 1700000000123 || len(payload.Samples) != 2 {
		t.Fatalf("payload = %+v", payload)
	}

	f := newPartyRPCFixture(t)
	// a party holding exactly the two golden characters
	// the fixture's characters have their own refs — build the party
	// from them and remap the golden samples onto those refs below (the
	// vector pins the FIELD contract, not this scenario's identities)
	aRef, bRef := f.alice.CharRef, f.bob.CharRef
	mustRPC(t, f, rpcIDPartyInvite, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","target_ref":"`+bRef+`","request_id":"i1"}`)
	mustRPC(t, f, rpcIDPartyRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","target_ref":"`+aRef+`","invite_id":"1","accept":true,"request_id":"r1"}`)
	pid := partyPIDOf(f, aRef)

	// remap the golden samples onto the fixture's refs (the vector pins
	// the FIELD contract; the identity is scenario-local)
	byFixture := map[string]StatusSample{
		aRef: payload.Samples[0],
		bRef: payload.Samples[1],
	}
	samples := []StatusSample{byFixture[aRef], byFixture[bRef]}
	for i := range samples {
		samples[i].CharRef = []string{aRef, bRef}[i]
	}
	// the confirmed-ownership gate requires presence in the golden's
	// instance: re-home both characters there (M6-2C-03 §2.3)
	markChatCharAuth(aRef, payload.ZoneID)
	markChatCharAuth(bRef, payload.ZoneID)
	if !upsertChatPresence(payload.ZoneID, "127.0.0.1:9",
		[]string{aRef, bRef}, time.Now().Unix(), 1, 1) {
		t.Fatal("presence re-home rejected")
	}
	if payload.Samples[0].Seq == 0 || payload.Samples[1].Seq == 0 {
		t.Fatalf("golden samples carry no sample sequence: %+v", payload.Samples)
	}
	table := newZoneStatusTable()
	now := time.Unix(1700000000, 0)
	table.Apply(payload.ZoneID, payload.Gen, payload.TS, samples, now)

	msg, _, _, ok := buildPartyStatus(f.svc, table, pid, now)
	if !ok || len(msg.Members) != 2 {
		t.Fatalf("frame = %+v ok=%v", msg, ok)
	}
	alice := msg.Members[0]
	if alice.HealthQ != 180 || alice.Stamina != nil || alice.Zone != "inst-golden" {
		t.Fatalf("alice line = %+v (golden field mapping broken)", alice)
	}
	bob := msg.Members[1]
	if bob.HealthQ != 255 || bob.Status&partywire.StatusDead == 0 {
		t.Fatalf("bob line = %+v, want full health + dead bit", bob)
	}
	// the frame encodes and a receiver applies it
	wire, err := partywire.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	rcv := partywire.NewReceiver()
	rosterWire, _ := partywire.Marshal(partywire.PartyRoster{
		Type: partywire.TypeRoster, PartyID: msg.PartyID, Revision: "1",
		Leader: aRef, Members: []partywire.RosterMember{
			{Ref: aRef, Name: "Alice", Online: true},
			{Ref: bRef, Name: "Bob", Online: true},
		},
	})
	if out, _ := rcv.Apply(rosterWire); out != partywire.Applied {
		t.Fatalf("roster apply = %v", out)
	}
	if out, _ := rcv.Apply(wire); out != partywire.Applied {
		t.Fatalf("status apply = %v", out)
	}
	states, _, ok := rcv.Status(msg.PartyID)
	if !ok || len(states) != 2 || states[0].HealthQ != 180 {
		t.Fatalf("receiver states = %+v", states)
	}
	t.Logf("golden frame: %d bytes for %d members (%d B/member at2 Hz = %d B/s per party)",
		len(wire), len(msg.Members), len(wire)/len(msg.Members),
		2*len(wire))
}

// The single ticker: pulls (injected fetch), applies, pushes staggered
// frames; fetch errors are counted and never fatal; duplicate start is
// refused; stop ends the loop.
func TestPartyStatusTickerLifecycle(t *testing.T) {
	f := newPartyRPCFixture(t)
	aRef, bRef := f.alice.CharRef, f.bob.CharRef
	mustRPC(t, f, rpcIDPartyInvite, "u-alice", "sock-alice",
		`{"actor_ref":"`+aRef+`","target_ref":"`+bRef+`","request_id":"i1"}`)
	mustRPC(t, f, rpcIDPartyRespond, "u-bob", "sock-bob",
		`{"actor_ref":"`+bRef+`","target_ref":"`+aRef+`","invite_id":"1","accept":true,"request_id":"r1"}`)

	table := newZoneStatusTable()
	fetchErr := make(chan bool, 1) // toggles the scripted failure
	fetch := func(addr string, key []byte) (zoneStatusPayload, error) {
		select {
		case fail := <-fetchErr:
			if fail {
				return zoneStatusPayload{}, errStatusFetch
			}
		default:
		}
		return zoneStatusPayload{
			ZoneID: "z1", Gen: 1, TS: time.Now().Unix(),
			Samples: []StatusSample{
				{CharRef: aRef, HealthQ: 200},
				{CharRef: bRef, HealthQ: 90},
			},
		}, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, started := startPartyStatusTicker(ctx, partyStatusDeps{
		svc: f.svc, table: table, push: f.push,
		key: []byte("k"), every: 20 * time.Millisecond, fetch: fetch,
	})
	if !started {
		t.Fatal("first start refused")
	}
	defer stop()
	if _, started2 := startPartyStatusTicker(ctx, partyStatusDeps{
		svc: f.svc, table: table, push: f.push, fetch: fetch,
	}); started2 {
		t.Fatal("duplicate start accepted")
	}

	// frames flow until at least one status message lands on the stream
	deadline := time.Now().Add(2 * time.Second)
	for {
		if hasStatusFrame(f) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no status frame arrived; stats=%+v", table.Stats())
		}
		time.Sleep(5 * time.Millisecond)
	}
	s1 := table.Stats()
	if s1.FramesSent == 0 || s1.Applied == 0 {
		t.Fatalf("stats = %+v", s1)
	}

	// a failing zone pull is counted, the ticker keeps running
	fetchErr <- true
	deadline = time.Now().Add(2 * time.Second)
	for table.Stats().FetchErrors == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("fetch errors never counted: %+v", table.Stats())
		}
		time.Sleep(5 * time.Millisecond)
	}
	// …and recovers when the zone answers again
	fetchErr <- false

	stop()
	stop() // idempotent
	settled := table.Stats().FramesSent
	time.Sleep(60 * time.Millisecond) // three intervals
	if table.Stats().FramesSent != settled {
		t.Fatalf("frames continued after stop: %d → %d", settled, table.Stats().FramesSent)
	}
}

// errStatusFetch is the scripted pull failure.
var errStatusFetch = statusFetchError("injected status fetch failure")

type statusFetchError string

func (e statusFetchError) Error() string { return string(e) }

// hasStatusFrame reports whether a party_status payload reached the
// fake stream.
func hasStatusFrame(f *partyRPCFixture) bool {
	f.stream.mu.Lock()
	defer f.stream.mu.Unlock()
	for _, data := range f.stream.sentData {
		var env struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(data), &env) == nil && env.Type == partywire.TypeStatus {
			return true
		}
	}
	return false
}
