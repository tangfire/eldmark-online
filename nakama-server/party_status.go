package main

// Cross-zone party status (M6-2C-NIGHT-02 M): Nakama PULLS each live
// zone's /party_status endpoint (the same HMAC-signed query pattern as
// /chat_peers, distinct intent), merges the samples into a latest-wins
// table, and every500 ms builds and pushes the DUE parties' status
// frames through partywire.StatusScheduler (evenly staggered, dynamic
// membership). One goroutine for the whole feature — never one per
// member, never per Tick — and the zone side answers from its published
// tick snapshot so its tick loop never waits.
//
// Merge semantics: the newest instance generation wins wholesale (a
// restarted zone's report replaces the old process's), per-character
// timestamps drop reordered frames, and a sample older than
// statusStaleAfter is still delivered but explicitly marked stale (the
// client must not present it as live). Members without a sample are
// OMITTED from the frame — the roster message stays authoritative for
// membership, and stamina travels as an explicit null (never a fake0).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partyapp"
	"github.com/heroiclabs/nakama-project-template/internal/partywire"
)

// statusStaleAfter: a sample older than this (without a fresher one) is
// delivered with Stale=true — three status intervals of slack.
const statusStaleAfter = 3 * time.Second

// StatusSample mirrors the zone's game.MemberSample on the wire (the
// golden vector testdata/party_status_v1.json pins the field names on
// both sides).
type StatusSample struct {
	CharRef string
	HealthQ int
	Stamina *int // explicit unknown when nil
	Status  int
	X, Y, Z float64
	// Seq is the ZONE's per-process sample sequence (stamped by the
	// sampler on every response): two samples inside the same second
	// are ordered by it — the echo timestamp alone cannot (it is the
	// pull's second-level TS) (M6-2C-03 §2.3).
	Seq uint64
}

// partystatusSigInput / signPartystatus mirror the zone's
// go-zone-server/internal/control copy BYTE FOR BYTE (the two modules
// cannot import each other's internal packages — the same discipline as
// the chat presence signature; both sides pin the "partystatus|<ts>"
// intent in their tests, so a captured /chat_peers query can never be
// replayed against /party_status or vice versa).
func partystatusSigInput(ts int64) string {
	return "partystatus|" + strconv.FormatInt(ts, 10)
}

func signPartystatus(ts int64, key []byte) string {
	return hmacBase64(partystatusSigInput(ts), key)
}

// zoneStatusPayload is the /party_status response body.
type zoneStatusPayload struct {
	ZoneID  string         `json:"zone_id"`
	Gen     uint64         `json:"gen"`
	TS      int64          `json:"ts"`
	Samples []StatusSample `json:"samples"`
}

type statusEntry struct {
	sample     StatusSample
	zone       string
	gen        uint64
	ts         int64
	receivedAt time.Time
}

// StatusStats are the observable merge/send counters (bounded, no
// per-player labels, no message bodies — stage S).
type StatusStats struct {
	ApplyCalls       int
	Applied          int // new character sample stored
	Merged           int // existing sample replaced (latest wins)
	DroppedOldGen    int // a previous instance's late report
	DroppedReorder   int // an older timestamp/sample sequence for the same character
	DroppedWrongZone int // sample from a zone the character is not confirmed in (or no presence)
	FramesSent       int
	FrameMembers     int // member lines across sent frames
	OmittedMembers   int // roster members with no sample in sent frames
	StaleMarked      int // lines delivered with Stale=true
	FetchErrors      int // zone pull failures (network/HTTP)
	PushFailures     int // frames whose push hit a failure
}

// zoneStatusTable is the merge point: there is no queue — the latest
// sample for a character simply replaces the previous one (that IS the
// merge), and what cannot be applied is counted and dropped.
type zoneStatusTable struct {
	mu       sync.Mutex
	entries  map[party.CharRef]*statusEntry
	zoneGens map[string]uint64 // greatest instance generation seen per zone
	stats    StatusStats
}

func newZoneStatusTable() *zoneStatusTable {
	return &zoneStatusTable{
		entries:  map[party.CharRef]*statusEntry{},
		zoneGens: map[string]uint64{},
	}
}

