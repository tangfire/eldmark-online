package e2e

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/auth"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/combatsnap"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/tickfire/protocol"
	"github.com/tangfire/tickfire/transport"
	"github.com/tangfire/tickfire/zone"
)

// M6-4 §I/§K real-UDP consumable confirmation: the bot presses CONSUM_1,
// the zone commits the drink, queues a signed zone_consume_item request and
// only applies the effect after Nakama's answer. A definitive rejection
// rolls the local charge/cooldown back so the retry succeeds; the accepted
// consume removes exactly one unit on the Nakama side.

type consumeFakeNakama struct {
	key          []byte
	mu           sync.Mutex
	consumables  [2]int
	revision     int64
	rejectNext   bool
	consumeCalls int
	snapCalls    int
	requests     []combatsnap.ConsumeRequest
	badSigs      int
}

func (f *consumeFakeNakama) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/v2/account/authenticate/device":
		_, _ = io.WriteString(w, `{"token":"consume-tok"}`)
	case "/v2/rpc/" + combatsnap.RPCID:
		if r.Header.Get("Authorization") != "Bearer consume-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var wrapped string
		if err := json.Unmarshal(raw, &wrapped); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var req combatsnap.Request
		if err := json.Unmarshal([]byte(wrapped), &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.snapCalls++
		if !combatsnap.VerifyRequest(req, f.key) {
			f.badSigs++
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		snap := combatsnap.Snapshot{
			Format: 1, UserID: req.UserID, CharacterID: req.CharacterID, CharRef: req.CharRef,
			Name: "Drinker", Realm: 1, Level: 1, Revision: f.revision, UpdatedAt: 1700000000,
			PrimaryWeapon: 6, AltWeapon: 0, Consumables: f.consumables,
			Stats: combatsnap.Stats{PhysicalArmor: 393, ElementalArmor: 347, DamageScale: 1.0, Level: 1},
		}
		inner, _ := json.Marshal(snap)
		env, _ := json.Marshal(map[string]string{"payload": string(inner)})
		_, _ = w.Write(env)
	case "/v2/rpc/" + combatsnap.ConsumeRPCID:
		if r.Header.Get("Authorization") != "Bearer consume-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var wrapped string
		if err := json.Unmarshal(raw, &wrapped); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var req combatsnap.ConsumeRequest
		if err := json.Unmarshal([]byte(wrapped), &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.consumeCalls++
		f.requests = append(f.requests, req)
		if !combatsnap.VerifyConsumeRequest(req, f.key) {
			f.badSigs++
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if f.rejectNext {
			f.rejectNext = false
			w.WriteHeader(http.StatusConflict)
			return
		}
		slot := 0
		if req.ItemDefID == "potion_stamina" {
			slot = 1
		}
		if f.consumables[slot] > 0 {
			f.consumables[slot]--
			f.revision++
		}
		inner, _ := json.Marshal(map[string]any{
			"applied": true, "duplicate": false, "event_id": req.EventID,
			"item_def_id": req.ItemDefID, "remaining": f.consumables[slot], "revision": f.revision,
		})
		env, _ := json.Marshal(map[string]string{"payload": string(inner)})
		_, _ = w.Write(env)
	default:
		http.NotFound(w, r)
	}
}

func startConsumeZone(t *testing.T, fake *consumeFakeNakama, onSnapshot func()) *zoneFixture {
	t.Helper()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	tx, err := transport.ListenUDP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	metrics := zone.NewMetrics()
	world := game.NewWorld(game.VadoCourtyard())
	world.SpawnDummy(game.VadoDummyPos(), math.Pi, 0)
	adapter := game.NewAdapter(world, []game.SpawnPoint{game.VadoSpawns()[0]})
	fetcher := combatsnap.NewFetcher(srv.URL, "defaultkey", testKey, nil)
	fetcher.Every = 30 * time.Millisecond
	fetcher.Targets = func() []combatsnap.Target {
		var out []combatsnap.Target
		for _, tg := range adapter.CombatSnapshotTargets() {
			out = append(out, combatsnap.Target{NetID: tg.NetID, UserID: tg.UserID,
				CharacterID: tg.CharacterID, CharRef: tg.CharRef})
		}
		return out
	}
	fetcher.OnSnapshot = func(tg combatsnap.Target, snap combatsnap.Snapshot) {
		adapter.QueueCombatSnapshot(tg.NetID, game.CombatSnapshot{
			UserID: snap.UserID, CharacterID: snap.CharacterID, CharRef: snap.CharRef,
			Version: snap.Revision, PrimaryWeapon: snap.PrimaryWeapon, AltWeapon: snap.AltWeapon,
			Consumables: snap.Consumables,
			Stats: game.CombatStats{
				PhysicalArmor: snap.Stats.PhysicalArmor, ElementalArmor: snap.Stats.ElementalArmor,
				Resistances: snap.Stats.Resistances, DamageScale: snap.Stats.DamageScale,
				Level: snap.Stats.Level,
			},
		})
		if onSnapshot != nil {
			onSnapshot()
		}
	}
	consumer := combatsnap.NewConsumer(srv.URL, "defaultkey", testKey, nil)
	consumer.RetryBase = 5 * time.Millisecond
	consumer.OnResult = func(res combatsnap.ConsumeResult) {
		adapter.QueueConsumeResultRevision(res.EventID, res.Accepted, res.Duplicate, res.Revision)
	}
	world.SetConsumeSink(func(ev game.ConsumeEvent) {
		consumer.Request(combatsnap.ConsumeRequest{
			EventID: ev.EventID, UserID: ev.UserID, CharacterID: ev.CharacterID,
			ItemDefID: ev.ItemDefID, Count: 1,
		})
	})
	adapter.SetCombatSnapshotHook(func(tg game.CombatSnapshotTarget) {
		fetcher.Request(combatsnap.Target{NetID: tg.NetID, UserID: tg.UserID,
			CharacterID: tg.CharacterID, CharRef: tg.CharRef})
	})
	actor := zone.NewActor(zone.Config{
		ZoneID: "vado_gris", TickRate: 60, MaxSessions: 16,
		Verifier: auth.NewVerifier(testKey, "vado_gris"), Metrics: metrics,
	}, adapter, tx)
	fetcher.Start()
	consumer.Start()
	stop := make(chan struct{})
	var once sync.Once
	stopFn := func() {
		once.Do(func() {
			close(stop)
			_ = tx.Close()
			fetcher.Stop()
			consumer.Stop()
		})
	}
	go zone.ReadLoop(tx, actor, stop)
	go actor.Run(stop)
	t.Cleanup(stopFn)
	return &zoneFixture{addr: tx.LocalAddr(), metrics: metrics, wire: tx, world: world, actor: actor, stop: stopFn}
}

func waitFakeCondition(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func TestConsumeConfirmationProtocolAcceptedAndRollbackRetry(t *testing.T) {
	// --- Accepted: one signed consume request, one unit removed in Nakama.
	fake := &consumeFakeNakama{key: testKey, consumables: [2]int{1, 1}, revision: 1}
	fx := startConsumeZone(t, fake, nil)
	b := joinSnapAccount(t, fx, "u4", "c4", "Drinker", "cr4")
	waitFakeCondition(t, 3*time.Second, "first snapshot", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.snapCalls >= 1
	})
	time.Sleep(100 * time.Millisecond)
	pressed := false
	_, _ = driveRichBot(t, b, 0, 3*time.Second,
		func(snap protocol.Snapshot, _ protocol.EntityRecord, _ bool) botInput {
			btn := uint16(0)
			if !pressed {
				pressed = true
				btn = protocol.BtnConsum1
			}
			return botInput{buttons: btn}
		},
		func(_ protocol.Snapshot, _ []protocol.Event) bool {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			return fake.consumeCalls >= 1
		})
	waitFakeCondition(t, 3*time.Second, "consume request", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.consumeCalls >= 1
	})
	fake.mu.Lock()
	req := fake.requests[0]
	remaining, rev, bad := fake.consumables[0], fake.revision, fake.badSigs
	fake.mu.Unlock()
	if req.ItemDefID != "potion_health" || req.Count != 1 || req.UserID != "u4" ||
		req.CharacterID != "c4" || req.EventID == "" || bad != 0 {
		t.Fatalf("consume request = %+v badSigs=%d", req, bad)
	}
	if remaining != 0 || rev != 2 {
		t.Fatalf("fake state remaining=%d revision=%d, want 0/2", remaining, rev)
	}
	// The periodic snapshot refresh delivers the decremented consumables at
	// the new revision; no second consume request appears.
	time.Sleep(160 * time.Millisecond)
	fake.mu.Lock()
	if fake.consumeCalls != 1 || fake.badSigs != 0 {
		t.Fatalf("unexpected extra consume calls=%d badSigs=%d", fake.consumeCalls, fake.badSigs)
	}
	fake.mu.Unlock()
	t.Logf("consume accepted: event=%s remaining=%d revision=%d", req.EventID, remaining, rev)

	// --- Rejected first, accepted on retry: rollback restores the charge and
	// cooldown so the second press casts again; only the retry consumes.
	fake2 := &consumeFakeNakama{key: testKey, consumables: [2]int{1, 0}, revision: 1, rejectNext: true}
	fx2 := startConsumeZone(t, fake2, nil)
	b2 := joinSnapAccount(t, fx2, "u5", "c5", "Retryer", "cr5")
	waitFakeCondition(t, 3*time.Second, "retry snapshot", func() bool {
		fake2.mu.Lock()
		defer fake2.mu.Unlock()
		return fake2.snapCalls >= 1
	})
	time.Sleep(100 * time.Millisecond)
	pressed2 := false
	_, _ = driveRichBot(t, b2, 0, 3*time.Second,
		func(snap protocol.Snapshot, _ protocol.EntityRecord, _ bool) botInput {
			btn := uint16(0)
			if !pressed2 {
				pressed2 = true
				btn = protocol.BtnConsum1
			}
			return botInput{buttons: btn}
		},
		func(_ protocol.Snapshot, _ []protocol.Event) bool {
			fake2.mu.Lock()
			defer fake2.mu.Unlock()
			return fake2.consumeCalls >= 1
		})
	waitFakeCondition(t, 3*time.Second, "rejected consume request", func() bool {
		fake2.mu.Lock()
		defer fake2.mu.Unlock()
		return fake2.consumeCalls >= 1
	})
	fake2.mu.Lock()
	firstRemaining := fake2.consumables[0]
	fake2.mu.Unlock()
	if firstRemaining != 1 {
		t.Fatalf("rejected consume removed an item: remaining=%d", firstRemaining)
	}
	// Wait for the rollback to apply (rearm 6 ticks) and press again.
	time.Sleep(180 * time.Millisecond)
	pressed2 = false
	_, _ = driveRichBot(t, b2, 0, 3*time.Second,
		func(snap protocol.Snapshot, _ protocol.EntityRecord, _ bool) botInput {
			btn := uint16(0)
			if !pressed2 {
				pressed2 = true
				btn = protocol.BtnConsum1
			}
			return botInput{buttons: btn}
		},
		func(_ protocol.Snapshot, _ []protocol.Event) bool {
			fake2.mu.Lock()
			defer fake2.mu.Unlock()
			return fake2.consumeCalls >= 2
		})
	waitFakeCondition(t, 3*time.Second, "retry consume request", func() bool {
		fake2.mu.Lock()
		defer fake2.mu.Unlock()
		return fake2.consumeCalls >= 2
	})
	fake2.mu.Lock()
	defer fake2.mu.Unlock()
	if len(fake2.requests) != 2 || fake2.requests[0].EventID == fake2.requests[1].EventID {
		t.Fatalf("retry requests = %+v, want two distinct event ids", fake2.requests)
	}
	if fake2.consumables[0] != 0 || fake2.revision != 2 || fake2.badSigs != 0 {
		t.Fatalf("retry final state: consumables=%v revision=%d badSigs=%d",
			fake2.consumables, fake2.revision, fake2.badSigs)
	}
	t.Logf("consume rollback retry: first=%s (rejected) second=%s (accepted), remaining=0",
		fake2.requests[0].EventID, fake2.requests[1].EventID)
}
