package e2e

import (
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/combatsnap"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/tickfire/protocol"
)

// M6-4 §F real-UDP acceptance: a bot joins with the authoritative snapshot
// equipping the bow (primary weapon 1), aims through the canonical camera
// ray, fires a quick arrow and a fully charged bow_drawn arrow, and observes
// the arrow SPAWN, HIT (attack id + damage) and DESPAWN (impact) events on
// the wire. The training dummy is the target.

func e2eQuantizeYaw(yaw float64) uint16 {
	tau := 2 * math.Pi
	y := math.Mod(yaw, tau)
	if y < 0 {
		y += tau
	}
	n := int(math.Round(y/tau*65536)) % 65536
	return uint16(n)
}

func e2ePitchQ(pitch float64) int16 {
	return int16(math.Round(pitch / (math.Pi / 2) * 32767))
}

type bowObserved struct {
	spawns   []protocol.Event
	despawns []protocol.Event
	hits     []protocol.Event
	byTick   map[uint32][]protocol.Event
}

func lastEventSeq(b *bot) uint32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	var max uint32
	for _, ev := range b.events {
		if ev.Seq > max {
			max = ev.Seq
		}
	}
	return max
}

func driveBowBot(t *testing.T, b *bot, aimYaw uint16, aimPitch int16,
	held func(tick uint32) bool, timeout time.Duration, stop func(*bowObserved) bool) bowObserved {
	return driveBowBotAfter(t, b, 0, aimYaw, aimPitch, held, timeout, stop)
}

