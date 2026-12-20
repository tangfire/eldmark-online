package main

// M6-2C-03 §2.3: sample ordering and isolation — the zone's sample
// sequence orders same-second pulls (the echo TS cannot), the
// confirmed-ownership gate rejects old-zone and presence-less reports,
// the sample cache stays bounded, and a SLOW zone's hung pull never
// delays another team's2 Hz frames (the healthy teams' cadence and
// stagger are measured while one zone hangs).

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partywire"
)

// Two samples inside the SAME second are ordered by the zone's sample
// sequence; a reordered (older sequence) report loses; old-zone and
// presence-less reports are gated with their own counter.
func TestZoneStatusSampleSequenceAndZoneGate(t *testing.T) {
	resetChatPresence(t)
	if !upsertChatPresence("z1", "127.0.0.1:1",
		[]string{"cr_a"}, time.Now().Unix(), 1, 1) {
		t.Fatal("presence seed rejected")
	}
	table := newZoneStatusTable()
	now := time.Unix(1700000000, 0)

	// same second, rising sequence: latest wins
	table.Apply("z1", 5, 100, []StatusSample{{CharRef: "cr_a", HealthQ: 10, Seq: 1}}, now)
	table.Apply("z1", 5, 100, []StatusSample{{CharRef: "cr_a", HealthQ: 20, Seq: 2}}, now)
	// the FIRST response re-delivered late (same second, older seq): loses
	table.Apply("z1", 5, 100, []StatusSample{{CharRef: "cr_a", HealthQ: 10, Seq: 1}},
		now.Add(time.Millisecond))
	// an old zone's late report after the switch: gated outright
	table.Apply("z2", 1, 101, []StatusSample{{CharRef: "cr_a", HealthQ: 99, Seq: 1}},
		now.Add(2*time.Millisecond))
	// a character with no confirmed presence: gated too
	table.Apply("z1", 5, 102, []StatusSample{{CharRef: "cr_ghost", HealthQ: 5, Seq: 3}},
		now.Add(3*time.Millisecond))

	s := table.Stats()
	if s.Applied != 1 || s.Merged != 1 || s.DroppedReorder != 1 || s.DroppedWrongZone != 2 {
		t.Fatalf("stats = %+v", s)
	}
	table.mu.Lock()
	e := table.entries["cr_a"]
	health, zone := e.sample.HealthQ, e.zone
	_, ghost := table.entries["cr_ghost"]
	table.mu.Unlock()
	if health != 20 || zone != "z1" || ghost {
		t.Fatalf("entry health=%d zone=%s ghost=%v, want20/z1/no ghost", health, zone, ghost)
	}
}

// The sample cache is bounded: past the cap the least recently sampled
// entries are evicted, the freshest survive.
func TestZoneStatusTableBoundedCache(t *testing.T) {
	resetChatPresence(t)
	total := statusEntryCap + 10
	refs := make([]string, 0, total)
	for i := 0; i < total; i++ {
		refs = append(refs, fmt.Sprintf("cr_%04d", i))
	}
	if !upsertChatPresence("z1", "127.0.0.1:1", refs, time.Now().Unix(), 1, 1) {
		t.Fatal("presence seed rejected")
	}
	table := newZoneStatusTable()
	base := time.Unix(1700000000, 0)
	for i := 0; i < total; i++ {
		ref := fmt.Sprintf("cr_%04d", i)
		table.Apply("z1", 5, int64(100+i),
			[]StatusSample{{CharRef: ref, HealthQ: i % 256, Seq: uint64(i + 1)}},
			base.Add(time.Duration(i)*time.Millisecond))
	}
	table.mu.Lock()
	n := len(table.entries)
	_, oldest := table.entries["cr_0000"]
	_, newest := table.entries[party.CharRef(fmt.Sprintf("cr_%04d", total-1))]
	table.mu.Unlock()
	if n != statusEntryCap {
		t.Fatalf("entries = %d, want the cap %d", n, statusEntryCap)
	}
	if oldest {
		t.Fatal("the oldest entry survived the eviction")
	}
	if !newest {
		t.Fatal("the newest entry was evicted")
	}
}