// Apply merges one zone report; now is the receive time (injected so
// tests control staleness).
func (t *zoneStatusTable) Apply(zoneID string, gen uint64, ts int64, samples []StatusSample, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stats.ApplyCalls++
	if zoneID == "" {
		return
	}
	// Presence-confirmed instance gate (M6-2C-05 finding5): the
	// directory can already confirm a NEWER instance (chat_presence
	// lands before the restarted process's first status report) — a
	// late report from the old instance is dropped whole here, and the
	// frame builder marks entries that PREDATE the takeover stale.
	if confirmed := chatZoneGen(zoneID); confirmed > gen {
		t.stats.DroppedOldGen += len(samples)
		return
	}
	if gen < t.zoneGens[zoneID] {
		// an OLD process reporting: reject the whole report (the same
		// instance gate the chat presence uses)
		t.stats.DroppedOldGen += len(samples)
		return
	}
	if gen > t.zoneGens[zoneID] {
		t.zoneGens[zoneID] = gen // restarted process: fresh sequence space
	}
	for _, s := range samples {
		if s.CharRef == "" {
			continue
		}
		// Confirmed-ownership gate (M6-2C-03 §2.3): a sample only
		// lands while its character is CONFIRMED in the REPORTING
		// zone. An old zone's late report after a switch — or any
		// report for a character with no live presence — can never
		// overwrite the current zone's sample, position or freshness.
		rec := chatPresenceOf(s.CharRef)
		if rec == nil || rec.ZoneID != zoneID {
			t.stats.DroppedWrongZone++
			continue
		}
		if e, ok := t.entries[party.CharRef(s.CharRef)]; ok {
			if e.zone == zoneID && e.gen == gen && s.Seq > 0 && e.sample.Seq > 0 {
				// same zone instance: the sample sequence orders
				// same-second reports (the pull's TS cannot)
				if s.Seq <= e.sample.Seq {
					t.stats.DroppedReorder++
					continue
				}
			} else if e.zone == zoneID && ts < e.ts {
				t.stats.DroppedReorder++ // an older frame loses
				continue
			}
			t.stats.Merged++
		} else {
			t.stats.Applied++
		}
		t.entries[party.CharRef(s.CharRef)] = &statusEntry{
			sample: s, zone: zoneID, gen: gen, ts: ts, receivedAt: now,
		}
	}
	// bounded cache: characters churn through zones — past the cap the
	// least recently sampled entries are evicted (a live member's next
	// beat re-populates theirs; the roster message stays authoritative
	// for membership either way).
	if len(t.entries) > statusEntryCap {
		t.evictOldestLocked()
	}
}

// statusEntryCap bounds the per-character sample cache.
const statusEntryCap = 4096

// evictOldestLocked drops the oldest entries until the map fits the cap.
// Caller holds t.mu.
func (t *zoneStatusTable) evictOldestLocked() {
	type aged struct {
		ref party.CharRef
		at  time.Time
	}
	list := make([]aged, 0, len(t.entries))
	for ref, e := range t.entries {
		list = append(list, aged{ref, e.receivedAt})
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].at.Equal(list[j].at) {
			return list[i].at.Before(list[j].at)
		}
		return list[i].ref < list[j].ref // deterministic tie-break
	})
	// M6-2C-05 finding6: the bound must be FIXED before deleting —
	// recomputing len(t.entries)-cap every iteration shrinks it while
	// the loop runs (4106 written → only5 evicted →4101 left).
	toRemove := len(t.entries) - statusEntryCap
	if toRemove <= 0 {
		return
	}
	for i := 0; i < toRemove && i < len(list); i++ {
		delete(t.entries, list[i].ref)
	}
}

// Stats returns a copy of the counters.
func (t *zoneStatusTable) Stats() StatusStats {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stats
}

// --- frame building -------------------------------------------------------------

// buildPartyStatus assembles ONE due party's frame: roster members that
// have a sample (stale ones flagged); members without a sample are
// omitted — the roster message stays authoritative for membership.
// ok=false when the party no longer exists (the scheduler drops it).
func buildPartyStatus(svc *partyapp.Service, table *zoneStatusTable,
	pid party.PartyID, now time.Time) (partywire.PartyStatus, []party.CharRef, int, bool) {
	roster, ok := svc.Party(pid)
	if !ok {
		return partywire.PartyStatus{}, nil, 0, false
	}
	table.mu.Lock()
	defer table.mu.Unlock()
	// the seq is the2 Hz slot index: monotone for this party and stable
	// across frames built in the same slot
	seq := uint64(now.UnixNano() / int64(500*time.Millisecond))
	msg := partywire.PartyStatus{
		Type:    partywire.TypeStatus,
		PartyID: partywire.U64(uint64(pid)),
		Seq:     partywire.U64(seq),
		Members: make([]partywire.StatusMember, 0, len(roster.Members)),
	}
	recips := make([]party.CharRef, 0, len(roster.Members))
	omitted := 0
	for _, m := range roster.Members {
		recips = append(recips, m.CharRef)
		e, has := table.entries[m.CharRef]
		if !has {
			omitted++ // no sample yet: leave them out of the frame
			continue
		}
		// The entry must belong to the character's CONFIRMED zone: a
		// sample from a zone they have LEFT is no sample at all (the
		// next beat from the current zone fills it in) — an old zone's
		// data can never surface as live position or health.
		if rec := chatPresenceOf(string(m.CharRef)); rec != nil && rec.ZoneID != e.zone {
			omitted++
			continue
		}
		isStale := !m.Online || now.Sub(e.receivedAt) > statusStaleAfter
		// M6-2C-05 finding5: the directory may already confirm a NEWER
		// instance than this sample's — surface the line as stale, never
		// fresh (the new instance's next report replaces it).
		if chatZoneGen(e.zone) > e.gen {
			isStale = true
		}
		msg.Members = append(msg.Members, partywire.StatusMember{
			Ref:     string(m.CharRef),
			HealthQ: e.sample.HealthQ,
			Stamina: e.sample.Stamina, // nil = explicit unknown
			Status:  e.sample.Status,
			X:       e.sample.X, Y: e.sample.Y, Z: e.sample.Z,
			Zone:   e.zone,
			Online: m.Online,
			Stale:  isStale,
		})
	}
	return msg, recips, omitted, true
}