func driveBowBotAfter(t *testing.T, b *bot, afterSeq uint32, aimYaw uint16, aimPitch int16,
	held func(tick uint32) bool, timeout time.Duration, stop func(*bowObserved) bool) bowObserved {
	t.Helper()
	deadline := time.Now().Add(timeout)
	seenSeq := map[uint32]bool{}
	obs := bowObserved{byTick: map[uint32][]protocol.Event{}}
	var lastSnapTick, lastSent uint32
	started := false
	pressBase := uint32(0)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		arr := b.snapArrivals
		have := arr > 0
		var snap protocol.Snapshot
		if have {
			snap = b.lastSnap
		}
		var fresh []protocol.Event
		for _, ev := range b.events {
			if !seenSeq[ev.Seq] {
				seenSeq[ev.Seq] = true
				fresh = append(fresh, ev)
			}
		}
		b.mu.Unlock()
		for _, ev := range fresh {
			if ev.Seq <= afterSeq {
				continue
			}
			obs.byTick[ev.Tick] = append(obs.byTick[ev.Tick], ev)
			switch {
			case ev.Kind == protocol.EventSpawn && ev.Name == "arrow":
				obs.spawns = append(obs.spawns, ev)
			case ev.Kind == protocol.EventDespawn && (ev.Reason == 4 || ev.Reason == 5):
				obs.despawns = append(obs.despawns, ev)
			case ev.Kind == protocol.EventHit && ev.Attacker != 0:
				obs.hits = append(obs.hits, ev)
			}
		}
		if stop != nil && stop(&obs) {
			break
		}
		if !have {
			time.Sleep(3 * time.Millisecond)
			continue
		}
		if snap.ServerTick != lastSnapTick {
			lastSnapTick = snap.ServerTick
			targetTick := snap.ServerTick + 8
			if !started {
				started = true
				lastSent = targetTick - 2
				pressBase = targetTick // the one-tick press lands on the first sent tick
			}
			if targetTick > lastSent+30 {
				lastSent = targetTick - 30
			}
			var batch []protocol.Input
			for tk := lastSent + 1; tk <= targetTick; tk++ {
				btn := uint16(0)
				if held(tk - pressBase) { // rel == 0 is the press tick
					btn = protocol.BtnPrimary
				}
				batch = append(batch, protocol.Input{Tick: tk, Yaw: aimYaw, Pitch: aimPitch, Buttons: btn})
			}
			if err := b.inputBatch(targetTick, batch); err != nil {
				t.Fatalf("input batch: %v", err)
			}
			lastSent = targetTick
		}
		waitUntil := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(waitUntil) {
			b.mu.Lock()
			c := b.snapArrivals
			b.mu.Unlock()
			if c > arr {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	return obs
}

func startBowZone(t *testing.T) (*zoneFixture, *snapNakama, *combatsnap.Fetcher, <-chan string) {
	t.Helper()
	fake := newSnapNakama(testKey)
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	applied := make(chan string, 16)
	out := make(chan string, 16)
	var fetcher *combatsnap.Fetcher
	fx := startSnapshotZone(t, func(adapter *game.Adapter) {
		fetcher = combatsnap.NewFetcher(srv.URL, "defaultkey", testKey, nil)
		fetcher.OnSnapshot = func(tg combatsnap.Target, snap combatsnap.Snapshot) {
			adapter.QueueCombatSnapshot(tg.NetID, game.CombatSnapshot{
				UserID: snap.UserID, CharacterID: snap.CharacterID, CharRef: snap.CharRef,
				Version: snap.Revision, PrimaryWeapon: snap.PrimaryWeapon, AltWeapon: snap.AltWeapon,
				Stats: game.CombatStats{
					PhysicalArmor: snap.Stats.PhysicalArmor, ElementalArmor: snap.Stats.ElementalArmor,
					Resistances: snap.Stats.Resistances, DamageScale: snap.Stats.DamageScale,
					Level: snap.Stats.Level,
				},
			})
			applied <- snap.UserID + "|" + snap.CharacterID
			out <- snap.UserID + "|" + snap.CharacterID
		}
		adapter.SetCombatSnapshotHook(func(tg game.CombatSnapshotTarget) {
			fetcher.Request(combatsnap.Target{NetID: tg.NetID, UserID: tg.UserID,
				CharacterID: tg.CharacterID, CharRef: tg.CharRef})
		})
		fetcher.Start()
	})
	t.Cleanup(fetcher.Stop)
	return fx, fake, fetcher, out
}

func waitBowJoined(t *testing.T, fx *zoneFixture, applied <-chan string) *bot {
	t.Helper()
	b := joinSnapAccount(t, fx, "u3", "c3", "BowTwin", "cr3")
	select {
	case who := <-applied:
		if who != "u3|c3" {
			t.Fatalf("snapshot applied for %s", who)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("bow snapshot not fetched")
	}
	time.Sleep(60 * time.Millisecond)
	return b
}

func TestBowQuickAndChargedArrowProtocol(t *testing.T) {
	fx, _, _, applied1 := startBowZone(t)
	dummyPos := game.VadoDummyPos()
	spawnPos := game.VadoSpawns()[0].Pos
	target := dummyPos.Add(game.Vec3{Y: 0.9})
	yaw, pitch := game.AimLookFor(spawnPos, target, false)
	aimYaw, aimPitch := e2eQuantizeYaw(yaw), e2ePitchQ(pitch)

	// --- Quick arrow: one press tick, 60 pierce, attack id 2.
	b := waitBowJoined(t, fx, applied1)
	obs := driveBowBot(t, b, aimYaw, aimPitch, func(rel uint32) bool { return rel == 0 }, 3*time.Second,
		func(o *bowObserved) bool { return len(o.hits) > 0 })
	if len(obs.spawns) != 1 || len(obs.hits) != 1 || len(obs.despawns) != 1 {
		t.Fatalf("quick: spawns=%d hits=%d despawns=%d", len(obs.spawns), len(obs.hits), len(obs.despawns))
	}
	sp, hit, de := obs.spawns[0], obs.hits[0], obs.despawns[0]
	if sp.Target < 60000 || sp.Name != "arrow" || hit.AttackID != 2 || hit.Amount != 60 ||
		hit.DamageType != 1 || hit.HitFlags != 0 {
		t.Fatalf("quick arrow: spawn=%+v hit=%+v", sp, hit)
	}
	if de.Target != sp.Target || de.Reason != 4 || de.Tick != hit.Tick || hit.Tick <= sp.Tick {
		t.Fatalf("quick arrow despawn=%+v spawnTick=%d hitTick=%d", de, sp.Tick, hit.Tick)
	}
	t.Logf("bow_quick protocol: spawn=%d hit=%d despawn=%d flight=%d amount=%d",
		sp.Tick, hit.Tick, de.Tick, hit.Tick-sp.Tick, hit.Amount)

	// --- Charged bow_drawn: hold primary to full charge (60 ticks), 180
	// damage (90 * 2.0), attack id 1, faster arrow (70 m/s -> shorter flight).
	w2fx, _, _, applied2 := startBowZone(t)
	b2 := waitBowJoined(t, w2fx, applied2)
	obs2 := driveBowBot(t, b2, aimYaw, aimPitch, func(rel uint32) bool { return rel <= 75 }, 4*time.Second,
		func(o *bowObserved) bool { return len(o.hits) > 0 })
	if len(obs2.spawns) != 1 || len(obs2.hits) != 1 || len(obs2.despawns) != 1 {
		t.Fatalf("charged: spawns=%d hits=%d despawns=%d", len(obs2.spawns), len(obs2.hits), len(obs2.despawns))
	}
	sp2, hit2, de2 := obs2.spawns[0], obs2.hits[0], obs2.despawns[0]
	if hit2.AttackID != 1 || hit2.Amount != 180 || hit2.DamageType != 1 {
		t.Fatalf("charged arrow hit = %+v, want attack 1 amount 180", hit2)
	}
	if de2.Reason != 4 || de2.Target != sp2.Target || hit2.Tick <= sp2.Tick {
		t.Fatalf("charged despawn=%+v spawn=%d hit=%d", de2, sp2.Tick, hit2.Tick)
	}
	if obs2.hits[0].Tick-sp2.Tick > hit.Tick-sp.Tick {
		t.Fatalf("charged arrow flight %d not faster than quick %d",
			obs2.hits[0].Tick-sp2.Tick, hit.Tick-sp.Tick)
	}
	t.Logf("bow_drawn protocol: spawn=%d hit=%d despawn=%d flight=%d amount=%d",
		sp2.Tick, hit2.Tick, de2.Tick, hit2.Tick-sp2.Tick, hit2.Amount)
}

// --- real zone process demo (cmd/go-zone) ---------------------------------

func freeUDPPort(t *testing.T) int {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	port := c.LocalAddr().(*net.UDPAddr).Port
	_ = c.Close()
	return port
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

// TestZoneProcessBowDemo runs the real cmd/go-zone process (the same
// production binary the operator runs, with the real VadoArena collision)
// against a Nakama HTTP contract fake that serves the signed combat snapshot
// equipping the bow. It records the launch, flight, hit and despawn ticks of
// a quick arrow, a fully charged arrow and an arrow occluded by the fort's
// north wall. The client is a real UDP protocol bot.
func TestZoneProcessBowDemo(t *testing.T) {
	fake := newSnapNakama(testKey)
	// The zone binary also posts heartbeats and may settle; accept unknown
	// RPCs with an empty envelope so the HTTP fake is a valid control plane
	// for this isolated zone process.
	handler := fakeServeHTTP(fake)
	srv := httptest.NewServer(handler)
	defer srv.Close()
	nakamaAddr := strings.TrimPrefix(srv.URL, "http://")

	bin := buildZoneBinary(t)
	udpPort, metricsPort := freeUDPPort(t), freeTCPPort(t)
	zoneID := "vado_gris"
	proc := startZoneProc(t, bin, zoneID, udpPort, metricsPort, nakamaAddr, string(testKey))
	proc.waitStatus(t, 15*time.Second)

	// The round-robin spawn slots 0 and 1 sit inside the keep tower's
	// collision shell; consume them with two filler joins so the bow bot
	// spawns at slot 2 (0,10.2,-10), outside the tower with a clear line to
	// the dummy (z=-6) and the north wall (z=-20).
	for i := 0; i < 2; i++ {
		fill := newBotMode(t, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: udpPort}, true)
		name := "Filler" + string(rune('A'+i))
		if err := fill.auth(ticketAccount(t, "fill-user-"+string(rune('a'+i)), "fill-char-"+string(rune('a'+i)),
			name, "cr_fill_"+string(rune('a'+i)), zoneID, 1, time.Now().Add(120*time.Second).Unix())); err != nil {
			t.Fatal(err)
		}
		if _, err := fill.waitWelcome(3 * time.Second); err != nil {
			t.Fatalf("filler %d welcome: %v", i, err)
		}
		if err := fill.ready(); err != nil {
			t.Fatal(err)
		}
		if _, err := fill.waitSpawnNamed(name, 3*time.Second); err != nil {
			t.Fatalf("filler %d spawn: %v\n%s", i, err, proc.logTail())
		}
	}

	b := newBotMode(t, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: udpPort}, true)
	if err := b.auth(ticketAccount(t, "u3", "c3", "BowTwin", "cr3", zoneID, 1, time.Now().Add(120*time.Second).Unix())); err != nil {
		t.Fatal(err)
	}
	if _, err := b.waitWelcome(3 * time.Second); err != nil {
		t.Fatalf("welcome: %v\n%s", err, proc.logTail())
	}
	if err := b.ready(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.waitSpawnNamed("BowTwin", 3*time.Second); err != nil {
		t.Fatalf("spawn: %v\n%s", err, proc.logTail())
	}
	if _, err := b.waitSnapshotAfter(0, 3*time.Second); err != nil {
		t.Fatalf("snapshot: %v\n%s", err, proc.logTail())
	}
	// Wait for the authoritative bow snapshot to be fetched and applied.
	deadline := time.Now().Add(4 * time.Second)
	for {
		fake.mu.Lock()
		calls := fake.calls["u3|c3"]
		fake.mu.Unlock()
		if calls >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("snapshot not fetched\n%s", proc.logTail())
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(120 * time.Millisecond)

	spawnPos := game.VadoSpawns()[2].Pos
	dummyCenter := game.VadoDummyPos().Add(game.Vec3{Y: 0.9})
	yaw, pitch := game.AimLookFor(spawnPos, dummyCenter, false)
	aimYaw, aimPitch := e2eQuantizeYaw(yaw), e2ePitchQ(pitch)

	// 1. Quick arrow: spawn -> flight -> hit -> despawn (impact).
	quick := driveBowBot(t, b, aimYaw, aimPitch, func(rel uint32) bool { return rel == 0 },
		4*time.Second, func(o *bowObserved) bool { return len(o.hits) > 0 })
	if len(quick.spawns) != 1 || len(quick.hits) != 1 || len(quick.despawns) != 1 {
		b.mu.Lock()
		own := b.lastSnap.Own
		b.mu.Unlock()
		t.Fatalf("quick: spawns=%+v hits=%+v despawns=%+v own=(%.2f,%.2f,%.2f)\n%s",
			quick.spawns, quick.hits, quick.despawns, own.X, own.Y, own.Z, proc.logTail())
	}
	qsp, qhit, qde := quick.spawns[0], quick.hits[0], quick.despawns[0]
	if qhit.AttackID != 2 || qhit.Amount != 60 || qde.Reason != 4 || qde.Tick != qhit.Tick || qhit.Tick <= qsp.Tick {
		t.Fatalf("quick arrow: spawn=%+v hit=%+v despawn=%+v", qsp, qhit, qde)
	}
	t.Logf("zone process quick: launch=%d flightTicks=%d hit=%d despawn=%d amount=%d attack=%d",
		qsp.Tick, qhit.Tick-qsp.Tick, qhit.Tick, qde.Tick, qhit.Amount, qhit.AttackID)
	time.Sleep(750 * time.Millisecond)

	// 2. Charged bow_drawn: full charge, 180 damage and a faster arrow.
	charged := driveBowBotAfter(t, b, lastEventSeq(b), aimYaw, aimPitch, func(rel uint32) bool { return rel <= 75 },
		5*time.Second, func(o *bowObserved) bool { return len(o.hits) > 0 })
	if len(charged.spawns) != 1 || len(charged.hits) != 1 || len(charged.despawns) != 1 {
		t.Fatalf("charged: spawns=%d hits=%d despawns=%d\n%s", len(charged.spawns), len(charged.hits), len(charged.despawns), proc.logTail())
	}
	csp, chit, cde := charged.spawns[0], charged.hits[0], charged.despawns[0]
	if chit.AttackID != 1 || chit.Amount != 180 || cde.Reason != 4 || cde.Tick != chit.Tick || chit.Tick <= csp.Tick {
		t.Fatalf("charged arrow: spawn=%+v hit=%+v despawn=%+v", csp, chit, cde)
	}
	t.Logf("zone process charged: launch=%d flightTicks=%d hit=%d despawn=%d amount=%d attack=%d",
		csp.Tick, chit.Tick-csp.Tick, chit.Tick, cde.Tick, chit.Amount, chit.AttackID)
	time.Sleep(750 * time.Millisecond)

	// 3. Wall occlusion: aim at the fort's north wall (z=-20), away from
	// the dummy; the real VadoArena geometry impacts the arrow (reason 4)
	// with no HIT event.
	wallPoint := game.Vec3{X: 10, Y: 12, Z: -20}
	wyaw, wpitch := game.AimLookFor(spawnPos, wallPoint, false)
	wall := driveBowBotAfter(t, b, lastEventSeq(b), e2eQuantizeYaw(wyaw), e2ePitchQ(wpitch),
		func(rel uint32) bool { return rel == 0 }, 4*time.Second,
		func(o *bowObserved) bool { return len(o.despawns) > 0 || len(o.hits) > 0 })
	if len(wall.spawns) != 1 || len(wall.hits) != 0 || len(wall.despawns) != 1 {
		t.Fatalf("wall: spawns=%d hits=%d despawns=%d\n%s", len(wall.spawns), len(wall.hits), len(wall.despawns), proc.logTail())
	}
	wsp, wde := wall.spawns[0], wall.despawns[0]
	if wde.Reason != 4 || wde.Target != wsp.Target || wde.Tick <= wsp.Tick {
		t.Fatalf("wall despawn = %+v spawn=%+v", wde, wsp)
	}
	t.Logf("zone process wall occlusion: launch=%d flightTicks=%d despawn=%d (reason=%d, no hit)",
		wsp.Tick, wde.Tick-wsp.Tick, wde.Tick, wde.Reason)

	fake.mu.Lock()
	badSigs := fake.badSigs
	fake.mu.Unlock()
	if badSigs != 0 {
		t.Fatalf("bad snapshot signatures = %d", badSigs)
	}
}

// fakeServeHTTP wraps snapNakama so unknown control-plane RPCs (heartbeat,
// progression) receive an empty payload envelope instead of 404.
func fakeServeHTTP(fake *snapNakama) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v2/rpc/"+combatsnap.RPCID) ||
			r.URL.Path == "/v2/account/authenticate/device" {
			fake.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v2/rpc/") {
			_, _ = w.Write([]byte(`{"payload":"{}"}`))
			return
		}
		http.NotFound(w, r)
	})
	return mux
}