// A zone whose pull HANGS must not delay the other teams: the healthy
// parties keep their2 Hz cadence (measured), their phases stay
// staggered (measured), the hung zone's team gets no fabricated frames,
// and the hung pull surfaces as a counted fetch error once released —
// proof it ran asynchronously instead of blocking the tick.
func TestPartyStatusSlowZoneIsolationAndStagger(t *testing.T) {
	f := newPartyRPCFixture(t)
	aRef, bRef := f.alice.CharRef, f.bob.CharRef

	// four more characters: P1 {alice,bob} + P3 {eve,frank} on the
	// healthy zone, P2 {carol,dan} on the slow zone
	mk := func(user, char, name string) string {
		st := makeChar(t, context.Background(), f.store, user, char, name, 1)
		return st.CharRef
	}
	carol := mk("u-carol", "char-carol", "Carol")
	dan := mk("u-dan", "char-dan", "Dan")
	eve := mk("u-eve", "char-eve", "Eve")
	frank := mk("u-frank", "char-frank", "Frank")
	if !upsertChatPresence("z1", "127.0.0.1:1",
		[]string{aRef, bRef, eve, frank}, time.Now().Unix(), 1, 2) {
		t.Fatal("z1 roster rejected")
	}
	if !upsertChatPresence("z2", "slow-zone-addr",
		[]string{carol, dan}, time.Now().Unix(), 1, 1) {
		t.Fatal("z2 roster rejected")
	}
	for _, m := range []struct{ uid, sid, ref string }{
		{"u-carol", "sock-carol", carol},
		{"u-dan", "sock-dan", dan},
		{"u-eve", "sock-eve", eve},
		{"u-frank", "sock-frank", frank},
	} {
		f.stream.members = append(f.stream.members,
			testPresence{uid: m.uid, sid: m.sid, status: m.ref})
		f.sessions.Bind(m.uid, party.CharRef(m.ref), m.sid)
	}
	// three parties: alice→bob, carol→dan, eve→frank (invite ids are
	// global: formed in order1,2,3)
	forms := []struct {
		iu, is, ir, tu, ts, tr, req string
		inviteID                    string
	}{
		{"u-alice", "sock-alice", aRef, "u-bob", "sock-bob", bRef, "p1", "1"},
		{"u-carol", "sock-carol", carol, "u-dan", "sock-dan", dan, "p2", "2"},
		{"u-eve", "sock-eve", eve, "u-frank", "sock-frank", frank, "p3", "3"},
	}
	for _, form := range forms {
		mustRPC(t, f, rpcIDPartyInvite, form.iu, form.is,
			`{"actor_ref":"`+form.ir+`","target_ref":"`+form.tr+`","request_id":"`+form.req+`i"}`)
		mustRPC(t, f, rpcIDPartyRespond, form.tu, form.ts,
			`{"actor_ref":"`+form.tr+`","target_ref":"`+form.ir+`","invite_id":"`+form.inviteID+
				`","accept":true,"request_id":"`+form.req+`r"}`)
	}
	pid1 := partywire.U64(uint64(partyPIDOf(f, aRef)))
	pid2 := partywire.U64(uint64(partyPIDOf(f, carol)))
	pid3 := partywire.U64(uint64(partyPIDOf(f, eve)))

	// the hung pull: blocks until released, then fails once
	release := make(chan struct{})
	var releaseOnce atomic.Bool
	releaseFn := func() {
		if releaseOnce.CompareAndSwap(false, true) {
			close(release)
		}
	}
	t.Cleanup(releaseFn)
	var fastSeq atomic.Uint64
	fetch := func(addr string, key []byte) (zoneStatusPayload, error) {
		if addr == "slow-zone-addr" {
			<-release
			return zoneStatusPayload{}, errStatusFetch
		}
		seq := fastSeq.Add(1)
		return zoneStatusPayload{
			ZoneID: "z1", Gen: 1, TS: time.Now().Unix(),
			Samples: []StatusSample{
				{CharRef: aRef, HealthQ: 200, Seq: seq},
				{CharRef: bRef, HealthQ: 90, Seq: seq},
				{CharRef: eve, HealthQ: 128, Seq: seq},
				{CharRef: frank, HealthQ: 64, Seq: seq},
			},
		}, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	table := newZoneStatusTable()
	stop, started := startPartyStatusTicker(ctx, partyStatusDeps{
		svc: f.svc, table: table, push: f.push,
		key: []byte("k"), every: 20 * time.Millisecond, fetch: fetch,
	})
	if !started {
		t.Fatal("ticker refused to start")
	}
	defer stop()

	// record every status frame with its PUSH time and party
	type frameAt struct {
		pid string
		at  time.Time
	}
	var frames []frameAt
	seen := 0
	poll := func() {
		f.stream.mu.Lock()
		data := append([]string(nil), f.stream.sentData...)
		sentAt := append([]time.Time(nil), f.stream.sentAt...)
		f.stream.mu.Unlock()
		for i := seen; i < len(data); i++ {
			var env struct {
				Type    string `json:"type"`
				PartyID string `json:"party_id"`
			}
			if json.Unmarshal([]byte(data[i]), &env) == nil && env.Type == "party_status" {
				// the PUSH time (the fake stamps every send): poll
				// time would blur frames sharing a poll window and
				// hide the very stagger being measured
				ts := time.Now()
				if i < len(sentAt) {
					ts = sentAt[i]
				}
				frames = append(frames, frameAt{pid: env.PartyID, at: ts})
			}
		}
		seen = len(data)
	}

	// MEASURE while the slow zone hangs: healthy teams' cadence
	const window = 240 * time.Millisecond //12 intervals
	start := time.Now()
	for time.Since(start) < window {
		poll()
		time.Sleep(2 * time.Millisecond)
	}
	poll()
	stats := table.Stats()
	if stats.FetchErrors != 0 {
		t.Fatalf("the hung pull reported early: %+v", stats)
	}
	countOf := func(pid string) int {
		n := 0
		for _, fr := range frames {
			if fr.pid == pid {
				n++
			}
		}
		return n
	}
	if n := countOf(pid1); n < 8 {
		t.Fatalf("healthy team P1 got %d frames in %v while another zone hung, want ≥8 (cadence kept)", n, window)
	}
	if n := countOf(pid3); n < 8 {
		t.Fatalf("healthy team P3 got %d frames in %v while another zone hung, want ≥8", n, window)
	}
	if n := countOf(pid2); n != 0 {
		t.Fatalf("the slow zone's team got %d fabricated frames, want0 (its samples never arrived)", n)
	}
	// cadence: no healthy team gapped out (≤3 intervals between frames)
	for _, pid := range []string{pid1, pid3} {
		var prev time.Time
		for _, fr := range frames {
			if fr.pid != pid {
				continue
			}
			if !prev.IsZero() && fr.at.Sub(prev) > 3*20*time.Millisecond {
				t.Fatalf("team %s gap %v exceeds3 intervals", pid, fr.at.Sub(prev))
			}
			prev = fr.at
		}
	}
	// stagger: the healthy teams' first frames are phase-shifted, not
	// all bunched on one tick (the scheduler spreads by party index)
	firstOf := func(pid string) time.Time {
		for _, fr := range frames {
			if fr.pid == pid {
				return fr.at
			}
		}
		return time.Time{}
	}
	d := firstOf(pid1).Sub(firstOf(pid3))
	if d < 0 {
		d = -d
	}
	if d < 3*time.Millisecond {
		per := map[string]int{}
		var head []string
		for i, fr := range frames {
			per[fr.pid]++
			if i < 6 {
				head = append(head, fmt.Sprintf("%s@%dms", fr.pid, fr.at.Sub(start).Milliseconds()))
			}
		}
		t.Fatalf("teams P1 and P3 fired %v apart — the stagger is gone (p1=%q p3=%q p2=%q head=%v per-pid=%v)",
			d, pid1, pid3, pid2, head, per)
	}

	// release the hung pull: its error is counted (proving it ran
	// asynchronously — a serial ticker would still be stuck inside it)
	releaseFn()
	deadline := time.Now().Add(2 * time.Second)
	for table.Stats().FetchErrors == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the slow zone's error was never counted: %+v", table.Stats())
		}
		time.Sleep(5 * time.Millisecond)
	}
}