// --- pulling and the ticker ------------------------------------------------------

// statusFetch pulls one zone's payload (injected: HTTP in production,
// scripted in tests — never a real network in unit tests).
type statusFetch func(addr string, key []byte) (zoneStatusPayload, error)

// defaultStatusFetch is the production pull: POST /party_status with the
// shared-key signature and a short timeout (a slow zone is one failed
// fetch, never a blocked ticker). The address comes ONLY from the
// authenticated chat presence table (HMAC-verified zone reports — the
// same trust model as the existing /chat_peers dial), never from client
// input.
func defaultStatusFetch(addr string, key []byte) (zoneStatusPayload, error) {
	var payload zoneStatusPayload
	body, err := json.Marshal(struct {
		TS  int64  `json:"ts"`
		Sig string `json:"sig"`
	}{TS: time.Now().Unix(), Sig: signPartystatus(time.Now().Unix(), key)})
	if err != nil {
		return payload, err
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Post("http://"+addr+"/party_status", "application/json", bytes.NewReader(body))
	if err != nil {
		return payload, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return payload, fmt.Errorf("party_status: status %d", resp.StatusCode)
	}
	err = json.NewDecoder(resp.Body).Decode(&payload)
	return payload, err
}

// zoneAddrs collects the distinct live (zone → query address) pairs from
// the chat presence table — the zones that are actually reporting.
func zoneAddrs() map[string]string {
	out := map[string]string{}
	chatPresenceMu.RLock()
	defer chatPresenceMu.RUnlock()
	for _, rec := range chatPresence {
		if rec.ZoneID != "" && rec.QueryAddr != "" {
			out[rec.ZoneID] = rec.QueryAddr
		}
	}
	return out
}

// partyStatusDeps wires the ticker (production values in InitModule,
// fakes in tests).
type partyStatusDeps struct {
	svc   *partyapp.Service
	table *zoneStatusTable
	push  *streamPush
	key   []byte
	every time.Duration
	fetch statusFetch // nil → defaultStatusFetch
}

var (
	partyStatusMu     sync.Mutex
	partyStatusCancel context.CancelFunc
)

// startPartyStatusTicker runs the ONE status loop: pull the live zones
// (once per frame interval per zone, ASYNC — a slow zone never blocks
// another team), merge, sync the stagger scheduler with the live
// parties, build and push the due frames. The ticker runs on the
// StatusGrid: a grid FINER than the phase spacing, because a tick
// coarser than the spacing collapses every party onto the same tick and
// the designed stagger never reaches the wire (M6-2C-03 §2.3).
// Duplicate starts are refused; the returned stop is idempotent and
// ends the goroutine (same lifecycle discipline as startPartyExpiry).
func startPartyStatusTicker(ctx context.Context, deps partyStatusDeps) (stop func(), started bool) {
	if deps.every <= 0 {
		deps.every = partywire.StatusInterval
	}
	fetch := deps.fetch
	if fetch == nil {
		fetch = defaultStatusFetch
	}
	partyStatusMu.Lock()
	defer partyStatusMu.Unlock()
	if partyStatusCancel != nil {
		return func() {}, false
	}
	runCtx, cancel := context.WithCancel(ctx)
	partyStatusCancel = cancel
	// done lets stop() wait for the single ticker goroutine to leave its
	// select loop: cancelling the context alone is asynchronous, so a tick
	// already in progress could still push one frame after stop returned
	// (flaky TestPartyStatusTickerLifecycle: frames continued after stop).
	done := make(chan struct{})

	go func() {
		defer close(done)
		// the grid ticker: phase resolution + retries; the FRAME and
		// FETCH cadence stay deps.every (see lastPull below)
		ticker := time.NewTicker(partywire.StatusGrid(deps.every))
		defer ticker.Stop()
		var sched *partywire.StatusScheduler
		// one in-flight pull per zone: bounded goroutines (≤ zone count),
		// a slow zone never blocks another zone's merge or frames
		var pullMu sync.Mutex
		pulling := map[string]bool{}
		lastPull := map[string]time.Time{}
		for {
			select {
			case <-runCtx.Done():
				return
			case now := <-ticker.C:
				//1. pull + merge ASYNC — the tick itself never waits on
				// the network (M6-2C-03 §2.3): results merge when they
				// arrive, the frame step reads already-merged data, and
				// a zone whose pull is still running is simply skipped
				// this tick (fetch errors are counted, never fatal).
				for zoneID, addr := range zoneAddrs() {
					// one pull per FRAME interval per zone: the grid
					// ticks8× more often than the frame cadence —
					// pulling on every grid would multiply the zone's
					// request rate for no freshness gain
					if t, ok := lastPull[zoneID]; ok && now.Sub(t) < deps.every {
						continue
					}
					pullMu.Lock()
					busy := pulling[zoneID]
					if !busy {
						pulling[zoneID] = true
						lastPull[zoneID] = now
					}
					pullMu.Unlock()
					if busy {
						continue
					}
					go func(zoneID, addr string) {
						payload, err := fetch(addr, deps.key)
						if err != nil {
							deps.table.mu.Lock()
							deps.table.stats.FetchErrors++
							deps.table.mu.Unlock()
						} else {
							// receive time = completion time: staleness
							// measures the data's real age
							deps.table.Apply(payload.ZoneID, payload.Gen,
								payload.TS, payload.Samples, time.Now())
						}
						pullMu.Lock()
						delete(pulling, zoneID)
						pullMu.Unlock()
					}(zoneID, addr)
				}
				//2. sync the scheduler with the live party set
				ids := deps.svc.PartyIDs()
				if sched == nil {
					sched = partywire.NewStatusScheduler(partyIDsToStrings(ids), deps.every, now)
				} else {
					syncScheduler(sched, ids, now)
				}
				//3. build + push the due frames
				for _, pidStr := range sched.Due(now) {
					pid, ok := partywire.ParseID(pidStr)
					if !ok {
						continue
					}
					msg, recips, omitted, ok := buildPartyStatus(deps.svc, deps.table,
						party.PartyID(pid), now)
					if !ok {
						sched.Remove(pidStr) // dissolved: stop scheduling it
						continue
					}
					if len(msg.Members) == 0 {
						// nothing to show yet: pull the retry forward
						// one grid step instead of losing the slot (the
						// samples land, the frame follows within a grid)
						sched.Retry(pidStr, now)
						continue
					}
					data, err := partywire.Marshal(msg)
					if err != nil {
						continue
					}
					fails := deps.push.FailureCount()
					deps.push.Send(recips, data)
					deps.table.mu.Lock()
					deps.table.stats.FramesSent++
					deps.table.stats.FrameMembers += len(msg.Members)
					deps.table.stats.OmittedMembers += omitted
					for _, sm := range msg.Members {
						if sm.Stale {
							deps.table.stats.StaleMarked++
						}
					}
					if deps.push.FailureCount() > fails {
						deps.table.stats.PushFailures++
					}
					deps.table.mu.Unlock()
				}
			}
		}
	}()
	return func() {
		partyStatusMu.Lock()
		if partyStatusCancel != nil {
			partyStatusCancel()
			partyStatusCancel = nil
		}
		partyStatusMu.Unlock()
		// Wait for the loop to exit so no frame can be pushed after stop
		// returns; idempotent callers re-enter after done is already closed.
		<-done
	}, true
}

func partyIDsToStrings(ids []party.PartyID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, partywire.U64(uint64(id)))
	}
	return out
}

// syncScheduler adds new parties and removes gone ones (the stagger
// phases of surviving parties are untouched).
func syncScheduler(s *partywire.StatusScheduler, ids []party.PartyID, now time.Time) {
	live := map[string]bool{}
	for _, id := range partyIDsToStrings(ids) {
		live[id] = true
		s.Add(id, now)
	}
	for _, id := range s.PartyIDs() {
		if !live[id] {
			s.Remove(id)
		}
	}
}
