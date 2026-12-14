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
	loadDuration = flag.Duration("load-duration", 15*time.Second, "steady-state window of TestZoneLoad")
	loadReport   = flag.String("load-report", "../../../test-results/load/load_report.json",
		"where TestZoneLoad writes its JSON report (empty to skip)")
)

// loadReportPayload is the machine-readable load report (task: environment,
// clients, duration, tick percentiles, CPU, memory, network).
type loadReportPayload struct {
	Timestamp   string  `json:"timestamp"`
	GoVersion   string  `json:"go_version"`
	GOMAXPROCS  int     `json:"gomaxprocs"`
	NumCPU      int     `json:"num_cpu"`
	OS          string  `json:"os"`
	Arch        string  `json:"arch"`
	Clients     int     `json:"clients"`
	DurationSec float64 `json:"duration_s"`
	RampSec     float64 `json:"ramp_s"`

	Tick struct {
		Ticks       uint64 `json:"ticks"`
		P50Us       int64  `json:"p50_us"`
		P95Us       int64  `json:"p95_us"`
		P99Us       int64  `json:"p99_us"`
		MaxUs       int64  `json:"max_us"`
		ZeroSamples uint64 `json:"zero_samples"`
		LagResets   uint64 `json:"lag_resets"`
		OverBudget  uint64 `json:"over_budget"`
	} `json:"tick"`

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
// UDP, then continuously send movement/attack input for the steady-state
// window while receiving snapshots. It reports tick percentiles under load,
// CPU, memory and network bytes as JSON (and in the test log). It is never
// an idle measurement: every bot produces input and snapshot traffic.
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
	deadline := time.Now().Add(*loadDuration)
	startMem := runtime.MemStats{}
	runtime.ReadMemStats(&startMem)
	cpuStart := processCPUTime()
	wallStart := time.Now()

	for i, b := range bots {
		wg.Add(1)
		go func(i int, b *bot) {
			defer wg.Done()
			moveX, moveY := loadMoveFor(i)
			prevTick := uint32(0)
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
				// Inputs numbered with an 8-tick lead, one redundant copy.
				tick := snapTick + 8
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
				// Pace on snapshots (like a real client's send cadence).
				target := n + 1
				for time.Now().Before(deadline) {
					b.mu.Lock()
					c := len(b.snapshots)
					b.mu.Unlock()
					if c >= target {
						break
					}
					time.Sleep(3 * time.Millisecond)
				}
			}
		}(i, b)
	}
	wg.Wait()

	wall := time.Since(wallStart)
	cpuUsed := processCPUTime() - cpuStart
	rep := fx.metrics.Snapshot(16 * time.Millisecond)
	txStats := fx.wire.Stats()
	var endMem runtime.MemStats
	runtime.ReadMemStats(&endMem)

	var snapsReceived uint64
	for _, b := range bots {
		_, _, n, _ := b.counts()
		snapsReceived += uint64(n)
	}

	// --- assertions: the run must actually have loaded the zone ---
	if rep.AuthAccepted != uint64(*loadClients) {
		t.Errorf("AuthAccepted = %d, want %d", rep.AuthAccepted, *loadClients)
	}
	if rep.Sessions != *loadClients {
		t.Errorf("Sessions = %d, want %d", rep.Sessions, *loadClients)
	}
	if batchesSent.Load() == 0 || failedBatches.Load() > 0 {
		t.Errorf("input traffic: sent=%d failed=%d", batchesSent.Load(), failedBatches.Load())
	}
	if rep.SnapshotsSent == 0 || snapsReceived == 0 {
		t.Errorf("no snapshot traffic: sent=%d received=%d", rep.SnapshotsSent, snapsReceived)
	}
	// Conservative lower bound: each bot paces on ~30 Hz snapshots but waits
	// at least one frame per send, so >= 5 batches/s/bot is a floor.
	if min := uint64(*loadClients) * uint64(*loadDuration/time.Second) * 5; batchesSent.Load() < min {
		t.Errorf("batches = %d, want at least %d", batchesSent.Load(), min)
	}
	if rep.InputsAccepted == 0 {
		t.Fatal("no inputs accepted")
	}
	// The combat path must participate in the load, not just movement: bots
	// press primary every ~2 s each.
	if fx.world.AttacksStarted == 0 {
		t.Error("no attacks started during the load window")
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
	out.DurationSec = loadDuration.Seconds()
	out.RampSec = ramp.Seconds()
	out.Tick.Ticks = rep.Ticks
	out.Tick.P50Us = rep.TickP50.Microseconds()
	out.Tick.P95Us = rep.TickP95.Microseconds()
	out.Tick.P99Us = rep.TickP99.Microseconds()
	out.Tick.MaxUs = rep.TickMax.Microseconds()
	out.Tick.ZeroSamples = rep.TickZeroSamples
	out.Tick.LagResets = rep.LagResets
	out.Tick.OverBudget = rep.TicksOverBudget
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
	out.Game.Sessions = rep.Sessions
	out.Game.AuthAccepted = rep.AuthAccepted
	out.Game.SnapshotsSent = rep.SnapshotsSent
	out.Game.EventsSent = rep.EventsSent
	out.Game.InputsAccepted = rep.InputsAccepted
	out.Game.InputsRejected = rep.InputsRejected
	out.Game.AttacksStarted = fx.world.AttacksStarted
	out.Bots.BatchesSent = batchesSent.Load()
	out.Bots.SnapshotsReceived = snapsReceived
	out.Bots.FailedBatches = failedBatches.Load()

	t.Logf("load %d clients × %.0fs (ramp %.1fs): tick p50/p95/p99/max = %d/%d/%d/%d µs (zero=%d), "+
		"cpu %.1f%% of one core (%.1fs), heap %.1f MB, net in/out %.1f/%.1f MB (%d/%d pkts), "+
		"snapshots %d, inputs %d",
		out.Clients, out.DurationSec, out.RampSec,
		out.Tick.P50Us, out.Tick.P95Us, out.Tick.P99Us, out.Tick.MaxUs, out.Tick.ZeroSamples,
		out.CPU.PercentOfOneCore, out.CPU.ProcessCPUSec,
		float64(out.Memory.HeapInuseBytes)/1e6,
		float64(out.Network.BytesIn)/1e6, float64(out.Network.BytesOut)/1e6,
		out.Network.PacketsIn, out.Network.PacketsOut,
		out.Game.SnapshotsSent, out.Game.InputsAccepted)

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
