package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tangfire/tickfire/protocol"
	"github.com/tangfire/tickfire/zone"
)

// integrityReport is the M6-1C §4.1/§4.2 JSON evidence: per-receiver frame
// completeness and entity-set integrity over a fixed64-player roster, plus
// the tick/bandwidth/event ledgers.
type integrityReport struct {
	Timestamp string  `json:"timestamp"`
	Clients   int     `json:"clients"`
	DurationS float64 `json:"duration_s"`
	Expected  int     `json:"expected_remote_ids"` //63 peers + dummy

	Frames struct {
		PerClientMin int `json:"per_client_min"`
		PerClientMax int `json:"per_client_max"`
		Total        int `json:"total"`
		// MissingWholeFrames: cadence ticks the server sends
		// (tick%2 == entityID%2, zone/actor.go sendSnapshots) between the
		// first and last completed tick of that receiver that never
		// completed — window-edge in-flight packets excluded by construction.
		MissingWholeFrames int `json:"missing_whole_frames"`
		// MissingShards comes from each assembler (parts of a frame that
		// never arrived; a wholly missing frame does NOT count here).
		MissingShards uint64 `json:"missing_shards"`
		EvictedFrames uint64 `json:"evicted_frames"`
		SetViolations uint64 `json:"entity_set_violations"` // != expected remote set
		RecordsMin    int    `json:"records_min"`
		RecordsMax    int    `json:"records_max"`
		BytesPerFrame int    `json:"bytes_per_frame_exact"` //1186+266 for64 records
		MaxDatagram   int    `json:"max_datagram"`
		BadDatagrams  int    `json:"bad_datagrams_over_mtu"`
	} `json:"frames"`

	TickPercentiles struct {
		P50Us int64  `json:"p50_us"`
		P95Us int64  `json:"p95_us"`
		P99Us int64  `json:"p99_us"`
		MaxUs int64  `json:"max_us"`
		Over  uint64 `json:"over_budget"`
	} `json:"tick_percentiles"`

	Events struct {
		Sent         uint64         `json:"sent"`
		Acked        uint64         `json:"acked"`
		Dropped      uint64         `json:"dropped"`
		Reorders     int            `json:"client_reorders_window"`
		Dups         int            `json:"client_duplicates_window"`
		ControlDrops uint64         `json:"control_drops"`
		ByKind       map[string]int `json:"by_kind_window"`
		Note         string         `json:"note"`
	} `json:"events"`

	Network struct {
		BytesIn  uint64 `json:"bytes_in"`
		BytesOut uint64 `json:"bytes_out"`
		PktsIn   uint64 `json:"packets_in"`
		PktsOut  uint64 `json:"packets_out"`
	} `json:"network"`
	Memory struct {
		HeapInuseBytes uint64 `json:"heap_inuse_bytes"`
		TotalAlloc     uint64 `json:"total_alloc_bytes"`
		NumGC          uint32 `json:"num_gc"`
	} `json:"memory"`
	CPU struct {
		PercentOfOneCore float64 `json:"percent_of_one_core"`
		ProcessCPUSec    float64 `json:"process_cpu_s"`
	} `json:"cpu"`

	SnapshotsSent         uint64  `json:"snapshots_sent"`
	SnapshotPartsSent     uint64  `json:"snapshot_parts_sent"`
	SnapshotFramesSharded uint64  `json:"snapshot_frames_sharded"`
	SnapshotHzPerClient   float64 `json:"snapshot_hz_per_client"`
}

// eventKindName maps the wire event kind to a report label.
func eventKindName(k uint8) string {
	switch k {
	case protocol.EventSpawn:
		return "spawn"
	case protocol.EventDespawn:
		return "despawn"
	case protocol.EventHit:
		return "hit"
	case protocol.EventDeath:
		return "death"
	case protocol.EventKill:
		return "kill"
	default:
		return fmt.Sprintf("0x%02x", k)
	}
}

