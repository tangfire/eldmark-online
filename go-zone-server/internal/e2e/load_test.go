package e2e

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tangfire/tickfire/protocol"
)

// Tunable load profile. Defaults are a repeatable mid-size run; longer runs
// (e.g. -load-clients=64 -load-duration=60s) use the same code path.
var (
	loadClients  = flag.Int("load-clients", 32, "concurrent bots in TestZoneLoad")
	loadDuration = flag.Duration("load-duration", 15*time.Second, "measured steady-state window of TestZoneLoad")
	loadWarmup   = flag.Duration("load-warmup", 5*time.Second, "warm-up before the measured window (bots run, counters excluded)")
	loadReport   = flag.String("load-report", "../../../test-results/load/load_report.json",
		"where TestZoneLoad writes its JSON report (empty to skip)")
)

// loadReportPayload is the machine-readable load report (task: environment,
// clients, duration, tick percentiles, CPU, memory, network). Cumulative
// fields cover the whole process; Window fields are diffs over the measured
// window only (warm-up excluded).
type loadReportPayload struct {
	Timestamp   string  `json:"timestamp"`
	GoVersion   string  `json:"go_version"`
	GOMAXPROCS  int     `json:"gomaxprocs"`
	NumCPU      int     `json:"num_cpu"`
	OS          string  `json:"os"`
	Arch        string  `json:"arch"`
	Clients     int     `json:"clients"`
	DurationSec float64 `json:"duration_s"`
	WarmupSec   float64 `json:"warmup_s"`
	RampSec     float64 `json:"ramp_s"`

	Tick struct {
		// Percentiles come from the metrics ring of NON-ZERO samples taken
		// AFTER the warm-up (the ring is reset at window start; up to 1024
		// ticks ≈ 17 s at 60 Hz, so longer windows describe their tail).
		Ticks       uint64 `json:"ticks"`
		P50Us       int64  `json:"p50_us"`
		P95Us       int64  `json:"p95_us"`
		P99Us       int64  `json:"p99_us"`
		MaxUs       int64  `json:"max_us"`
		ZeroSamples uint64 `json:"zero_samples"`
		LagResets   uint64 `json:"lag_resets"`
		OverBudget  uint64 `json:"over_budget"`
	} `json:"tick"`

	// Window deltas: everything below covers ONLY the measured window.
	Window struct {
		Ticks               uint64  `json:"ticks"`
		ZeroSamples         uint64  `json:"zero_samples"`
		OverBudget          uint64  `json:"over_budget"`
		OverBudgetPerMille  float64 `json:"over_budget_per_mille"`
		LagResets           uint64  `json:"lag_resets"`
		SnapshotsSent       uint64  `json:"snapshots_sent"`
		SnapshotHzPerClient float64 `json:"snapshot_hz_per_client"`
		EventsSent          uint64  `json:"events_sent"`
		InputsAccepted      uint64  `json:"inputs_accepted"`
		InputsRejected      uint64  `json:"inputs_rejected"`
		InputOverwrites     uint64  `json:"input_mailbox_overwrites"`
		BatchesSent         uint64  `json:"bot_batches_sent"`
		BatchesPerClientHz  float64 `json:"bot_batches_per_client_hz"`
	} `json:"window"`

	CPU struct {
		WallSec          float64 `json:"wall_s"`
		ProcessCPUSec    float64 `json:"process_cpu_s"`
		PercentOfOneCore float64 `json:"percent_of_one_core"`
	} `json:"cpu"`

	Memory struct {
		HeapAllocBytes  uint64 `json:"heap_alloc_bytes"`
		HeapInuseBytes  uint64 `json:"heap_inuse_bytes"`
		SysBytes        uint64 `json:"sys_bytes"`
		TotalAllocBytes uint64 `json:"total_alloc_bytes"`
		NumGC           uint32 `json:"num_gc"`
	} `json:"memory"`

	Network struct {
		BytesIn    uint64 `json:"bytes_in"`
		BytesOut   uint64 `json:"bytes_out"`
		PacketsIn  uint64 `json:"packets_in"`
		PacketsOut uint64 `json:"packets_out"`
	} `json:"network"`

	Game struct {
		Sessions       int    `json:"sessions"`
		AuthAccepted   uint64 `json:"auth_accepted"`
		SnapshotsSent  uint64 `json:"snapshots_sent"`
		EventsSent     uint64 `json:"events_sent"`
		InputsAccepted uint64 `json:"inputs_accepted"`
		InputsRejected uint64 `json:"inputs_rejected"`
		AttacksStarted uint64 `json:"attacks_started"`
	} `json:"game"`

	Bots struct {
		BatchesSent       uint64 `json:"batches_sent"`
		SnapshotsReceived uint64 `json:"snapshots_received"`
		FailedBatches     uint64 `json:"failed_batches"`
	} `json:"bots"`
}

