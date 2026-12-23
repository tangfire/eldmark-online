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

	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/tickfire/protocol"
)

// Tunable load profile. Defaults are a repeatable mid-size run; longer runs
// (e.g. -load-clients=64 -load-duration=60s) use the same code path.
var (
	loadClients  = flag.Int("load-clients", 32, "concurrent bots in TestZoneLoad")
	loadDuration = flag.Duration("load-duration", 15*time.Second, "measured steady-state window of TestZoneLoad")
	loadWarmup   = flag.Duration("load-warmup", 5*time.Second, "warm-up before the measured window (bots run; its metrics are reported separately)")
	loadReport   = flag.String("load-report", "",
		"where TestZoneLoad writes its JSON report (default by scene, empty to skip)")
	loadScene = flag.String("load-scene", "courtyard",
		"world scenario: courtyard (flat benchmark, default), arena (real VadoArena geometry), npc (4 high-HP Hollow Guards chasing/attacking) or fortress (real arena + Vado fortress garrison)")
)

// loadReportPayload separates the three measurement scopes explicitly:
// tick_percentiles (whole measurement window), window / warmup_phase (counter
// diffs) and *_cumulative (whole process). See TEST_RESULTS.md §m4.3.
type loadReportPayload struct {
	Timestamp   string  `json:"timestamp"`
	GoVersion   string  `json:"go_version"`
	GOMAXPROCS  int     `json:"gomaxprocs"`
	NumCPU      int     `json:"num_cpu"`
	OS          string  `json:"os"`
	Arch        string  `json:"arch"`
	Scene       string  `json:"scene"`
	Clients     int     `json:"clients"`
	DurationSec float64 `json:"duration_s"`
	WarmupSec   float64 `json:"warmup_s"`
	RampSec     float64 `json:"ramp_s"`

	// TickPercentiles cover EVERY non-zero tick duration of the measured
	// window: the ring is pre-sized to the window (SetTickWindow) so no
	// sample is evicted — a default-sized ring would keep only the newest
	// 1024 ticks (~17 s at 60 Hz) and turn a 30 s window into tail-only
	// statistics.
	TickPercentiles struct {
		Method       string `json:"method"`
		RingCapacity int    `json:"ring_capacity"`
		Samples      uint64 `json:"samples"`
		P50Us        int64  `json:"p50_us"`
		P95Us        int64  `json:"p95_us"`
		P99Us        int64  `json:"p99_us"`
		MaxUs        int64  `json:"max_us"`
	} `json:"tick_percentiles"`

	// Window covers the measured window only (rep0 -> rep1 diffs, warm-up
	// excluded). over_budget counts tick durations > the 16.67 ms interval
	// via ObserveTick counter diffs over exactly this window.
	Window struct {
		Sec                 float64 `json:"sec"`
		Ticks               uint64  `json:"ticks"`
		ZeroSamples         uint64  `json:"zero_samples"`
		OverBudget          uint64  `json:"over_budget"`
		OverBudgetPerMille  float64 `json:"over_budget_per_mille"`
		OverBudgetWindow    string  `json:"over_budget_window"`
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

	// WarmupPhase is reported so it is never confused with the window.
	WarmupPhase struct {
		Sec         float64 `json:"sec"`
		Ticks       uint64  `json:"ticks"`
		ZeroSamples uint64  `json:"zero_samples"`
		OverBudget  uint64  `json:"over_budget"`
	} `json:"warmup_phase"`

	// ProcessCumulative: everything since process start (ramp + warm-up +
	// window). Transport/network and game counters below are cumulative too.
	ProcessCumulative struct {
		UptimeSec      float64 `json:"uptime_sec"`
		Ticks          uint64  `json:"ticks"`
		SnapshotsSent  uint64  `json:"snapshots_sent"`
		EventsSent     uint64  `json:"events_sent"`
		InputsAccepted uint64  `json:"inputs_accepted"`
		AuthAccepted   uint64  `json:"auth_accepted"`
	} `json:"process_cumulative"`

	CPU struct {
		WallSec          float64 `json:"wall_s"`
		ProcessCPUSec    float64 `json:"process_cpu_s"`
		PercentOfOneCore float64 `json:"percent_of_one_core"`
		Note             string  `json:"note"`
	} `json:"cpu"`

	Memory struct {
		HeapAllocBytes  uint64 `json:"heap_alloc_bytes"`
		HeapInuseBytes  uint64 `json:"heap_inuse_bytes"`
		SysBytes        uint64 `json:"sys_bytes"`
		TotalAllocBytes uint64 `json:"total_alloc_bytes"`
		NumGC           uint32 `json:"num_gc"`
		Note            string `json:"note"`
	} `json:"memory"`

	Network struct {
		BytesIn    uint64 `json:"bytes_in"`
		BytesOut   uint64 `json:"bytes_out"`
		PacketsIn  uint64 `json:"packets_in"`
		PacketsOut uint64 `json:"packets_out"`
		Note       string `json:"note"`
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

	// Wire separates snapshot frames from sharded datagrams and records the
	// reliable-event ledger plus control-queue shedding — the M6-1C §4.2
	// event ack/retransmit/drop and snapshots_sent-vs-parts evidence.
	Wire struct {
		SnapshotPartsSent     uint64 `json:"snapshot_parts_sent"`
		SnapshotFramesSharded uint64 `json:"snapshot_frames_sharded"`
		EventsAcked           uint64 `json:"events_acked"`
		EventsDropped         uint64 `json:"events_dropped"`
		ControlDrops          uint64 `json:"control_drops"`
		ControlDropsCritical  uint64 `json:"control_drops_critical"`
		Note                  string `json:"note"`
	} `json:"wire"`

	Bots struct {
		BatchesSent            uint64  `json:"batches_sent"`
		SnapshotsReceived      uint64  `json:"snapshots_received"`
		SnapshotsReceivedTotal uint64  `json:"snapshots_received_total"`
		SnapshotDeliveryRatio  float64 `json:"snapshot_delivery_ratio"`
		FailedBatches          uint64  `json:"failed_batches"`
	} `json:"bots"`

	// GameTick is the high-resolution Adapter.Step wall time (monotonicNanos /
	// QueryPerformanceCounter on Windows) reported by /metrics game_tick_*.
	// It is separate from TickFire's TickPercentiles (time.Now, which on
	// Windows quantizes sub-millisecond ticks to zero samples). The adapter
	// ring holds the last 4096 ticks (~68 s), so for these windows it covers
	// ramp+warmup+window (cumulative, not window-only).
	GameTick struct {
		Method      string  `json:"method"`
		Scope       string  `json:"scope"`
		Samples     uint64  `json:"samples"`
		ZeroSamples uint64  `json:"zero_samples"`
		MeanUs      float64 `json:"mean_us"`
		P50Us       float64 `json:"p50_us"`
		P95Us       float64 `json:"p95_us"`
		P99Us       float64 `json:"p99_us"`
		MaxUs       float64 `json:"max_us"`
	} `json:"game_tick"`

	// World are the end-of-window simulation bounds/counters (same process as
	// the bots and the zone actor).
	World struct {
		Entities      int    `json:"entities"`
		Projectiles   int    `json:"projectiles"`
		StatusEffects int    `json:"status_effects"`
		Attacks       uint64 `json:"attacks_started"`
		Hits          uint64 `json:"hits_resolved"`
		Rejected      uint64 `json:"hits_rejected"`
		Deaths        uint64 `json:"deaths"`
		Respawns      uint64 `json:"respawns"`
		NavSearches   uint64 `json:"nav_searches"`
		NavReplans    uint64 `json:"nav_replans"`
		NavStalls     uint64 `json:"nav_stalls"`
	} `json:"world"`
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
// the measured window while receiving snapshots. Percentiles cover the whole
// window; warm-up and process-cumulative metrics are reported separately.
func TestZoneLoad(t *testing.T) {
	if *loadClients < 1 || *loadClients > 64 {
		t.Fatalf("-load-clients=%d out of range [1,64] (fixture MaxSessions)", *loadClients)
	}
	var fx *zoneFixture
	switch *loadScene {
	case "courtyard":
		fx = startZone(t)
	case "arena":
		fx = startZoneArena(t, "vado_gris", nil, 64)
	case "npc":
		fx = startZoneWith(t, func(w *game.World) {
			def := game.HollowGuard()
			def.MaxHealth = 100000 // sustained chase/fight fixture
			def.PerceptionRadius, def.PerceptionConeDeg, def.AwarenessRadius = 60, 360, 60
			def.LeashRadius = 60
			for i := 0; i < 4; i++ {
				pos := game.Vec3{X: 2.2, Z: float64(i-1) * 2.2}
				w.SpawnNpc("Hollow Guard", def, pos, 0, 0)
			}
		})
	case "fortress":
		fx = startZoneWorldSetup(t, "vado_gris", nil, 64, true, func(w *game.World) {
			w.AddFortress(game.VadoFortDefinition(), game.VadoFortressLayout(), 0)
			w.SetRespawnTable(game.VadoRespawnTable())
		})
	default:
		t.Fatalf("-load-scene=%q unknown (courtyard|arena|npc|fortress)", *loadScene)
	}
	reportPath := *loadReport
	if reportPath == "" {
		if *loadScene == "courtyard" {
			reportPath = "../../../test-results/load/load_report.json"
		} else {
			reportPath = "../../../test-results/load/load_report_" + *loadScene + ".json"
		}
	}

	rampStart := time.Now()
	bots := make([]*bot, 0, *loadClients)
	for i := 0; i < *loadClients; i++ {
		name := fmt.Sprintf("Load%02d", i)
		// Auto per-arrival acks from the first packet (real-client
		// behavior): acking only the newest seq left the whole join
		// backlog on the server's retransmit rotation (M6-1C §1.2).
		b, _, _, _ := joinAuto(t, fx, fmt.Sprintf("char-load-%02d", i), name)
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
			var prevButtons uint16
			for time.Now().Before(deadline) {
				b.mu.Lock()
				n := b.snapArrivals
				var snapTick uint32
				if n > 0 {
					snapTick = b.lastSnap.ServerTick
				}
				b.mu.Unlock()
				// Event acks happen in the receive loop (autoAck mode) — the
				// old "ack only the newest seq" logic here is gone: per-event
				// ACK removes exactly one seq, so every earlier arrival stayed
				// unacked and retransmitted (M6-1C §1.2).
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
					// The redundant copy replays the PREVIOUS tick with the
					// buttons actually sent for it — recomputing today's keys
					// would invent jumps/attacks on a tick that never had them.
					inputs = append([]protocol.Input{{Tick: prevTick, MoveX: moveX,
						MoveY: moveY, Buttons: prevButtons}}, inputs...)
				}
				if err := b.inputBatch(tick, inputs); err != nil {
					failedBatches.Add(1)
					return
				}
				batchesSent.Add(1)
				prevTick = tick
				prevButtons = buttons
				// ~60 Hz: the real client sends one batch per physics tick.
				time.Sleep(16 * time.Millisecond)
			}
		}(i, b)
	}

	// Warm-up baseline is taken BEFORE the pause so the warmup_phase diff
	// covers the pause itself (bots run, GC and caches settle).
	repWarm := fx.metrics.Snapshot(16 * time.Millisecond)
	time.Sleep(*loadWarmup)
	countSnaps := func() uint64 {
		var total uint64
		for _, b := range bots {
			_, _, n, _ := b.counts()
			total += uint64(n)
		}
		return total
	}
	snapsAtWindowStart := countSnaps()

	// --- measured window baselines ---
	// Size the percentile ring to the whole window FIRST (clears it), so no
	// window sample can be evicted: capacity = 1.1 x nominal ticks + margin.
	windowSec := loadDuration.Seconds()
	ringCap := int(windowSec*60*1.1) + 64
	fx.metrics.SetTickWindow(ringCap)
	rep0 := fx.metrics.Snapshot(16 * time.Millisecond)
	startMem := runtime.MemStats{}
	runtime.ReadMemStats(&startMem)
	cpuStart := processCPUTime()
	wallStart := time.Now()
	batchesAtStart := batchesSent.Load()

	wg.Wait()

	wall := time.Since(wallStart)
	cpuUsed := processCPUTime() - cpuStart
	batchesWindow := batchesSent.Load() - batchesAtStart
	rep1 := fx.metrics.Snapshot(16 * time.Millisecond)
	txStats := fx.wire.Stats()
	var endMem runtime.MemStats
	runtime.ReadMemStats(&endMem)

	snapsReceivedTotal := countSnaps()
	snapsReceived := snapsReceivedTotal - snapsAtWindowStart

	// Window-scope counter diffs (warm-up excluded by construction).
	winTicks := rep1.Ticks - rep0.Ticks
	winZero := rep1.TickZeroSamples - rep0.TickZeroSamples
	winOver := rep1.TicksOverBudget - rep0.TicksOverBudget
	winLag := rep1.LagResets - rep0.LagResets
	winSnaps := rep1.SnapshotsSent - rep0.SnapshotsSent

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
	// The combat path must participate in the load, not just movement.
	if fx.world.AttacksStarted() == 0 {
		t.Error("no attacks started during the load")
	}
	// Snapshot cadence sanity: one snapshot per session every 2 ticks (30 Hz).
	snapHz := float64(winSnaps) / windowSec / float64(*loadClients)
	if snapHz < 25 || snapHz > 35 {
		t.Errorf("snapshot rate = %.1f Hz/client, want ~30", snapHz)
	}
	// Percentile coverage: with the ring sized to the window, every non-zero
	// window tick must be in the sample set (±2 for ticks straddling the
	// baseline snapshots).
	wantSamples := winTicks - winZero
	if rep1.TickSamples+2 < wantSamples || rep1.TickSamples > wantSamples+2 {
		t.Errorf("percentile samples = %d, want %d (whole window, no eviction)",
			rep1.TickSamples, wantSamples)
	}
	if int(rep1.TickSamples) > ringCap {
		t.Errorf("samples %d exceed ring capacity %d", rep1.TickSamples, ringCap)
	}

	// --- report ---
	var out loadReportPayload
	out.Timestamp = time.Now().UTC().Format(time.RFC3339)
	out.GoVersion = runtime.Version()
	out.GOMAXPROCS = runtime.GOMAXPROCS(0)
	out.NumCPU = runtime.NumCPU()
	out.OS = runtime.GOOS
	out.Arch = runtime.GOARCH
	out.Scene = *loadScene
	out.Clients = *loadClients
	out.DurationSec = windowSec
	out.WarmupSec = loadWarmup.Seconds()
	out.RampSec = ramp.Seconds()

	out.TickPercentiles.Method = "exact sort of all non-zero tick durations observed " +
		"in the measured window (ring pre-sized via SetTickWindow; zero-duration " +
		"ticks excluded and counted in window.zero_samples; index = n*p/100)"
	out.TickPercentiles.RingCapacity = ringCap
	out.TickPercentiles.Samples = rep1.TickSamples
	out.TickPercentiles.P50Us = rep1.TickP50.Microseconds()
	out.TickPercentiles.P95Us = rep1.TickP95.Microseconds()
	out.TickPercentiles.P99Us = rep1.TickP99.Microseconds()
	out.TickPercentiles.MaxUs = rep1.TickMax.Microseconds()

	out.Window.Sec = windowSec
	out.Window.Ticks = winTicks
	out.Window.ZeroSamples = winZero
	out.Window.OverBudget = winOver
	if winTicks > 0 {
		out.Window.OverBudgetPerMille = float64(winOver) / float64(winTicks) * 1000
	}
	out.Window.OverBudgetWindow = "ObserveTick counter diff rep0->rep1 over the measured " +
		"window only (tick duration > 16.67 ms interval); warm-up excluded"
	out.Window.LagResets = winLag
	out.Window.SnapshotsSent = winSnaps
	out.Window.SnapshotHzPerClient = snapHz
	out.Window.EventsSent = rep1.EventsSent - rep0.EventsSent
	out.Window.InputsAccepted = rep1.InputsAccepted - rep0.InputsAccepted
	out.Window.InputsRejected = rep1.InputsRejected - rep0.InputsRejected
	out.Window.InputOverwrites = rep1.InputMailboxOverwrites - rep0.InputMailboxOverwrites
	out.Window.BatchesSent = batchesWindow
	out.Window.BatchesPerClientHz = float64(batchesWindow) / windowSec / float64(*loadClients)

	out.WarmupPhase.Sec = loadWarmup.Seconds()
	out.WarmupPhase.Ticks = rep0.Ticks - repWarm.Ticks
	out.WarmupPhase.ZeroSamples = rep0.TickZeroSamples - repWarm.TickZeroSamples
	out.WarmupPhase.OverBudget = rep0.TicksOverBudget - repWarm.TicksOverBudget

	out.ProcessCumulative.UptimeSec = rep1.Uptime.Seconds()
	out.ProcessCumulative.Ticks = rep1.Ticks
	out.ProcessCumulative.SnapshotsSent = rep1.SnapshotsSent
	out.ProcessCumulative.EventsSent = rep1.EventsSent
	out.ProcessCumulative.InputsAccepted = rep1.InputsAccepted
	out.ProcessCumulative.AuthAccepted = rep1.AuthAccepted

	out.CPU.WallSec = wall.Seconds()
	out.CPU.ProcessCPUSec = cpuUsed.Seconds()
	if wall > 0 {
		out.CPU.PercentOfOneCore = cpuUsed.Seconds() / wall.Seconds() * 100
	}
	out.CPU.Note = "measured over the window only; includes the in-process test bots"
	out.Memory.HeapAllocBytes = endMem.HeapAlloc
	out.Memory.HeapInuseBytes = endMem.HeapInuse
	out.Memory.SysBytes = endMem.Sys
	out.Memory.TotalAllocBytes = endMem.TotalAlloc - startMem.TotalAlloc
	out.Memory.NumGC = endMem.NumGC - startMem.NumGC
	out.Memory.Note = "heap at window end; TotalAlloc/NumGC are window deltas"
	out.Network.BytesIn = txStats.BytesIn
	out.Network.BytesOut = txStats.BytesOut
	out.Network.PacketsIn = txStats.PacketsIn
	out.Network.PacketsOut = txStats.PacketsOut
	out.Network.Note = "cumulative since process start (includes ramp and warm-up)"
	out.Wire.SnapshotPartsSent = rep1.SnapshotPartsSent
	out.Wire.SnapshotFramesSharded = rep1.SnapshotFramesSharded
	out.Wire.EventsAcked = rep1.EventsAcked - rep0.EventsAcked
	out.Wire.EventsDropped = rep1.EventsDropped - rep0.EventsDropped
	out.Wire.ControlDrops = rep1.ControlDrops - rep0.ControlDrops
	out.Wire.ControlDropsCritical = rep1.ControlDropsCritical - rep0.ControlDropsCritical
	out.Wire.Note = "window diffs; snapshot_parts_sent/frames_sharded are cumulative counters (no window baseline)"
	out.Game.Sessions = rep1.Sessions
	out.Game.AuthAccepted = rep1.AuthAccepted
	out.Game.SnapshotsSent = rep1.SnapshotsSent
	out.Game.EventsSent = rep1.EventsSent
	out.Game.InputsAccepted = rep1.InputsAccepted
	out.Game.InputsRejected = rep1.InputsRejected
	out.Game.AttacksStarted = fx.world.AttacksStarted()
	out.Bots.BatchesSent = batchesSent.Load()
	out.Bots.SnapshotsReceived = snapsReceived
	out.Bots.SnapshotsReceivedTotal = snapsReceivedTotal
	if winSnaps > 0 {
		out.Bots.SnapshotDeliveryRatio = float64(snapsReceived) / float64(winSnaps)
	}
	out.Bots.FailedBatches = failedBatches.Load()
	if fx.adapter != nil {
		tt := fx.adapter.TickTiming()
		out.GameTick.Method = "Adapter.Step wall time via monotonicNanos (QPC on Windows)"
		out.GameTick.Scope = "cumulative adapter ring (last 4096 ticks, includes ramp+warmup+window)"
		out.GameTick.Samples = tt.Samples
		out.GameTick.ZeroSamples = tt.ZeroSamples
		out.GameTick.MeanUs = tt.MeanUs
		out.GameTick.P50Us = tt.P50Us
		out.GameTick.P95Us = tt.P95Us
		out.GameTick.P99Us = tt.P99Us
		out.GameTick.MaxUs = tt.MaxUs
	}
	entities := fx.world.Entities()
	out.World.Entities = len(entities)
	out.World.Projectiles = len(fx.world.LiveProjectiles())
	for _, e := range entities {
		out.World.StatusEffects += len(e.Effects)
	}
	out.World.Attacks = fx.world.AttacksStarted()
	out.World.Hits = fx.world.HitsResolved()
	out.World.Rejected = fx.world.HitsRejected()
	out.World.Deaths = fx.world.Deaths()
	out.World.Respawns = fx.world.Respawns()
	out.World.NavSearches = fx.world.NavSearches()
	out.World.NavReplans = fx.world.NavReplans()
	out.World.NavStalls = fx.world.NavStalls()

	t.Logf("high-res game_tick (adapter, cumulative): samples=%d zero=%d mean=%.2f p50=%.2f p95=%.2f p99=%.2f max=%.2f µs",
		out.GameTick.Samples, out.GameTick.ZeroSamples, out.GameTick.MeanUs,
		out.GameTick.P50Us, out.GameTick.P95Us, out.GameTick.P99Us, out.GameTick.MaxUs)
	t.Logf("world: entities=%d projectiles=%d effects=%d attacks=%d hits=%d rejected=%d deaths=%d respawns=%d nav=%d/%d/%d snap_ratio=%.4f",
		out.World.Entities, out.World.Projectiles, out.World.StatusEffects,
		out.World.Attacks, out.World.Hits, out.World.Rejected, out.World.Deaths,
		out.World.Respawns, out.World.NavSearches, out.World.NavReplans, out.World.NavStalls,
		out.Bots.SnapshotDeliveryRatio)

	t.Logf("load %d clients × %.0fs window (warmup %.0fs, ramp %.1fs): "+
		"p50/p95/p99/max = %d/%d/%d/%d µs over %d samples (cap %d); "+
		"window ticks=%d zero=%d over=%d lag=%d; snap %.1f Hz/client, batches %.1f/s/client; "+
		"cpu %.1f%% (%.1fs), heap %.1f MB, net in/out %.1f/%.1f MB (%d/%d pkts); "+
		"parts=%d sharded=%d evAck=%d evDrop=%d ctlDrop=%d",
		out.Clients, out.DurationSec, out.WarmupSec, out.RampSec,
		out.TickPercentiles.P50Us, out.TickPercentiles.P95Us,
		out.TickPercentiles.P99Us, out.TickPercentiles.MaxUs,
		out.TickPercentiles.Samples, out.TickPercentiles.RingCapacity,
		out.Window.Ticks, out.Window.ZeroSamples, out.Window.OverBudget, out.Window.LagResets,
		out.Window.SnapshotHzPerClient, out.Window.BatchesPerClientHz,
		out.CPU.PercentOfOneCore, out.CPU.ProcessCPUSec,
		float64(out.Memory.HeapInuseBytes)/1e6,
		float64(out.Network.BytesIn)/1e6, float64(out.Network.BytesOut)/1e6,
		out.Network.PacketsIn, out.Network.PacketsOut,
		out.Wire.SnapshotPartsSent, out.Wire.SnapshotFramesSharded,
		out.Wire.EventsAcked, out.Wire.EventsDropped, out.Wire.ControlDrops)

	if reportPath != "" {
		raw, err := json.MarshalIndent(out, "", "\t")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(reportPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(reportPath, raw, 0o644); err != nil {
			t.Fatalf("write load report: %v", err)
		}
		t.Logf("load report: %s", reportPath)
	}
}