// TestReplicationIntegrity64 is the M6-1C §4.1 correctness baseline: a
// fixed roster of64 players plus the dummy, all-visible, with the stable
// window opened only after every session is READY and has completed its
// initial sync. For every receiver and every applied frame the entity set
// must be exactly the64 expected remote IDs (63 peers + dummy, self
// excluded); at64 records the frame is two shards (1186+266 bytes — a
// single MsgSnapshot cannot encode it). Missing whole frames and missing
// shards are counted separately; server-sent ticks are derived from the
// documented cadence (tick%2 == entityID%2) and aligned per receiver,
// excluding window-edge in-flight packets.
func TestReplicationIntegrity64(t *testing.T) {
	const (
		clients = 64
		window  = 4 * time.Second
	)
	fx := startZone(t)

	rampStart := time.Now()
	bots := make([]*bot, 0, clients)
	selfID := make(map[*bot]uint16, clients)
	for i := 0; i < clients; i++ {
		name := fmt.Sprintf("Integ%02d", i)
		b, _, _, id := joinAuto(t, fx, fmt.Sprintf("char-integ-%02d", i), name)
		bots = append(bots, b)
		selfID[b] = id
	}
	ramp := time.Since(rampStart)

	// Roster: everything the first receiver sees plus itself = the fixed
	// world (dummy + all players). Settle until every bot completed at
	// least two frames after the last join, then freeze expectations.
	settle := time.Now().Add(3 * time.Second)
	for time.Now().Before(settle) {
		allReady := true
		for _, b := range bots {
			b.mu.Lock()
			ready := b.snapArrivals >= 2
			b.mu.Unlock()
			if !ready {
				allReady = false
				break
			}
		}
		if allReady {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	bots[0].mu.Lock()
	roster := make([]uint16, 0, clients)
	seen := map[uint16]bool{}
	for _, e := range bots[0].lastSnap.Entities {
		if !seen[e.NetID] {
			seen[e.NetID] = true
			roster = append(roster, e.NetID)
		}
	}
	bots[0].mu.Unlock()
	roster = append(roster, selfID[bots[0]])
	if len(roster) != clients+1 { //64 players + dummy
		t.Fatalf("roster = %d entities, want %d (64 players + dummy)", len(roster), clients+1)
	}

	// Open the stable window: per-frame accounting + expected sets.
	eventsStart := make(map[*bot]int, len(bots))
	for _, b := range bots {
		b.mu.Lock()
		eventsStart[b] = len(b.events)
		b.mu.Unlock()
	}
	for _, b := range bots {
		ids := make([]uint16, 0, clients)
		for _, id := range roster {
			if id != selfID[b] {
				ids = append(ids, id)
			}
		}
		b.setExpectIDs(ids)
		b.resetFrameWindow(512)
	}
	repWarm := fx.metrics.Snapshot(16 * time.Millisecond)
	windowStart := time.Now()
	startMem := runtime.MemStats{}
	runtime.ReadMemStats(&startMem)
	cpuStart := processCPUTime()

	// Drive inputs for the window (the real client's cadence) so the world
	// stays live; frame accounting runs in the receive loops.
	var (
		wg      sync.WaitGroup
		batches atomic.Uint64
		failed  atomic.Uint64
	)
	deadline := windowStart.Add(window)
	for i, b := range bots {
		wg.Add(1)
		go func(i int, b *bot) {
			defer wg.Done()
			moveX, moveY := loadMoveFor(i)
			var nextTick, prevTick uint32
			var prevButtons uint16
			for time.Now().Before(deadline) {
				b.mu.Lock()
				var snapTick uint32
				if b.snapArrivals > 0 {
					snapTick = b.lastSnap.ServerTick
				}
				b.mu.Unlock()
				if snapTick == 0 {
					time.Sleep(5 * time.Millisecond)
					continue
				}
				if nextTick == 0 {
					nextTick = snapTick + 8
				}
				if nextTick > snapTick+25 {
					time.Sleep(2 * time.Millisecond)
					continue
				}
				tick := nextTick
				nextTick++
				buttons := uint16(0)
				if int(tick)%150 == i%150 {
					buttons |= protocol.BtnJump
				}
				if int(tick)%120 == i%120 {
					buttons |= protocol.BtnPrimary
				}
				inputs := []protocol.Input{{Tick: tick, MoveX: moveX, MoveY: moveY, Buttons: buttons}}
				if prevTick > 0 && prevTick < tick {
					inputs = append([]protocol.Input{{Tick: prevTick, MoveX: moveX,
						MoveY: moveY, Buttons: prevButtons}}, inputs...)
				}
				if err := b.inputBatch(tick, inputs); err != nil {
					failed.Add(1)
					return
				}
				batches.Add(1)
				prevTick = tick
				prevButtons = buttons
				time.Sleep(16 * time.Millisecond)
			}
		}(i, b)
	}
	wg.Wait()
	wall := time.Since(windowStart)
	cpuUsed := processCPUTime() - cpuStart
	rep1 := fx.metrics.Snapshot(16 * time.Millisecond)
	var endMem runtime.MemStats
	runtime.ReadMemStats(&endMem)
	txStats := fx.wire.Stats()

	if failed.Load() > 0 {
		t.Errorf("failed input batches: %d", failed.Load())
	}

	// --- per-receiver assertions ---
	var (
		frameTotal    int
		missingTotal  int
		recMin        = int(^uint(0) >> 1)
		recMax        int
		bytesExact    int
		badDgrams     int
		maxDgram      int
		missingShards uint64
		evicted       uint64
		setViol       uint64
		clientRework  int
		clientDups    int
		kindCounts    = map[string]int{}
		minFrames     = int(^uint(0) >> 1)
		maxFrames     int
	)
	wantBytes := 1186 + 266 //64 records ->55+9, the §4.1 contract
	for _, b := range bots {
		ticks, recs, bytes, violations, firstBad, maxDgramBot, badDgram, arrivals := b.frameWindow()
		b.mu.Lock()
		missingShards += b.asm.MissingParts
		evicted += b.asm.EvictedFrames
		entity := selfID[b]
		b.mu.Unlock()

		if violations > 0 {
			setViol += violations
			t.Errorf("bot entity: %d frames with wrong entity set (first bad tick %d)", violations, firstBad)
		}
		if len(ticks) == 0 {
			t.Errorf("bot entity: no frames in window (arrivals=%d)", arrivals)
			continue
		}
		frameTotal += len(ticks)
		if len(ticks) < minFrames {
			minFrames = len(ticks)
		}
		if len(ticks) > maxFrames {
			maxFrames = len(ticks)
		}
		// Cadence alignment: the actor sends to session e only at ticks
		// with tick%2 == e%2 (zone/actor.go sendSnapshots).
		for _, tk := range ticks {
			if int(tk)%2 != int(entity)%2 {
				t.Errorf("bot entity %d: completed tick %d violates the per-session cadence", entity, tk)
				break
			}
		}
		// Missing whole frames between first and last completed tick
		// (window edges excluded: in-flight packets at the borders are not
		// counted as loss).
		lo, hi := ticks[0], ticks[len(ticks)-1]
		expected := 0
		for tk := lo; tk <= hi; tk += 2 {
			if int(tk)%2 == int(entity)%2 {
				expected++
			}
		}
		missing := expected - len(ticks)
		if missing < 0 {
			missing = 0
		}
		missingTotal += missing
		if missing > 0 {
			t.Logf("entity %d: %d/%d cadence frames completed (%d missing)", entity, len(ticks), expected, missing)
		}
		for _, r := range recs {
			if r < recMin {
				recMin = r
			}
			if r > recMax {
				recMax = r
			}
			if r != clients { //64 remote IDs per frame
				setViol++
				t.Errorf("entity %d: frame with %d records, want %d", entity, r, clients)
				break
			}
		}
		for _, by := range bytes {
			if by != wantBytes {
				bytesExact++
				t.Errorf("entity %d: frame with %d bytes, want %d (two shards1186+266)", entity, by, wantBytes)
				break
			}
		}
		if maxDgramBot > maxDgram {
			maxDgram = maxDgramBot
		}
		badDgrams += badDgram
		ro, du := b.deliveryStatsFrom(eventsStart[b])
		clientRework += ro
		clientDups += du
		b.mu.Lock()
		for i := eventsStart[b]; i < len(b.events); i++ {
			kindCounts[eventKindName(b.events[i].Kind)]++
		}
		b.mu.Unlock()
	}

	if setViol > 0 || bytesExact > 0 || badDgrams > 0 || missingShards > 0 || evicted > 0 {
		// detailed t.Errorf already emitted above; keep the summary loud.
		t.Errorf("integrity summary: setViol=%d badBytes=%d badDatagrams=%d missingShards=%d evicted=%d",
			setViol, bytesExact, badDgrams, missingShards, evicted)
	}
	if missingTotal > 0 {
		t.Errorf("missing whole frames across receivers: %d (loopback must be lossless)", missingTotal)
	}
	if maxDgram > protocol.MaxDatagram {
		t.Errorf("max datagram %d exceeds MaxDatagram %d", maxDgram, protocol.MaxDatagram)
	}
	// Snapshot cadence over the window (the §4.2 rate report).
	winSnaps := rep1.SnapshotsSent - repWarm.SnapshotsSent
	snapHz := float64(winSnaps) / wall.Seconds() / float64(clients)
	if snapHz < 25 || snapHz > 35 {
		t.Errorf("snapshot rate = %.1f Hz/client, want ~30", snapHz)
	}
	if batches.Load() == 0 {
		t.Error("no input traffic in the window")
	}

	var out integrityReport
	out.Timestamp = time.Now().UTC().Format(time.RFC3339)
	out.Clients = clients
	out.DurationS = wall.Seconds()
	out.Expected = clients
	out.Frames.PerClientMin = minFrames
	out.Frames.PerClientMax = maxFrames
	out.Frames.Total = frameTotal
	out.Frames.MissingWholeFrames = missingTotal
	out.Frames.MissingShards = missingShards
	out.Frames.EvictedFrames = evicted
	out.Frames.SetViolations = setViol
	out.Frames.RecordsMin = recMin
	out.Frames.RecordsMax = recMax
	out.Frames.BytesPerFrame = wantBytes
	out.Frames.MaxDatagram = maxDgram
	out.Frames.BadDatagrams = badDgrams
	out.TickPercentiles.P50Us = rep1.TickP50.Microseconds()
	out.TickPercentiles.P95Us = rep1.TickP95.Microseconds()
	out.TickPercentiles.P99Us = rep1.TickP99.Microseconds()
	out.TickPercentiles.MaxUs = rep1.TickMax.Microseconds()
	out.TickPercentiles.Over = rep1.TicksOverBudget - repWarm.TicksOverBudget
	out.Events.Sent = rep1.EventsSent - repWarm.EventsSent
	out.Events.Acked = rep1.EventsAcked - repWarm.EventsAcked
	out.Events.Dropped = rep1.EventsDropped - repWarm.EventsDropped
	out.Events.ControlDrops = rep1.ControlDrops - repWarm.ControlDrops
	out.Events.Note = "window diffs; client counters cover arrivals since the window opened"
	out.Events.ByKind = kindCounts
	out.Events.Reorders = clientRework
	out.Events.Dups = clientDups
	out.Network.BytesIn = txStats.BytesIn
	out.Network.BytesOut = txStats.BytesOut
	out.Network.PktsIn = txStats.PacketsIn
	out.Network.PktsOut = txStats.PacketsOut
	out.Memory.HeapInuseBytes = endMem.HeapInuse
	out.Memory.TotalAlloc = endMem.TotalAlloc - startMem.TotalAlloc
	out.Memory.NumGC = endMem.NumGC - startMem.NumGC
	out.CPU.PercentOfOneCore = cpuUsed.Seconds() / wall.Seconds() * 100
	out.CPU.ProcessCPUSec = cpuUsed.Seconds()
	out.SnapshotsSent = winSnaps
	out.SnapshotPartsSent = rep1.SnapshotPartsSent
	out.SnapshotFramesSharded = rep1.SnapshotFramesSharded
	out.SnapshotHzPerClient = snapHz

	// Documented cadence source: the actor sends one snapshot every
	// SnapshotIntervalTicks ticks, staggered by the session's entity id.
	if zone.SnapshotIntervalTicks != 2 {
		t.Fatalf("SnapshotIntervalTicks = %d, want 2 (the cadence derivation above)", zone.SnapshotIntervalTicks)
	}
	t.Logf("integrity64: %d clients × %.1fs (ramp %.1fs): frames=%d per-client=%d..%d missing=%d "+
		"shards missing=%d evicted=%d setViol=%d records=%d..%d bytes=%d maxDgram=%d; "+
		"tick p50/p95/p99/max=%d/%d/%d/%d over=%d; ev sent/ack/drop=%d/%d/%d ctlDrop=%d reorders=%d dups=%d kinds=%v; "+
		"snap %.1f Hz, parts=%d sharded=%d, cpu %.0f%%, heap %.1f MB",
		clients, wall.Seconds(), ramp.Seconds(),
		frameTotal, minFrames, maxFrames, missingTotal, missingShards, evicted, setViol,
		recMin, recMax, wantBytes, maxDgram,
		out.TickPercentiles.P50Us, out.TickPercentiles.P95Us, out.TickPercentiles.P99Us,
		out.TickPercentiles.MaxUs, out.TickPercentiles.Over,
		out.Events.Sent, out.Events.Acked, out.Events.Dropped, out.Events.ControlDrops,
		clientRework, clientDups, kindCounts,
		snapHz, out.SnapshotPartsSent, out.SnapshotFramesSharded,
		out.CPU.PercentOfOneCore, float64(out.Memory.HeapInuseBytes)/1e6)

	dir := "../../../test-results/load"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "replication_integrity64.json")
	raw, err := json.MarshalIndent(out, "", "\t")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write report: %v", err)
	}
	t.Logf("integrity report: %s", path)
}