// loadMoveFor bot i's movement: a fixed pattern per index (forward, backward,
// strafe left, strafe right) so the world is not uniform.
func loadMoveFor(i int) (moveX, moveY int8) {
	switch i % 4 {
	case 0:
		return 0, 127
	case 1:
		return 0, -127
	case 2:
		return -127, 0
	default:
		return 127, 0
	}
}

// TestZoneLoad is the repeatable Go Zone load test: N bots join over real
// UDP, warm up, then continuously send movement/attack input at ~60 Hz (the
// real client's cadence, numbered from a local tick with a lead guard) for
// the measured window while receiving snapshots. It reports tick percentiles,
// window counters (over-budget, lag, input overwrites, snapshot rate), CPU,
// memory and network bytes as JSON. It is never an idle measurement.
func TestZoneLoad(t *testing.T) {
	if *loadClients < 1 || *loadClients > 64 {
		t.Fatalf("-load-clients=%d out of range [1,64] (fixture MaxSessions)", *loadClients)
	}
	fx := startZone(t)

	rampStart := time.Now()
	bots := make([]*bot, 0, *loadClients)
	for i := 0; i < *loadClients; i++ {
		name := fmt.Sprintf("Load%02d", i)
		b, _, _, _ := join(t, fx, fmt.Sprintf("char-load-%02d", i), name)
		bots = append(bots, b)
	}
	ramp := time.Since(rampStart)

	var (
		wg            sync.WaitGroup
		batchesSent   atomic.Uint64
		failedBatches atomic.Uint64
	)
	deadline := time.Now().Add(*loadWarmup + *loadDuration)

	for i, b := range bots {
		wg.Add(1)
		go func(i int, b *bot) {
			defer wg.Done()
			moveX, moveY := loadMoveFor(i)
			var nextTick uint32
			var prevTick uint32
			lastEventAck := uint32(0)
			for time.Now().Before(deadline) {
				b.mu.Lock()
				n := len(b.snapshots)
				var snapTick uint32
				if n > 0 {
					snapTick = b.snapshots[n-1].ServerTick
				}
				var evSeq uint32
				if m := len(b.events); m > 0 {
					evSeq = b.events[m-1].Seq
				}
				b.mu.Unlock()
				// Real clients auto-ack events (GoZoneTransport does); without
				// this the join backlog would retransmit for its full budget.
				if evSeq > lastEventAck {
					if err := b.eventAck(evSeq); err == nil {
						lastEventAck = evSeq
					}
				}
				if snapTick == 0 {
					time.Sleep(5 * time.Millisecond)
					continue
				}
				if nextTick == 0 {
					nextTick = snapTick + 8 // initial lead, like TickSync
				}
				// Lead guard: never run more than 25 ticks ahead of the server
				// (window is lead <= 30); wait for snapshots to catch up.
				if nextTick > snapTick+25 {
					time.Sleep(2 * time.Millisecond)
					continue
				}
				tick := nextTick
				nextTick++
				var buttons uint16
				if int(tick)%150 == i%150 {
					buttons |= protocol.BtnJump
				}
				if int(tick)%120 == i%120 {
					buttons |= protocol.BtnPrimary
				}
				inputs := []protocol.Input{{Tick: tick, MoveX: moveX, MoveY: moveY, Buttons: buttons}}
				if prevTick > 0 && prevTick < tick {
					inputs = append([]protocol.Input{{Tick: prevTick, MoveX: moveX,
						MoveY: moveY, Buttons: buttons}}, inputs...)
				}
				if err := b.inputBatch(tick, inputs); err != nil {
					failedBatches.Add(1)
					return
				}
				batchesSent.Add(1)
				prevTick = tick
				// ~60 Hz: the real client sends one batch per physics tick.
				time.Sleep(16 * time.Millisecond)
			}
		}(i, b)
	}

	// Warm-up: bots run, GC and caches settle; counters are excluded.
	time.Sleep(*loadWarmup)

	// --- measured window baselines ---
	// Percentiles must describe the window only: the ring would otherwise
	// still hold the join/warm-up stalls (that is what made a short run's p99
	// look worse than a longer run's).
	fx.metrics.ResetTickPercentiles()
	startMem := runtime.MemStats{}
	runtime.ReadMemStats(&startMem)
	cpuStart := processCPUTime()
	wallStart := time.Now()
	batchesAtStart := batchesSent.Load()
	rep0 := fx.metrics.Snapshot(16 * time.Millisecond)

	wg.Wait()

	wall := time.Since(wallStart)
	cpuUsed := processCPUTime() - cpuStart
	batchesWindow := batchesSent.Load() - batchesAtStart
	rep1 := fx.metrics.Snapshot(16 * time.Millisecond)
	txStats := fx.wire.Stats()
	var endMem runtime.MemStats
	runtime.ReadMemStats(&endMem)

	var snapsReceived uint64
	for _, b := range bots {
		_, _, n, _ := b.counts()
		snapsReceived += uint64(n)
	}
	windowSec := loadDuration.Seconds()

	// --- assertions: the run must actually have loaded the zone ---
	if rep1.AuthAccepted != uint64(*loadClients) {
		t.Errorf("AuthAccepted = %d, want %d", rep1.AuthAccepted, *loadClients)
	}
	if rep1.Sessions != *loadClients {
		t.Errorf("Sessions = %d, want %d", rep1.Sessions, *loadClients)
	}
	if batchesWindow == 0 || failedBatches.Load() > 0 {
		t.Errorf("input traffic: window=%d failed=%d", batchesWindow, failedBatches.Load())
	}
	if rep1.SnapshotsSent == 0 || snapsReceived == 0 {
		t.Errorf("no snapshot traffic: sent=%d received=%d", rep1.SnapshotsSent, snapsReceived)
	}
	// ~60 batches/s/bot; >= 40/s/bot is a conservative floor.
	if min := float64(*loadClients) * windowSec * 40; float64(batchesWindow) < min {
		t.Errorf("window batches = %d, want at least %.0f", batchesWindow, min)
	}
	if rep1.InputsAccepted == 0 {
		t.Fatal("no inputs accepted")
	}
	// The combat path must participate in the load, not just movement: bots
	// press primary every ~2 s each.
	if fx.world.AttacksStarted == 0 {
		t.Error("no attacks started during the load")
	}
	// Snapshot cadence sanity: the zone sends one snapshot per session every
	// 2 ticks (30 Hz); a big shortfall would mean the test measured a stall.
	snapHz := float64(rep1.SnapshotsSent-rep0.SnapshotsSent) / windowSec / float64(*loadClients)
	if snapHz < 25 || snapHz > 35 {
		t.Errorf("snapshot rate = %.1f Hz/client, want ~30", snapHz)
	}

	// --- report ---
	var out loadReportPayload
	out.Timestamp = time.Now().UTC().Format(time.RFC3339)
	out.GoVersion = runtime.Version()
	out.GOMAXPROCS = runtime.GOMAXPROCS(0)
	out.NumCPU = runtime.NumCPU()
	out.OS = runtime.GOOS
	out.Arch = runtime.GOARCH
	out.Clients = *loadClients
	out.DurationSec = windowSec
	out.WarmupSec = loadWarmup.Seconds()
	out.RampSec = ramp.Seconds()
	out.Tick.Ticks = rep1.Ticks
	out.Tick.P50Us = rep1.TickP50.Microseconds()
	out.Tick.P95Us = rep1.TickP95.Microseconds()
	out.Tick.P99Us = rep1.TickP99.Microseconds()
	out.Tick.MaxUs = rep1.TickMax.Microseconds()
	out.Tick.ZeroSamples = rep1.TickZeroSamples
	out.Tick.LagResets = rep1.LagResets
	out.Tick.OverBudget = rep1.TicksOverBudget
	out.Window.Ticks = rep1.Ticks - rep0.Ticks
	out.Window.ZeroSamples = rep1.TickZeroSamples - rep0.TickZeroSamples
	out.Window.OverBudget = rep1.TicksOverBudget - rep0.TicksOverBudget
	if out.Window.Ticks > 0 {
		out.Window.OverBudgetPerMille = float64(out.Window.OverBudget) / float64(out.Window.Ticks) * 1000
	}
	out.Window.LagResets = rep1.LagResets - rep0.LagResets
	out.Window.SnapshotsSent = rep1.SnapshotsSent - rep0.SnapshotsSent
	out.Window.SnapshotHzPerClient = snapHz
	out.Window.EventsSent = rep1.EventsSent - rep0.EventsSent
	out.Window.InputsAccepted = rep1.InputsAccepted - rep0.InputsAccepted
	out.Window.InputsRejected = rep1.InputsRejected - rep0.InputsRejected
	out.Window.InputOverwrites = rep1.InputMailboxOverwrites - rep0.InputMailboxOverwrites
	out.Window.BatchesSent = batchesWindow
	out.Window.BatchesPerClientHz = float64(batchesWindow) / windowSec / float64(*loadClients)
	out.CPU.WallSec = wall.Seconds()
	out.CPU.ProcessCPUSec = cpuUsed.Seconds()
	if wall > 0 {
		out.CPU.PercentOfOneCore = cpuUsed.Seconds() / wall.Seconds() * 100
	}
	out.Memory.HeapAllocBytes = endMem.HeapAlloc
	out.Memory.HeapInuseBytes = endMem.HeapInuse
	out.Memory.SysBytes = endMem.Sys
	out.Memory.TotalAllocBytes = endMem.TotalAlloc - startMem.TotalAlloc
	out.Memory.NumGC = endMem.NumGC - startMem.NumGC
	out.Network.BytesIn = txStats.BytesIn
	out.Network.BytesOut = txStats.BytesOut
	out.Network.PacketsIn = txStats.PacketsIn
	out.Network.PacketsOut = txStats.PacketsOut
	out.Game.Sessions = rep1.Sessions
	out.Game.AuthAccepted = rep1.AuthAccepted
	out.Game.SnapshotsSent = rep1.SnapshotsSent
	out.Game.EventsSent = rep1.EventsSent
	out.Game.InputsAccepted = rep1.InputsAccepted
	out.Game.InputsRejected = rep1.InputsRejected
	out.Game.AttacksStarted = fx.world.AttacksStarted
	out.Bots.BatchesSent = batchesSent.Load()
	out.Bots.SnapshotsReceived = snapsReceived
	out.Bots.FailedBatches = failedBatches.Load()

	t.Logf("load %d clients × %.0fs window (warmup %.0fs, ramp %.1fs): "+
		"tick p50/p95/p99/max = %d/%d/%d/%d µs (window zero=%d over=%d lag=%d), "+
		"snap %.1f Hz/client, batches %.1f/s/client, cpu %.1f%% of one core (%.1fs), "+
		"heap %.1f MB, net in/out %.1f/%.1f MB (%d/%d pkts)",
		out.Clients, out.DurationSec, out.WarmupSec, out.RampSec,
		out.Tick.P50Us, out.Tick.P95Us, out.Tick.P99Us, out.Tick.MaxUs,
		out.Window.ZeroSamples, out.Window.OverBudget, out.Window.LagResets,
		out.Window.SnapshotHzPerClient, out.Window.BatchesPerClientHz,
		out.CPU.PercentOfOneCore, out.CPU.ProcessCPUSec,
		float64(out.Memory.HeapInuseBytes)/1e6,
		float64(out.Network.BytesIn)/1e6, float64(out.Network.BytesOut)/1e6,
		out.Network.PacketsIn, out.Network.PacketsOut)

	if *loadReport != "" {
		raw, err := json.MarshalIndent(out, "", "\t")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(*loadReport), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(*loadReport, raw, 0o644); err != nil {
			t.Fatalf("write load report: %v", err)
		}
		t.Logf("load report: %s", *loadReport)
	}
}
