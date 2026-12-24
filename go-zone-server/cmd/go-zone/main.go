// Command go-zone runs the Eldmark Online Go Dedicated Zone server: a fixed
// 60 Hz authoritative simulation over a custom UDP protocol, with join tickets
// signed by the Nakama control plane.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/auth"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/combatsnap"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/control"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/fortressstore"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/reward"
	"github.com/tangfire/tickfire/testkit/netsim"
	"github.com/tangfire/tickfire/transport"
	"github.com/tangfire/tickfire/zone"
)

// chatReach is the say/zone radius in meters (social.md §2: within30 m
// of the sender,3D, boundary inclusive). The squared comparison in
// /chat_peers uses it.
const chatReach = 30.0

// buildVersion is stamped at build time with
// -ldflags "-X main.buildVersion=<git sha>" (the acceptance script does).
var buildVersion = "dev"

func main() {
	var (
		addr         = flag.String("addr", "127.0.0.1:24700", "UDP listen address")
		zoneID       = flag.String("zone", "vado_gris", "zone id (must match the ticket claim)")
		tickRate     = flag.Int("tickrate", 60, "simulation ticks per second")
		ticketKey    = flag.String("ticket-key", os.Getenv("ZONE_TICKET_KEY"), "HMAC key for join tickets (env ZONE_TICKET_KEY)")
		metrics      = flag.String("metrics", "127.0.0.1:24701", "HTTP metrics listen address (empty to disable)")
		presenceAddr = flag.String("presence-addr", "", "address Nakama dials for /chat_peers (defaults to -metrics; set when the listen address is not routable from Nakama, e.g.0.0.0.0 behind Docker)")
		maxPlayers   = flag.Int("max-players", 32, "maximum concurrent sessions")
		dummy        = flag.Bool("dummy", true, "spawn a training dummy")
		impairRTT    = flag.Duration("impair-rtt", 0, "inject this round-trip delay (e.g. 100ms)")
		impairJit    = flag.Duration("impair-jitter", 0, "uniform jitter added to the one-way delay (e.g. 20ms)")
		impairLoss   = flag.Float64("impair-loss", 0, "drop probability per packet per direction [0,1)")
		impairDup    = flag.Float64("impair-dup", 0, "duplicate probability per packet per direction [0,1)")
		impairSeed   = flag.Int64("impair-seed", 1, "impairment RNG seed")
		partyRewards = flag.Bool("party-rewards", false,
			"settle NPC kills through the party contribution chain (single settlement entry; off keeps the original single-killer path)")
		debugInputs = flag.Bool("debug-inputs", false,
			"log per-tick input/combat state for pressing players (E2E trace, M6-1A §4.2)")
		npc        = flag.Bool("npc", false, "spawn the M5 courtyard bandit (NPC AI slice)")
		npcRespawn = flag.Duration("npc-respawn", 120*time.Second,
			"bandit respawn time (respawn_base_s; the E2E uses a short value)")
		npcPassive = flag.Bool("npc-passive", false,
			"M7-03 acceptance fixture: courtyard bandit neither perceives nor attacks and has 100 HP (default unchanged)")
		npcMaxHealth = flag.Int("npc-max-health", 0,
			"M7-03 acceptance fixture: override courtyard bandit max health (0 = definition default)")
		fortress            = flag.Bool("fortress", false, "enable the M5 fortress slice (capture/gate/garrison)")
		fortGateHealth      = flag.Int("fort-gate-health", 0, "fortress gate health override (0 = definition default 9000)")
		fortCaptureS        = flag.Duration("fort-capture-s", 0, "fortress capture seconds override (0 = default 30)")
		fortGuardRespawn    = flag.Duration("fort-guard-respawn", 0, "garrison guard respawn override (0 = default 180s)")
		fortCaptainRespawn  = flag.Duration("fort-captain-respawn", 0, "fort captain respawn override (0 = default 300s)")
		fortPassiveGarrison = flag.Bool("fort-passive-garrison", false,
			"fortress defenders neither perceive nor attack and carry 100 HP (graphical E2E knob)")
		fortressState = flag.String("fortress-state", "",
			"path of the fortress persistence JSON file (empty = memory only, M6-4 §L)")
		fortressStore = flag.String("fortress-store", "file",
			"fortress persistence backend: file (with -fortress-state), memory, or nakama (versioned Nakama Storage via -nakama-addr)")
		nakamaAddr = flag.String("nakama-addr", "",
			"Nakama HTTP base for combat reward settlement, e.g. 127.0.0.1:8450 (empty = off)")
		nakamaServerKey = flag.String("nakama-server-key", nakamaKeyFromEnv(),
			"Nakama server key for the settle service session")
		statsRefresh = flag.Duration("stats-refresh", 2*time.Second,
			"periodic authoritative combat snapshot refresh for online players (needs -nakama-addr; 0 = fetch on join only)")
		heartbeat = flag.Duration("heartbeat", 2*time.Second,
			"zone_heartbeat interval toward the Nakama registry (0 = off; needs -nakama-addr)")
		publicHost = flag.String("public-host", "",
			"host advertised to clients in heartbeats (default: host part of -addr)")
		npcDebug = flag.Bool("npc-debug", false,
			"publish NPC brain states every tick at /debug/npcs (acceptance harness, M6-3B)")
		runID = flag.String("run-id", os.Getenv("ZONE_RUN_ID"),
			"acceptance run id exported by /status and /metrics (default env ZONE_RUN_ID)")
		joinLoadout = flag.String("join-loadout", "",
			"M7-02 local acceptance fixture (no Nakama): assign joining players sword|bow|mixed weapons")
		acceptanceControl = flag.Bool("acceptance-control", false,
			"M7-02 local load harness: expose POST /debug/window/reset to align tick measurement windows")
		tickDiag = flag.Bool("tick-diag", false,
			"M7-03 acceptance diagnostics: bounded per-tick timeline ring exposed at GET /debug/tick-diag (normal path unchanged when off)")
		tickDiagSlow = flag.Duration("tick-diag-slow", 8*time.Millisecond,
			"M7-03 tick diagnostics: record ticks whose observed span/step/world/send reaches this threshold")
		tickDiagMaxSlow = flag.Int("tick-diag-max-slow", 256,
			"M7-03 tick diagnostics: bounded slow-record ring size")
		loadNpcs = flag.Int("load-npcs", 0,
			"M7-03 sustained NPC load fixture: spawn N aggressive Hollow Guards around the courtyard centre (0 = off; default unchanged)")
		loadNpcHP = flag.Int("load-npc-hp", 4000,
			"M7-03 sustained NPC load fixture: max health of each load NPC")
		loadNpcRespawn = flag.Duration("load-npc-respawn", 4*time.Second,
			"M7-03 sustained NPC load fixture: respawn clock of each load NPC")
		loadNpcRadius = flag.Float64("load-npc-radius", 3.5,
			"M7-03 sustained NPC load fixture: spawn ring radius around the fixture centre")
		loadNpcCenterX = flag.Float64("load-npc-center-x", 0,
			"M7-03 sustained NPC load fixture: ring centre X (default north yard 0)")
		loadNpcCenterZ = flag.Float64("load-npc-center-z", -11,
			"M7-03 sustained NPC load fixture: ring centre Z (default north yard -11)")
		navDiagSlow = flag.Duration("nav-diag-slow", 0,
			"M7-04 navigation slow-search trace threshold (0 = off; e.g. 1ms)")
		navDiagMax = flag.Int("nav-diag-max", 128,
			"M7-04 bounded slow navigation-search ring size")
		eventBatch = flag.Bool("event-batch", false,
			"M7-05: negotiate protocol v4 for v4 clients and batch their events (default false = v3 behavior)")
		eventAckBatch = flag.Bool("event-ack-batch", false,
			"M7-05: with -event-batch, advertise CapEventAckBatch so v4 clients batch acknowledgements")
		sendStats = flag.Bool("send-stats", false,
			"M7-05: collect TickFire per-tick Send call/byte/time accounting (A/B runs enable for both modes)")
		navFailRing = flag.Int("nav-fail-ring", 64,
			"M7-04 bounded /debug/nav-failures ring size (default 64; acceptance may raise)")
	)
	flag.Parse()

	if *ticketKey == "" {
		fmt.Fprintln(os.Stderr, "join ticket key required: pass -ticket-key or env ZONE_TICKET_KEY")
		os.Exit(2)
	}

	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	tx, err := transport.ListenUDP(*addr)
	if err != nil {
		log.Error("listen failed", "addr", *addr, "err", err)
		os.Exit(1)
	}
	var wire transport.Transport = tx
	impairCfg := netsim.Config{RTT: *impairRTT, Jitter: *impairJit, Loss: *impairLoss,
		Dup: *impairDup, Seed: *impairSeed}
	if impairCfg.Enabled() {
		wire = netsim.Wrap(tx, impairCfg)
		log.Info("impairment inyectada", "rtt", impairCfg.RTT.String(),
			"jitter", impairCfg.Jitter.String(),
			"loss", impairCfg.Loss, "dup", impairCfg.Dup, "seed", impairCfg.Seed)
	}

	metricsSet := zone.NewMetrics()
	// Real-map collision exported from the Godot scene (M6-1B): heightfield
	// + shapes instead of the flat courtyard rectangle. Refuse to start on
	// corrupt map data rather than silently falling back.
	arena, err := game.VadoArena()
	if err != nil {
		log.Error("collision geometry", "err", err)
		os.Exit(1)
	}
	world := game.NewWorld(arena)
	if *navFailRing > 0 {
		world.SetNavFailureRingSize(*navFailRing)
	}
	if *navDiagSlow > 0 {
		world.SetNavDiagnostics(int64(navDiagSlow.Nanoseconds()), *navDiagMax)
		log.Info("navigation slow-search diagnostics enabled", "threshold", navDiagSlow.String(), "max_slow", *navDiagMax)
	}
	// Boot-unique instance identity (M6-2C-NIGHT-02 N): kill event ids
	// embed it, so a restarted process can never collide with its own
	// past kills (zone id + process-start milliseconds).
	world.InstanceID = fmt.Sprintf("%s#%d", *zoneID, time.Now().UnixMilli())
	world.InputDebug = *debugInputs
	if *dummy {
		world.SpawnDummy(game.VadoDummyPos(), math.Pi /* faces the -Z spawn side */, 0)
	}
	if *npc {
		def := game.BanditSwordsman()
		def.RespawnTicks = int(npcRespawn.Seconds() * 60)
		if *npcPassive {
			def.PerceptionRadius, def.PerceptionConeDeg, def.AwarenessRadius = 0, 0, 0
			def.FirstAttackMinTicks, def.FirstAttackMaxTicks = 1<<20, 1<<20
			def.AttackGapMinTicks, def.AttackGapMaxTicks = 1<<20, 1<<20
			def.MaxHealth = 100
		}
		if *npcMaxHealth > 0 {
			def.MaxHealth = *npcMaxHealth
		}
		// Corner post facing the courtyard centre; aggro radius16 covers the
		// approach lane without waking during the dummy phase at z=-6.
		world.SpawnNpc("Bandit Swordsman", def,
			game.Vec3{X: -14, Y: 10.2, Z: -14}, -3*math.Pi/4, 0)
	}
	if *loadNpcs > 0 {
		// M7-03 §C acceptance fixture: sustained NPC combat load. Explicitly
		// recorded test configuration; default (0) leaves the world unchanged.
		// Center in the north yard (not VadoDummyPos at z=-6): the central 8x8 m
		// room is a disconnected 60-cell nav component, so a ring around the
		// dummy put two guards outside the main walkable graph.
		center := game.Vec3{X: *loadNpcCenterX, Y: 10.2, Z: *loadNpcCenterZ}
		radius := *loadNpcRadius
		if radius <= 0 {
			radius = 3.5
		}
		def := game.HollowGuard()
		def.MaxHealth = *loadNpcHP
		if def.MaxHealth <= 0 {
			def.MaxHealth = 4000
		}
		def.PerceptionRadius, def.PerceptionConeDeg, def.AwarenessRadius = 60, 360, 60
		def.LeashRadius = 60
		def.RespawnTicks = int(loadNpcRespawn.Seconds() * 60)
		if def.RespawnTicks < 60 {
			def.RespawnTicks = 60
		}
		for i := 0; i < *loadNpcs; i++ {
			angle := 2 * math.Pi * float64(i) / float64(*loadNpcs)
			pos := center.Add(game.Vec3{X: math.Cos(angle) * radius, Z: math.Sin(angle) * radius})
			world.SpawnNpc("Hollow Guard", def, pos, angle+math.Pi, 0)
		}
		log.Info("acceptance NPC load fixture enabled", "count", *loadNpcs, "hp", def.MaxHealth,
			"respawn", loadNpcRespawn.String(), "radius", radius,
			"center_x", center.X, "center_z", center.Z)
	}
	var fortressPersistence *game.FortressPersistence
	if *fortress {
		def := game.VadoFortDefinition()
		if *fortGateHealth > 0 {
			def.GateHealth = *fortGateHealth
		}
		if *fortCaptureS > 0 {
			def.CaptureSeconds = fortCaptureS.Seconds()
		}
		if *fortGuardRespawn > 0 {
			def.GuardRespawnSec = fortGuardRespawn.Seconds()
		}
		if *fortCaptainRespawn > 0 {
			def.CaptainRespawnSec = fortCaptainRespawn.Seconds()
		}
		def.PassiveDefenders = *fortPassiveGarrison
		world.AddFortress(def, game.VadoFortressLayout(), 0)
		world.SetRespawnTable(game.VadoRespawnTable())
		var store game.FortressStore
		var backend string
		switch *fortressStore {
		case "nakama":
			if *nakamaAddr == "" {
				log.Error("fortress-store=nakama needs -nakama-addr (persistence disabled)")
			} else {
				store = fortressstore.NewNakamaStore("http://"+*nakamaAddr,
					*nakamaServerKey, []byte(*ticketKey), *zoneID, log)
				backend = "nakama:" + *nakamaAddr
			}
		case "memory":
			store = game.NewMemoryFortressStore()
			backend = "memory"
		default: // file
			if *fortressState != "" {
				store = game.NewFileFortressStore(*fortressState)
				backend = "file:" + *fortressState
			}
		}
		if store != nil {
			persistence := game.NewFortressPersistence(world, store, nil)
			if err := persistence.Load(0); err != nil {
				log.Error("fortress persistence load failed (writes blocked until reload)", "backend", backend, "err", err)
			}
			fortressPersistence = persistence
			world.SetFortressPersistence(persistence)
			defer func() {
				if err := persistence.Flush(world.Tick); err != nil {
					log.Error("fortress persistence flush failed", "backend", backend, "err", err)
				}
				if err := persistence.Close(); err != nil {
					log.Error("fortress persistence close failed", "backend", backend, "err", err)
				}
			}()
			log.Info("fortress persistence enabled", "backend", backend)
		}
		log.Info("fortress slice enabled", "id", def.ID, "gate", def.GateHealth,
			"capture_s", def.CaptureSeconds)
	}
	adapter := game.NewAdapter(world, game.VadoSpawns())
	var tickDiagRec *game.TickDiagnostics
	if *tickDiag {
		tickDiagRec = game.NewTickDiagnostics(*tickDiagMaxSlow, int64(*tickDiagSlow))
		world.SetTickDiagnostics(tickDiagRec)
		adapter.SetTickDiagnostics(tickDiagRec)
		wire = &diagTransport{inner: wire, diag: tickDiagRec}
		log.Info("tick diagnostics enabled (acceptance mode)", "slow", tickDiagSlow.String(),
			"max_slow", *tickDiagMaxSlow)
	}
	if *npcDebug {
		adapter.SetNpcDebug(true)
	}

	// M5-3 combat rewards: an NPC kill by a player enqueues an HMAC-signed
	// grant; the settler worker posts it to Nakama's settle_combat (never
	// on the tick goroutine).
	// Declared before the sink closure: the party path reads the roster
	// snapshot the heartbeat response syncs (assigned further down).
	// M7-02 local acceptance fixture: without Nakama (Docker blocked) the
	// standalone load harness can still exercise melee and bow/projectile/
	// status paths through the same authoritative snapshot application as
	// production. Never active unless -join-loadout is explicitly set.
	if *nakamaAddr == "" && *joinLoadout != "" {
		mode := *joinLoadout
		if mode != "sword" && mode != "bow" && mode != "mixed" {
			log.Error("join-loadout must be sword, bow or mixed", "value", mode)
			os.Exit(2)
		}
		joinSeq := 0
		adapter.SetCombatSnapshotHook(func(t game.CombatSnapshotTarget) {
			weapon := uint16(0)
			switch mode {
			case "sword":
				weapon = game.WeaponIDSwordShield
			case "bow":
				weapon = game.WeaponIDBow
			case "mixed":
				if joinSeq%2 == 1 {
					weapon = game.WeaponIDBow
				} else {
					weapon = game.WeaponIDSwordShield
				}
				joinSeq++
			}
			adapter.QueueCombatSnapshot(t.NetID, game.CombatSnapshot{
				PrimaryWeapon: int(weapon), Consumables: [2]int{3, 2},
				Stats: game.DefaultCombatStats(), Version: 0,
			})
		})
		log.Info("acceptance join loadout fixture enabled", "mode", mode)
	}

	var reporter *control.Reporter
	if *nakamaAddr != "" {
		settler := reward.NewSettler("http://"+*nakamaAddr, *nakamaServerKey,
			[]byte(*ticketKey), *zoneID, log)
		settler.Start()
		// Exactly ONE settlement entry (M6-2C-NIGHT-02 N): the original
		// single-killer path (default, unchanged) or the party contribution
		// chain — never both, so nothing is ever paid twice.
		rosters := func() [][]string {
			if reporter == nil {
				return nil
			}
			return control.RosterParties(reporter.Rosters())
		}
		world.InstallKillRewardSink(settler, *zoneID, *partyRewards, rosters, log)
		world.SetFortCaptureSink(func(fortID string, capturerIDs []uint16, tick uint32) {
			subjects := make([]reward.EventSubject, 0, len(capturerIDs))
			for _, id := range capturerIDs {
				if e := world.Entity(id); e != nil && e.UserID != "" {
					subjects = append(subjects, reward.EventSubject{
						UserID: e.UserID, CharacterID: e.CharacterID,
					})
				}
			}
			if len(subjects) == 0 {
				return
			}
			settler.SubmitGameplay(reward.GameplayEvent{
				EventID:      fmt.Sprintf("capture:%s:%d:%s", *zoneID, tick, fortID),
				Type:         "fort_capture",
				Target:       fortID,
				Participants: subjects,
			})
		})
		log.Info("combat reward settlement enabled", "nakama", *nakamaAddr)
		defer settler.Stop()
	}
	// M6-4 §E: authoritative combat snapshot fetch (HTTP + token on its own
	// bounded worker, never in Step). Join enqueues a fetch; the optional
	// periodic refresh picks up level-ups and legal equipment changes.
	if *nakamaAddr != "" {
		fetcher := combatsnap.NewFetcher("http://"+*nakamaAddr, *nakamaServerKey, []byte(*ticketKey), log)
		fetcher.Every = *statsRefresh
		fetcher.Targets = func() []combatsnap.Target {
			gameTargets := adapter.CombatSnapshotTargets()
			out := make([]combatsnap.Target, 0, len(gameTargets))
			for _, t := range gameTargets {
				out = append(out, combatsnap.Target{
					NetID: t.NetID, UserID: t.UserID,
					CharacterID: t.CharacterID, CharRef: t.CharRef,
				})
			}
			return out
		}
		fetcher.OnSnapshot = func(t combatsnap.Target, snap combatsnap.Snapshot) {
			adapter.QueueCombatSnapshot(t.NetID, game.CombatSnapshot{
				UserID: snap.UserID, CharacterID: snap.CharacterID, CharRef: snap.CharRef,
				Version: snap.Revision, PrimaryWeapon: snap.PrimaryWeapon, AltWeapon: snap.AltWeapon,
				Consumables: snap.Consumables,
				Stats: game.CombatStats{
					PhysicalArmor: snap.Stats.PhysicalArmor, ElementalArmor: snap.Stats.ElementalArmor,
					Resistances: snap.Stats.Resistances, DamageScale: snap.Stats.DamageScale,
					Level: snap.Stats.Level,
				},
			})
		}
		adapter.SetCombatSnapshotHook(func(t game.CombatSnapshotTarget) {
			fetcher.Request(combatsnap.Target{
				NetID: t.NetID, UserID: t.UserID,
				CharacterID: t.CharacterID, CharRef: t.CharRef,
			})
		})
		consumer := combatsnap.NewConsumer("http://"+*nakamaAddr, *nakamaServerKey, []byte(*ticketKey), log)
		consumer.OnResult = func(res combatsnap.ConsumeResult) {
			adapter.QueueConsumeResultRevision(res.EventID, res.Accepted, res.Duplicate, res.Revision)
		}
		world.SetConsumeSink(func(ev game.ConsumeEvent) {
			consumer.Request(combatsnap.ConsumeRequest{
				EventID: ev.EventID, UserID: ev.UserID, CharacterID: ev.CharacterID,
				ItemDefID: ev.ItemDefID, Count: 1,
			})
		})
		consumer.Start()
		defer consumer.Stop()
		fetcher.Start()
		defer fetcher.Stop()
		log.Info("authoritative combat snapshot fetch enabled", "nakama", *nakamaAddr,
			"refresh", statsRefresh.String())
	}

	var actorGame zone.Game = adapter
	if tickDiagRec != nil {
		actorGame = &diagGame{inner: adapter, diag: tickDiagRec}
	}
	actor := zone.NewActor(zone.Config{
		ZoneID:               *zoneID,
		TickRate:             *tickRate,
		MaxSessions:          *maxPlayers,
		Verifier:             auth.NewVerifier([]byte(*ticketKey), *zoneID),
		Metrics:              metricsSet,
		Logger:               log,
		EventBatchEnabled:    *eventBatch,
		EventAckBatchEnabled: *eventAckBatch,
		CollectSendStats:     *sendStats,
		RunID:                *runID,
	}, actorGame, wire)

	// M6-1 control plane: register/refresh this instance in Nakama's zone
	// registry (status, capacity, endpoint) so join_zone can allocate to it.
	advertiseHost := *publicHost
	if advertiseHost == "" {
		advertiseHost = hostFromAddr(*addr)
	}
	_, advertisePort, _ := net.SplitHostPort(*addr)
	advPort, _ := strconv.Atoi(advertisePort)
	if *nakamaAddr != "" && *heartbeat > 0 {
		reporter = control.New(*nakamaAddr, *nakamaServerKey, []byte(*ticketKey),
			*zoneID, advertiseHost, advPort, auth.ProtocolVersion, *maxPlayers,
			*heartbeat, func() control.Status {
				rep := metricsSet.Snapshot(time.Second / time.Duration(*tickRate))
				return control.Status{
					Sessions: rep.Sessions,
					Tick:     actor.CurrentTick(),
					Draining: actor.Draining(),
				}
			}, log)
		reporter.Start()
		defer reporter.Stop()
		log.Info("zone heartbeat enabled", "zone", *zoneID, "endpoint",
			fmt.Sprintf("%s:%d", advertiseHost, advPort), "interval", *heartbeat)
		// Chat presence (M6-2B §5.1): the roster rides the heartbeat
		// cadence from the adapter's snapshot; READY/LEAVE wake it.
		if *metrics != "" {
			queryAddr := *presenceAddr
			if queryAddr == "" {
				queryAddr = *metrics
			}
			reporter.ConfigurePresence(queryAddr, adapter.CharRefs)
			adapter.SetPresenceHook(func(charRef string, joined bool) {
				reporter.Notify()
			})
			log.Info("chat presence enabled", "query", queryAddr)
		}
	}

	stop := make(chan struct{})
	go zone.ReadLoop(wire, actor, stop)
	go actor.Run(stop)

	if *metrics != "" {
		mux := http.NewServeMux()
		mux.HandleFunc("/chat_peers", func(w http.ResponseWriter, r *http.Request) {
			// M6-2B §5.3: reads ONLY the published tick snapshot — never
			// the world — so the tick loop never waits on this handler.
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			var req struct {
				Sender  string `json:"sender_ref"`
				Channel int    `json:"channel"`
				TS      int64  `json:"ts"`
				Sig     string `json:"sig"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			if !control.VerifyChatPeers(req.Sender, req.Channel, req.TS, req.Sig, []byte(*ticketKey)) {
				http.Error(w, "bad signature", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			snap := adapter.ChatSnapshot()
			if snap == nil {
				// Nothing published yet (no tick ran): retryable, never a
				// stale list.
				fmt.Fprint(w, `{"tick":0,"sender_found":false,"peers":[]}`)
				return
			}
			var sender *game.ChatPlayer
			for i := range snap.Players {
				if snap.Players[i].CharRef == req.Sender {
					sender = &snap.Players[i]
					break
				}
			}
			if sender == nil {
				// In-world per the presence table but not in the snapshot:
				// a transition instant — retryable, no stale expansion.
				fmt.Fprintf(w, `{"tick":%d,"sender_found":false,"peers":[]}`, snap.Tick)
				return
			}
			// Same realm always; channel0 (say) adds the30 m 3D rule,
			// channel1 (zone) is the whole instance (the sender is
			// excluded — chat_send echoes it). The pure filter lives in
			// the game package so the exact boundary has fixed-coordinate
			// unit tests (M6-2B §3).
			peers := game.ChatRecipients(snap, sender.CharRef, req.Channel, chatReach)
			sort.Strings(peers)
			out, _ := json.Marshal(struct {
				Tick        uint32   `json:"tick"`
				SenderFound bool     `json:"sender_found"`
				Peers       []string `json:"peers"`
			}{snap.Tick, true, peers})
			w.Write(out)
		})
		// M6-2C-NIGHT-02 M: the party status samples — reads ONLY the
		// published tick snapshot (like /chat_peers), so the tick loop
		// never waits on this handler. Authenticated with the shared
		// ticket key under its own signed intent (partystatus|ts).
		mux.HandleFunc("/party_status", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			var req struct {
				TS  int64  `json:"ts"`
				Sig string `json:"sig"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			if !control.VerifyPartystatus(req.TS, req.Sig, []byte(*ticketKey)) {
				http.Error(w, "bad signature", http.StatusForbidden)
				return
			}
			gen := uint64(0)
			if reporter != nil {
				gen = reporter.InstanceGen() // stamped once per process
			}
			w.Header().Set("Content-Type", "application/json")
			out, _ := json.Marshal(struct {
				ZoneID  string              `json:"zone_id"`
				Gen     uint64              `json:"gen"`
				TS      int64               `json:"ts"`
				Samples []game.MemberSample `json:"samples"`
			}{ZoneID: *zoneID, Gen: gen, TS: req.TS, Samples: adapter.StatusSamples()})
			w.Write(out)
		})
		mux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
			live := metricsSet.Snapshot(time.Second / time.Duration(*tickRate))
			rep := live
			snap, hasSnap := metricsSet.ConsistentSnapshot()
			if hasSnap {
				// Event/ACK/input/pending counters come from one completed
				// tick boundary; timing percentiles remain live summaries.
				rep = snap.Report
				rep.Uptime = live.Uptime
				rep.TickSamples = live.TickSamples
				rep.TickP50, rep.TickP95, rep.TickP99, rep.TickMax = live.TickP50, live.TickP95, live.TickP99, live.TickMax
				rep.LegacyTickP50, rep.LegacyTickP95, rep.LegacyTickP99, rep.LegacyTickMax =
					live.LegacyTickP50, live.LegacyTickP95, live.LegacyTickP99, live.LegacyTickMax
			}
			// Identity meta lines (Prometheus comment syntax): the final
			// scrape can be matched to the run, zone, build and process.
			fmt.Fprintf(w, "# zone_id %s\n", *zoneID)
			fmt.Fprintf(w, "# run_id %s\n", *runID)
			if hasSnap {
				fmt.Fprintf(w, "# snapshot_tick %d\n", snap.Tick)
				fmt.Fprintf(w, "# measurement_boundary %s\n", snap.Boundary)
			}
			fmt.Fprintf(w, "# tick_clock_source %s\n", rep.TickClockSource)
			fmt.Fprintf(w, "# instance_id %s\n", world.InstanceID)
			fmt.Fprintf(w, "# version %s\n", buildVersion)
			fmt.Fprintf(w, "game_zone_info 1\n")
			fmt.Fprintf(w, "tickfire_zone_ticks %d\n", rep.Ticks)
			fmt.Fprintf(w, "tickfire_zone_tick_p50_us %d\n", rep.TickP50.Microseconds())
			fmt.Fprintf(w, "tickfire_zone_tick_p95_us %d\n", rep.TickP95.Microseconds())
			fmt.Fprintf(w, "tickfire_zone_tick_p99_us %d\n", rep.TickP99.Microseconds())
			fmt.Fprintf(w, "tickfire_zone_tick_max_us %d\n", rep.TickMax.Microseconds())
			fmt.Fprintf(w, "tickfire_zone_tick_zero_samples %d\n", rep.TickZeroSamples)
			fmt.Fprintf(w, "tickfire_zone_tick_nonzero_samples %d\n", rep.Ticks-rep.TickZeroSamples)
			fmt.Fprintf(w, "tickfire_zone_legacy_tick_ticks %d\n", rep.LegacyTicks)
			fmt.Fprintf(w, "tickfire_zone_legacy_tick_zero_samples %d\n", rep.LegacyTickZeroSamples)
			fmt.Fprintf(w, "tickfire_zone_legacy_tick_over_budget %d\n", rep.LegacyTicksOverBudget)
			if zone.TickClockHighRes() {
				fmt.Fprintf(w, "tickfire_zone_tick_clock_highres 1\n")
			} else {
				fmt.Fprintf(w, "tickfire_zone_tick_clock_highres 0\n")
			}
			fmt.Fprintf(w, "tickfire_zone_snapshot_valid %d\n", boolInt(hasSnap))
			snapTick := uint64(0)
			if hasSnap {
				snapTick = snap.Tick
			}
			fmt.Fprintf(w, "tickfire_zone_snapshot_tick %d\n", snapTick)
			fmt.Fprintf(w, "tickfire_zone_tick_lag_resets %d\n", rep.LagResets)
			fmt.Fprintf(w, "tickfire_zone_tick_over_budget %d\n", rep.TicksOverBudget)
			fmt.Fprintf(w, "tickfire_zone_sessions %d\n", rep.Sessions)
			fmt.Fprintf(w, "tickfire_zone_snapshots_sent %d\n", rep.SnapshotsSent)
			fmt.Fprintf(w, "tickfire_zone_events_sent %d\n", rep.EventsSent)
			fmt.Fprintf(w, "tickfire_zone_events_dropped %d\n", rep.EventsDropped)
			fmt.Fprintf(w, "tickfire_zone_events_acked %d\n", rep.EventsAcked)
			fmt.Fprintf(w, "tickfire_zone_inputs_accepted %d\n", rep.InputsAccepted)
			fmt.Fprintf(w, "tickfire_zone_inputs_rejected %d\n", rep.InputsRejected)
			fmt.Fprintf(w, "tickfire_zone_input_mailbox_overwrites %d\n", rep.InputMailboxOverwrites)
			fmt.Fprintf(w, "tickfire_zone_auth_accepted %d\n", rep.AuthAccepted)
			fmt.Fprintf(w, "tickfire_zone_auth_rejected %d\n", rep.AuthRejected)
			fmt.Fprintf(w, "tickfire_zone_auth_rate_limited %d\n", rep.AuthRateLimited)
			fmt.Fprintf(w, "tickfire_zone_bad_datagrams %d\n", rep.BadDatagrams)
			fmt.Fprintf(w, "tickfire_zone_unknown_session %d\n", rep.UnknownSession)
			fmt.Fprintf(w, "tickfire_zone_control_drops %d\n", rep.ControlDrops)
			fmt.Fprintf(w, "tickfire_zone_control_drops_critical %d\n", rep.ControlDropsCritical)
			// M7-05 batch/ACK observation (TickFire experiment v4).
			fmt.Fprintf(w, "tickfire_zone_events_produced %d\n", rep.EventsProduced)
			fmt.Fprintf(w, "tickfire_zone_events_enqueued %d\n", rep.EventsEnqueued)
			fmt.Fprintf(w, "tickfire_zone_events_first_sent %d\n", rep.EventsFirstSent)
			fmt.Fprintf(w, "tickfire_zone_events_retransmit_sent %d\n", rep.EventsRetransmitSent)
			fmt.Fprintf(w, "tickfire_zone_event_single_datagrams %d\n", rep.EventSingleDatagrams)
			fmt.Fprintf(w, "tickfire_zone_event_batch_datagrams %d\n", rep.EventBatchDatagrams)
			fmt.Fprintf(w, "tickfire_zone_event_batch_events %d\n", rep.EventBatchEvents)
			fmt.Fprintf(w, "tickfire_zone_event_first_bytes %d\n", rep.EventFirstBytes)
			fmt.Fprintf(w, "tickfire_zone_event_retransmit_bytes %d\n", rep.EventRetransmitBytes)
			fmt.Fprintf(w, "tickfire_zone_event_batch_bytes %d\n", rep.EventBatchBytes)
			fmt.Fprintf(w, "tickfire_zone_event_oversize_single %d\n", rep.EventOversizeSingle)
			fmt.Fprintf(w, "tickfire_zone_event_batch_encode_errors %d\n", rep.EventBatchEncodeErrors)
			fmt.Fprintf(w, "tickfire_zone_events_queue_rejected %d\n", rep.EventsQueueRejected)
			fmt.Fprintf(w, "tickfire_zone_events_removed_on_close %d\n", rep.EventsRemovedOnClose)
			fmt.Fprintf(w, "tickfire_zone_kick_overflow %d\n", rep.KickOverflow)
			fmt.Fprintf(w, "tickfire_zone_inputs_seen %d\n", rep.InputsSeen)
			fmt.Fprintf(w, "tickfire_zone_inputs_duplicate %d\n", rep.InputsDuplicate)
			fmt.Fprintf(w, "tickfire_zone_inputs_late %d\n", rep.InputsLate)
			fmt.Fprintf(w, "tickfire_zone_inputs_too_early %d\n", rep.InputsTooEarly)
			fmt.Fprintf(w, "tickfire_zone_inputs_replaced_tick %d\n", rep.InputsReplacedTick)
			fmt.Fprintf(w, "tickfire_zone_inputs_rate_limited %d\n", rep.InputsRateLimited)
			fmt.Fprintf(w, "tickfire_zone_inputs_rate_limited_batches %d\n", rep.InputsRateLimitedBatch)
			fmt.Fprintf(w, "tickfire_zone_inputs_partial_batches %d\n", rep.InputsPartialBatches)
			fmt.Fprintf(w, "tickfire_zone_inputs_full_batches %d\n", rep.InputsFullBatches)
			fmt.Fprintf(w, "tickfire_zone_inputs_rejected_batches %d\n", rep.InputsRejectedBatches)
			fmt.Fprintf(w, "tickfire_zone_inputs_zero_accepted_duplicate_batches %d\n", rep.InputsZeroAcceptedDupBatches)
			fmt.Fprintf(w, "tickfire_zone_input_mailbox_overwritten_items %d\n", rep.InputsMailboxItems)
			fmt.Fprintf(w, "tickfire_zone_inputs_action_accepted %d\n", rep.InputsActionAccepted)
			fmt.Fprintf(w, "tickfire_zone_inputs_action_duplicate %d\n", rep.InputsActionDuplicate)
			fmt.Fprintf(w, "tickfire_zone_inputs_action_rejected %d\n", rep.InputsActionRejected)
			fmt.Fprintf(w, "tickfire_zone_input_ticks_real_applied %d\n", rep.InputTicksRealApplied)
			fmt.Fprintf(w, "tickfire_zone_input_ticks_substituted %d\n", rep.InputTicksSubstituted)
			fmt.Fprintf(w, "tickfire_zone_auth_duplicate_welcome %d\n", rep.AuthDuplicateWelcome)
			fmt.Fprintf(w, "tickfire_zone_event_ack_datagrams %d\n", rep.EventAckDatagrams)
			fmt.Fprintf(w, "tickfire_zone_event_ack_batch_datagrams %d\n", rep.EventAckBatchDatagrams)
			fmt.Fprintf(w, "tickfire_zone_event_ack_items %d\n", rep.EventAckItems)
			fmt.Fprintf(w, "tickfire_zone_event_ack_unknown %d\n", rep.EventAckUnknown)
			fmt.Fprintf(w, "tickfire_zone_event_ack_batches_throttled %d\n", rep.EventAckBatchesThrottled)
			fmt.Fprintf(w, "tickfire_zone_event_ack_wait_count %d\n", rep.EventAckWaitCount)
			fmt.Fprintf(w, "tickfire_zone_event_ack_wait_sum_ns %d\n", rep.EventAckWaitSumNs)
			fmt.Fprintf(w, "tickfire_zone_event_ack_wait_max_ns %d\n", rep.EventAckWaitMaxNs)
			fmt.Fprintf(w, "tickfire_zone_event_ack_proc_count %d\n", rep.EventAckProcCount)
			fmt.Fprintf(w, "tickfire_zone_event_ack_proc_sum_ns %d\n", rep.EventAckProcSumNs)
			fmt.Fprintf(w, "tickfire_zone_event_ack_proc_max_ns %d\n", rep.EventAckProcMaxNs)
			fmt.Fprintf(w, "tickfire_zone_control_wait_count %d\n", rep.ControlWaitCount)
			fmt.Fprintf(w, "tickfire_zone_control_wait_sum_ns %d\n", rep.ControlWaitSumNs)
			fmt.Fprintf(w, "tickfire_zone_control_wait_max_ns %d\n", rep.ControlWaitMaxNs)
			dropKindNames := [6]string{"auth", "ready", "leave", "event_ack", "other", "event_ack_batch"}
			for i, name := range dropKindNames {
				fmt.Fprintf(w, "tickfire_zone_control_drops_kind_%s %d\n", name, rep.ControlDropsByKind[i])
			}
			fmt.Fprintf(w, "tickfire_zone_control_queue_high_water %d\n", rep.ControlQueueHighWater)
			fmt.Fprintf(w, "tickfire_zone_critical_queue_high_water %d\n", rep.CriticalQueueHighWater)
			fmt.Fprintf(w, "tickfire_zone_pending_events %d\n", rep.PendingEvents)
			fmt.Fprintf(w, "tickfire_zone_pending_events_high_water %d\n", rep.PendingEventsHighWater)
			fmt.Fprintf(w, "tickfire_zone_pending_events_max_per_session %d\n", rep.PendingMaxPerSession)
			fmt.Fprintf(w, "tickfire_zone_event_batch_size_1 %d\n", rep.EventBatchSizeBuckets[0])
			fmt.Fprintf(w, "tickfire_zone_event_batch_size_2_4 %d\n", rep.EventBatchSizeBuckets[1])
			fmt.Fprintf(w, "tickfire_zone_event_batch_size_5_8 %d\n", rep.EventBatchSizeBuckets[2])
			fmt.Fprintf(w, "tickfire_zone_event_batch_size_9_16 %d\n", rep.EventBatchSizeBuckets[3])
			fmt.Fprintf(w, "tickfire_zone_event_batch_size_17_32 %d\n", rep.EventBatchSizeBuckets[4])
			fmt.Fprintf(w, "tickfire_zone_event_batch_size_33_64 %d\n", rep.EventBatchSizeBuckets[5])
			fmt.Fprintf(w, "tickfire_zone_event_ack_delivery_count %d\n", rep.EventAckDeliveryCount)
			fmt.Fprintf(w, "tickfire_zone_event_ack_delivery_sum_ticks %d\n", rep.EventAckDeliverySumTicks)
			fmt.Fprintf(w, "tickfire_zone_event_ack_delivery_max_ticks %d\n", rep.EventAckDeliveryMaxTicks)
			ackHistLe := [17]int{1, 2, 4, 8, 16, 32, 64, 128, 256, 512, 1024, 2048, 4096, 8192, 16384, 32768, -1}
			for i, le := range ackHistLe {
				name := "inf"
				if le > 0 {
					name = fmt.Sprintf("%d", le)
				}
				fmt.Fprintf(w, "tickfire_zone_event_ack_delivery_bucket_le_%s %d\n", name, rep.EventAckDeliveryHist[i])
			}
			fmt.Fprintf(w, "tickfire_zone_send_calls %d\n", rep.SendCalls)
			fmt.Fprintf(w, "tickfire_zone_send_bytes %d\n", rep.SendBytes)
			fmt.Fprintf(w, "tickfire_zone_send_ns %d\n", rep.SendNs)
			fmt.Fprintf(w, "tickfire_zone_send_max_ns %d\n", rep.SendMaxNs)
			fmt.Fprintf(w, "tickfire_zone_send_max_calls_per_tick %d\n", rep.MaxSendCallsPerTick)
			fmt.Fprintf(w, "tickfire_zone_send_max_ns_per_tick %d\n", rep.MaxSendNsPerTick)
			for _, st := range rep.SessionTraffic {
				fmt.Fprintf(w, "tickfire_session_%d_pending_events %d\n", st.ID, st.PendingEvents)
				fmt.Fprintf(w, "tickfire_session_%d_pending_high_water %d\n", st.ID, st.PendingHighWater)
				fmt.Fprintf(w, "tickfire_session_%d_protocol_version %d\n", st.ID, st.ProtocolVersion)
			}
			if hasSnap {
				for _, ac := range snap.Accounts {
					fmt.Fprintf(w, "tickfire_zone_event_session{session_id=\"%d\",protocol_version=\"%d\",closed=\"%t\",close_reason=\"%d\",first_seq=\"%d\",last_seq=\"%d\",enqueued=\"%d\",acked=\"%d\",retransmitted=\"%d\",dropped=\"%d\",removed_on_close=\"%d\",queue_rejected=\"%d\",pending=\"%d\"} 1\n",
						ac.SessionID, ac.ProtocolVersion, ac.Closed, ac.CloseReason, ac.FirstSeq, ac.LastSeq,
						ac.Enqueued, ac.Acked, ac.Retransmitted, ac.Dropped, ac.RemovedOnClose, ac.QueueRejected, ac.Pending)
				}
			}
			fmt.Fprintf(w, "tickfire_zone_send_errors %d\n", rep.SendErrors)
			fmt.Fprintf(w, "tickfire_zone_kick_timeout %d\n", rep.KickTimeout)
			fmt.Fprintf(w, "tickfire_zone_kick_loading %d\n", rep.KickLoading)
			fmt.Fprintf(w, "tickfire_zone_kick_duplicate %d\n", rep.KickDuplicate)
			fmt.Fprintf(w, "tickfire_transport_bytes_in %d\n", tx.Stats().BytesIn)
			fmt.Fprintf(w, "tickfire_transport_bytes_out %d\n", tx.Stats().BytesOut)
			fmt.Fprintf(w, "tickfire_transport_packets_in %d\n", tx.Stats().PacketsIn)
			fmt.Fprintf(w, "tickfire_transport_packets_out %d\n", tx.Stats().PacketsOut)
			fmt.Fprintf(w, "game_attacks_started %d\n", adapter.World().AttacksStarted())
			fmt.Fprintf(w, "game_hits_resolved %d\n", adapter.World().HitsResolved())
			fmt.Fprintf(w, "game_hits_rejected %d\n", adapter.World().HitsRejected())
			fmt.Fprintf(w, "game_deaths %d\n", adapter.World().Deaths())
			fmt.Fprintf(w, "game_respawns %d\n", adapter.World().Respawns())
			fmt.Fprintf(w, "game_live_entities %d\n", adapter.World().LiveEntities())
			// M7-04: live_npcs counts LIVING NPCs only; registered includes
			// dead bodies waiting for cleanup/respawn, tracked as corpses.
			fmt.Fprintf(w, "game_npc_registered %d\n", adapter.World().RegisteredNpcs())
			fmt.Fprintf(w, "game_npc_corpses %d\n", adapter.World().NpcCorpses())
			fmt.Fprintf(w, "game_npc_ticks_total %d\n", adapter.World().NpcStepTicks())
			fmt.Fprintf(w, "game_npc_alive_any_ticks %d\n", adapter.World().NpcAliveAnyTicks())
			fmt.Fprintf(w, "game_npc_corpse_ticks %d\n", adapter.World().NpcCorpseTicks())
			aliveHist := adapter.World().NpcAliveHistogram()
			for i, v := range aliveHist {
				name := fmt.Sprintf("game_npc_alive_ticks_%d", i)
				if i == len(aliveHist)-1 {
					name = "game_npc_alive_ticks_16plus"
				}
				fmt.Fprintf(w, "%s %d\n", name, v)
			}
			fmt.Fprintf(w, "game_live_npcs %d\n", adapter.World().LiveNpcs())
			fmt.Fprintf(w, "game_live_projectiles %d\n", adapter.World().LiveProjectileCount())
			fmt.Fprintf(w, "game_live_status_effects %d\n", adapter.World().LiveStatusEffects())
			fmt.Fprintf(w, "game_projectiles_fired %d\n", adapter.World().ProjectilesFired())
			fmt.Fprintf(w, "game_projectiles_impact %d\n", adapter.World().ProjectilesImpact())
			fmt.Fprintf(w, "game_projectiles_expired %d\n", adapter.World().ProjectilesExpired())
			fmt.Fprintf(w, "game_projectiles_peak %d\n", adapter.World().ProjectilesPeak())
			fmt.Fprintf(w, "game_status_applied %d\n", adapter.World().StatusesApplied())
			fmt.Fprintf(w, "game_status_removed %d\n", adapter.World().StatusesRemoved())
			fmt.Fprintf(w, "game_status_pulses %d\n", adapter.World().StatusPulses())
			fmt.Fprintf(w, "game_live_npcs_engaged %d\n", adapter.World().LiveNpcsEngaged())
			fmt.Fprintf(w, "game_npc_combat_ticks %d\n", adapter.World().NpcCombatTicks())
			fmt.Fprintf(w, "game_npc_deaths %d\n", adapter.World().NpcDeaths())
			fmt.Fprintf(w, "game_player_deaths %d\n", adapter.World().PlayerDeaths())
			fmt.Fprintf(w, "game_npc_respawns %d\n", adapter.World().NpcRespawns())
			fmt.Fprintf(w, "game_player_respawns %d\n", adapter.World().PlayerRespawns())
			fmt.Fprintf(w, "game_npc_reinforcements %d\n", adapter.World().NpcReinforcements())
			fmt.Fprintf(w, "game_npc_target_lost %d\n", adapter.World().NpcTargetLost())
			fmt.Fprintf(w, "game_nav_fail_start_snap %d\n", adapter.World().NavFailStartSnap())
			fmt.Fprintf(w, "game_nav_fail_goal_snap %d\n", adapter.World().NavFailGoalSnap())
			fmt.Fprintf(w, "game_nav_fail_budget %d\n", adapter.World().NavFailBudget())
			fmt.Fprintf(w, "game_nav_fail_unreachable %d\n", adapter.World().NavFailUnreachable())
			fmt.Fprintf(w, "game_nav_fail_path_too_long %d\n", adapter.World().NavFailPathLen())
			fmt.Fprintf(w, "game_nav_fail_backoffs %d\n", adapter.World().NavFailBackoffs())
			// M6-3A: bounded patrol recovery events (unreachable point skipped)
			fmt.Fprintf(w, "game_patrol_stuck %d\n", adapter.World().PatrolStuck())
			// M6-3B: navigation counters (searches, failures, replans,
			// forced resets, accumulated search time)
			fmt.Fprintf(w, "game_nav_searches %d\n", adapter.World().NavSearches())
			fmt.Fprintf(w, "game_nav_failures %d\n", adapter.World().NavFailures())
			fmt.Fprintf(w, "game_nav_replans %d\n", adapter.World().NavReplans())
			fmt.Fprintf(w, "game_nav_stalls %d\n", adapter.World().NavStalls())
			fmt.Fprintf(w, "game_nav_teleports %d\n", adapter.World().NpcTeleports())
			fmt.Fprintf(w, "game_nav_search_us_total %d\n", adapter.World().NavSearchNanos()/1000)
			fmt.Fprintf(w, "game_nav_search_us_max %d\n", adapter.World().NavSearchMaxNanos()/1000)
			fmt.Fprintf(w, "game_nav_search_zero_samples %d\n", adapter.World().NavSearchZeroSamples())
			fmt.Fprintf(w, "game_nav_slow_searches %d\n", adapter.World().NavSlowSearches())
			tiles, cells, edges := arena.Geometry.NavStats()
			fmt.Fprintf(w, "game_nav_tiles_built %d\n", tiles)
			fmt.Fprintf(w, "game_nav_cells_built %d\n", cells)
			fmt.Fprintf(w, "game_nav_edge_checks %d\n", edges)
			// Adapter Step timing from the high-resolution clock: the
			// tickfire tick metric (time.Now) reports sub-millisecond
			// ticks as zero samples on Windows hosts with a ~0.5 ms
			// time.Now granularity (M6-3B.1).
			tt := adapter.TickTiming()
			fmt.Fprintf(w, "game_tick_samples %d\n", tt.Samples)
			fmt.Fprintf(w, "game_tick_zero_samples %d\n", tt.ZeroSamples)
			fmt.Fprintf(w, "game_tick_mean_us %.2f\n", tt.MeanUs)
			fmt.Fprintf(w, "game_tick_p50_us %.2f\n", tt.P50Us)
			fmt.Fprintf(w, "game_tick_p95_us %.2f\n", tt.P95Us)
			fmt.Fprintf(w, "game_tick_p99_us %.2f\n", tt.P99Us)
			fmt.Fprintf(w, "game_tick_max_us %.2f\n", tt.MaxUs)
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			fmt.Fprintf(w, "process_cpu_seconds %.6f\n", processCPUTime().Seconds())
			fmt.Fprintf(w, "process_goroutines %d\n", runtime.NumGoroutine())
			fmt.Fprintf(w, "process_heap_alloc_bytes %d\n", ms.HeapAlloc)
			fmt.Fprintf(w, "process_heap_inuse_bytes %d\n", ms.HeapInuse)
			fmt.Fprintf(w, "process_heap_sys_bytes %d\n", ms.HeapSys)
			fmt.Fprintf(w, "process_total_alloc_bytes %d\n", ms.TotalAlloc)
			fmt.Fprintf(w, "process_num_gc %d\n", ms.NumGC)
			fmt.Fprintf(w, "process_gc_pause_total_ns %d\n", ms.PauseTotalNs)
			if fortressPersistence != nil {
				fs := fortressPersistence.Stats()
				fmt.Fprintf(w, "game_fortress_persist_loaded %d\n", fs.Loaded)
				fmt.Fprintf(w, "game_fortress_persist_initial %d\n", fs.Initial)
				fmt.Fprintf(w, "game_fortress_persist_discarded %d\n", fs.Discarded)
				fmt.Fprintf(w, "game_fortress_persist_snapshots %d\n", fs.Snapshots)
				fmt.Fprintf(w, "game_fortress_persist_coalesced %d\n", fs.Coalesced)
				fmt.Fprintf(w, "game_fortress_persist_puts %d\n", fs.Puts)
				fmt.Fprintf(w, "game_fortress_persist_put_ok %d\n", fs.PutOK)
				fmt.Fprintf(w, "game_fortress_persist_put_conflicts %d\n", fs.PutConflicts)
				fmt.Fprintf(w, "game_fortress_persist_put_failed %d\n", fs.PutFailed)
				fmt.Fprintf(w, "game_fortress_persist_backoffs %d\n", fs.Backoffs)
				fmt.Fprintf(w, "game_fortress_persist_retries %d\n", fs.Retries)
				fmt.Fprintf(w, "game_fortress_persist_queue_full %d\n", fs.QueueFull)
				fmt.Fprintf(w, "game_fortress_persist_stale_acks %d\n", fs.StaleAcks)
				fmt.Fprintf(w, "game_fortress_persist_load_failures %d\n", fs.LoadFailures)
				fmt.Fprintf(w, "game_fortress_persist_flush_timeouts %d\n", fs.FlushTimeouts)
				fmt.Fprintf(w, "game_fortress_persist_close_timeouts %d\n", fs.CloseTimeouts)
				fmt.Fprintf(w, "game_fortress_persist_pending %d\n", fs.Pending)
				fmt.Fprintf(w, "game_fortress_persist_in_flight %d\n", fs.InFlight)
				fmt.Fprintf(w, "game_fortress_persist_peak_pending %d\n", fs.PeakPending)
				fmt.Fprintf(w, "game_fortress_persist_peak_in_flight %d\n", fs.PeakInFlight)
			}
		})
		// M7-04: bounded slow navigation-search trace with NPC/target/cache
		// context for same-tick correlation with /debug/tick-diag.
		mux.HandleFunc("/debug/nav-slow", func(w http.ResponseWriter, r *http.Request) {
			thresholdNs, records := adapter.World().NavSlowLog()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(struct {
				ThresholdNs  int64                      `json:"threshold_ns"`
				ThresholdMs  float64                    `json:"threshold_ms"`
				Count        int                        `json:"count"`
				Searches     uint64                     `json:"searches"`
				Failures     uint64                     `json:"failures"`
				SlowSearches uint64                     `json:"slow_searches"`
				MaxUs        uint64                     `json:"max_us"`
				Records      []game.NavSlowSearchRecord `json:"records"`
			}{ThresholdNs: thresholdNs, ThresholdMs: float64(thresholdNs) / 1e6,
				Count: len(records), Searches: adapter.World().NavSearches(),
				Failures: adapter.World().NavFailures(), SlowSearches: adapter.World().NavSlowSearches(),
				MaxUs: adapter.World().NavSearchMaxNanos() / 1000, Records: records})
		})
		// M7-03 §C: bounded navigation failure classification + replay records.
		mux.HandleFunc("/debug/nav-failures", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tick":          adapter.World().Tick,
				"searches":      adapter.World().NavSearches(),
				"failures":      adapter.World().NavFailures(),
				"stalls":        adapter.World().NavStalls(),
				"replans":       adapter.World().NavReplans(),
				"teleports":     adapter.World().NpcTeleports(),
				"fail_start":    adapter.World().NavFailStartSnap(),
				"fail_goal":     adapter.World().NavFailGoalSnap(),
				"fail_budget":   adapter.World().NavFailBudget(),
				"fail_unreach":  adapter.World().NavFailUnreachable(),
				"fail_path_len": adapter.World().NavFailPathLen(),
				"target_lost":   adapter.World().NpcTargetLost(),
				"records":       adapter.World().NavFailureLog(),
			})
		})
		// M7-03 §C: bounded slow-tick diagnostic ring (acceptance mode only).
		if tickDiagRec != nil {
			mux.HandleFunc("/debug/tick-diag", func(w http.ResponseWriter, r *http.Request) {
				limit := 0
				if v := r.URL.Query().Get("limit"); v != "" {
					if parsed, err := strconv.Atoi(v); err == nil && parsed > 0 {
						limit = parsed
					}
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(tickDiagRec.Snapshot(limit))
			})
		}
		// M7-02 local load harness: align both tick percentile rings with the
		// bot measurement window (never registered unless explicitly enabled).
		if *acceptanceControl {
			mux.HandleFunc("/debug/window/reset", func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					http.Error(w, "POST required", http.StatusMethodNotAllowed)
					return
				}
				n := 0
				if v := r.URL.Query().Get("ticks"); v != "" {
					if parsed, err := strconv.Atoi(v); err == nil && parsed > 0 && parsed <= 1_000_000 {
						n = parsed
					}
				}
				if n == 0 {
					n = 8192
				}
				metricsSet.SetTickWindow(n)
				adapter.ResetTickTiming(n)
				w.WriteHeader(http.StatusOK)
				_, _ = fmt.Fprintf(w, "reset ticks=%d\n", n)
			})
		}
		// M6-1: JSON capacity/tick snapshot for scripts and tests
		// (requirement8: record every zone's tick, sessions and capacity).
		if *npcDebug {
			// M6-3B: immutable per-tick NPC brain snapshot (state, target,
			// route index, stuck, path length, counters) — published by the
			// tick goroutine, never a live world read from HTTP.
			mux.HandleFunc("/debug/npcs", func(w http.ResponseWriter, r *http.Request) {
				snap := adapter.NpcDebug()
				if snap == nil {
					http.Error(w, "no npc snapshot yet", http.StatusServiceUnavailable)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(snap)
			})
		}
		mux.HandleFunc("/debug/input-results", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"run_id":  *runID,
				"zone_id": *zoneID,
				"samples": metricsSet.InputSamples(),
			})
		})
		mux.HandleFunc("/debug/tick-snapshot", func(w http.ResponseWriter, r *http.Request) {
			snap, ok := metricsSet.ConsistentSnapshot()
			w.Header().Set("Content-Type", "application/json")
			if !ok {
				http.Error(w, "no completed tick snapshot yet", http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(snap)
		})
		mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
			rep := metricsSet.Snapshot(time.Second / time.Duration(*tickRate))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"zone_id":      *zoneID,
				"protocol":     auth.ProtocolVersion,
				"endpoint":     fmt.Sprintf("%s:%d", advertiseHost, advPort),
				"tick":         actor.CurrentTick(),
				"sessions":     rep.Sessions,
				"max_sessions": *maxPlayers,
				"draining":     actor.Draining(),
				"uptime_sec":   rep.Uptime.Seconds(),
				"run_id":       *runID,
				"instance_id":  world.InstanceID,
				"version":      buildVersion,
			})
		})
		srv := &http.Server{Addr: *metrics, Handler: mux}
		go func() {
			if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Error("metrics server", "err", err)
			}
		}()
		go func() {
			<-stop
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_ = srv.Shutdown(ctx)
		}()
		log.Info("metrics listening", "addr", *metrics, "path", "/metrics")
	}

	log.Info("zone listening", "addr", *addr, "zone", *zoneID, "tickrate", *tickRate)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	close(stop)
	_ = tx.Close()
	log.Info("zone stopped")
}

// nakamaKeyFromEnv is NAKAMA_SERVER_KEY or Nakama's development default.
func nakamaKeyFromEnv() string {
	if v := os.Getenv("NAKAMA_SERVER_KEY"); v != "" {
		return v
	}
	return "defaultkey"
}

// hostFromAddr extracts the host part of a listen address ("127.0.0.1:24700"
// → "127.0.0.1"); a bare port or unparsable value yields "127.0.0.1".
func hostFromAddr(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		if strings.HasPrefix(addr, ":") {
			return "127.0.0.1"
		}
		return addr
	}
	return host
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
