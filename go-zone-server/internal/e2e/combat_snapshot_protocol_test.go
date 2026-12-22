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

// M6-4 §E real-UDP acceptance: the zone fetches the authoritative combat
// snapshot from Nakama's signed RPC on a background worker, applies it to
// the joining player without any IO in Step, and periodic refresh picks up
// newer revisions (level/equipment changes). Two characters with the same
// display name are isolated by (user, character, charref).

type snapNakama struct {
	key []byte

	mu       sync.Mutex
	calls    map[string]int
	requests []combatsnap.Request
	badSigs  int
	auths    int
	upgrade  bool // u1: false -> revision 5 (+25%), true -> revision 6 (+50%)
}

func newSnapNakama(key []byte) *snapNakama {
	return &snapNakama{key: key, calls: map[string]int{}}
}

func (s *snapNakama) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/v2/account/authenticate/device":
		s.mu.Lock()
		s.auths++
		s.mu.Unlock()
		_, _ = io.WriteString(w, `{"token":"snap-token"}`)
	case "/v2/rpc/" + combatsnap.RPCID:
		if r.Header.Get("Authorization") != "Bearer snap-token" {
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
		s.mu.Lock()
		if !combatsnap.VerifyRequest(req, s.key) {
			s.badSigs++
			s.mu.Unlock()
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		key := req.UserID + "|" + req.CharacterID
		s.calls[key]++
		upgrade := s.upgrade
		s.requests = append(s.requests, req)
		s.mu.Unlock()

		var snap combatsnap.Snapshot
		switch key {
		case "u1|c1":
			// Before the test flips upgrade: revision 5, +25% damage.
			// After: revision 6, +50% damage.
			if !upgrade {
				snap = combatsnap.Snapshot{
					Format: 1, UserID: "u1", CharacterID: "c1", CharRef: "cr1",
					Name: "Twin", Realm: 1, Level: 2, Revision: 5, UpdatedAt: 1700000000,
					PrimaryWeapon: 6, AltWeapon: 1,
					Stats: combatsnap.Stats{PhysicalArmor: 484, ElementalArmor: 493, DamageScale: 1.25, Level: 2},
				}
			} else {
				snap = combatsnap.Snapshot{
					Format: 1, UserID: "u1", CharacterID: "c1", CharRef: "cr1",
					Name: "Twin", Realm: 1, Level: 3, Revision: 6, UpdatedAt: 1700000100,
					PrimaryWeapon: 6, AltWeapon: 1,
					Stats: combatsnap.Stats{PhysicalArmor: 484, ElementalArmor: 493, DamageScale: 1.5, Level: 3},
				}
			}
		case "u2|c2":
			snap = combatsnap.Snapshot{
				Format: 1, UserID: "u2", CharacterID: "c2", CharRef: "cr2",
				Name: "Twin", Realm: 1, Level: 1, Revision: 1, UpdatedAt: 1700000000,
				PrimaryWeapon: 6, AltWeapon: 0,
				Stats: combatsnap.Stats{PhysicalArmor: 393, ElementalArmor: 347, DamageScale: 1.0, Level: 1},
			}
		case "u3|c3":
			snap = combatsnap.Snapshot{
				Format: 1, UserID: "u3", CharacterID: "c3", CharRef: "cr3",
				Name: "BowTwin", Realm: 1, Level: 1, Revision: 1, UpdatedAt: 1700000000,
				PrimaryWeapon: 1, AltWeapon: 0,
				Stats: combatsnap.Stats{PhysicalArmor: 393, ElementalArmor: 347, DamageScale: 1.0, Level: 1},
			}
		default:
			http.NotFound(w, r)
			return
		}
		inner, _ := json.Marshal(snap)
		env, _ := json.Marshal(map[string]string{"payload": string(inner)})
		_, _ = w.Write(env)
	default:
		http.NotFound(w, r)
	}
}

func joinSnapAccount(t *testing.T, fx *zoneFixture, userID, characterID, name, charRef string) *bot {
	t.Helper()
	b := newBotMode(t, fx.addr, true)
	if err := b.auth(ticketAccount(t, userID, characterID, name, charRef, "vado_gris", 1, time.Now().Add(30*time.Second).Unix())); err != nil {
		t.Fatal(err)
	}
	if _, err := b.waitWelcome(2 * time.Second); err != nil {
		t.Fatalf("%s welcome: %v", name, err)
	}
	if err := b.ready(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.waitSpawnNamed(name, 2*time.Second); err != nil {
		t.Fatalf("%s spawn: %v", name, err)
	}
	if _, err := b.waitSnapshotAfter(0, 2*time.Second); err != nil {
		t.Fatalf("%s snapshot: %v", name, err)
	}
	return b
}

func startSnapshotZone(t *testing.T, adapterHook func(*game.Adapter)) *zoneFixture {
	t.Helper()
	tx, err := transport.ListenUDP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	metrics := zone.NewMetrics()
	world := game.NewWorld(game.VadoCourtyard())
	dummy := world.SpawnDummy(game.VadoDummyPos(), math.Pi, 0)
	dummy.MaxHealth, dummy.Health = 3000, 3000 // test fixture: room for several hits
	// Single spawn point in front of the dummy (both test characters must
	// be within sword range; the production zone keeps the full table).
	adapter := game.NewAdapter(world, []game.SpawnPoint{game.VadoSpawns()[0]})
	if adapterHook != nil {
		adapterHook(adapter)
	}
	actor := zone.NewActor(zone.Config{
		ZoneID: "vado_gris", TickRate: 60, MaxSessions: 16,
		Verifier: auth.NewVerifier(testKey, "vado_gris"), Metrics: metrics,
	}, adapter, tx)
	stop := make(chan struct{})
	var once sync.Once
	stopFn := func() { once.Do(func() { close(stop); _ = tx.Close() }) }
	go zone.ReadLoop(tx, actor, stop)
	go actor.Run(stop)
	t.Cleanup(stopFn)
	return &zoneFixture{addr: tx.LocalAddr(), metrics: metrics, wire: tx, world: world, actor: actor, stop: stopFn}
}

func waitNewHit(t *testing.T, b *bot, from int, target uint16, timeout time.Duration) protocol.Event {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		for i := from; i < len(b.events); i++ {
			e := b.events[i]
			if e.Kind == protocol.EventHit && e.Target == target && e.Attacker != 0 {
				b.mu.Unlock()
				return e
			}
		}
		b.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	b.mu.Lock()
	for i := from; i < len(b.events); i++ {
		e := b.events[i]
		t.Logf("event[%d]: kind=%d atk=%d tgt=%d amt=%d aid=%d", i, e.Kind, e.Attacker, e.Target, e.Amount, e.AttackID)
	}
	b.mu.Unlock()
	t.Fatalf("no new hit event after index %d (target %d)", from, target)
	return protocol.Event{}
}

func eventCount(b *bot) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.events)
}

func TestCombatSnapshotProtocolJoinRefreshAndIsolation(t *testing.T) {
	fake := newSnapNakama(testKey)
	srv := httptest.NewServer(fake)
	defer srv.Close()

	type snapApplied struct {
		who string
		rev int64
	}
	appliedCh := make(chan snapApplied, 64)
	waitApplied := func(who string, minRev int64) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			select {
			case a := <-appliedCh:
				if a.who == who && a.rev >= minRev {
					return
				}
			case <-time.After(time.Until(deadline)):
				t.Fatalf("snapshot %s rev>=%d not delivered", who, minRev)
			}
		}
	}
	var fetcher *combatsnap.Fetcher
	fx := startSnapshotZone(t, func(adapter *game.Adapter) {
		fetcher = combatsnap.NewFetcher(srv.URL, "defaultkey", testKey, nil)
		fetcher.Every = 40 * time.Millisecond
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
				Stats: game.CombatStats{
					PhysicalArmor: snap.Stats.PhysicalArmor, ElementalArmor: snap.Stats.ElementalArmor,
					Resistances: snap.Stats.Resistances, DamageScale: snap.Stats.DamageScale,
					Level: snap.Stats.Level,
				},
			})
			appliedCh <- snapApplied{who: snap.UserID + "|" + snap.CharacterID, rev: snap.Revision}
		}
		adapter.SetCombatSnapshotHook(func(tg game.CombatSnapshotTarget) {
			fetcher.Request(combatsnap.Target{NetID: tg.NetID, UserID: tg.UserID,
				CharacterID: tg.CharacterID, CharRef: tg.CharRef})
		})
		fetcher.Start()
	})
	defer fetcher.Stop()

	// Character 1 joins: the join hook triggers the signed fetch and the
	// fetched snapshot is queued for the next Step.
	a := joinSnapAccount(t, fx, "u1", "c1", "Twin", "cr1")
	waitApplied("u1|c1", 5)
	time.Sleep(60 * time.Millisecond) // let a Step apply the queued snapshot

	// Dummy is the non-player entity in the snapshot.
	var dummyID uint16
	if _, err := a.waitSnapshotAfter(0, 2*time.Second); err != nil {
		t.Fatalf("first snapshot: %v", err)
	}
	a.mu.Lock()
	snap := a.lastSnap
	a.mu.Unlock()
	for _, rec := range snap.Entities {
		if rec.Flags&protocol.EntFlagPlayer == 0 {
			dummyID = rec.NetID
		}
	}
	if dummyID == 0 {
		t.Fatal("dummy missing from snapshot")
	}

	// First hit: sword_light_1 90 * 1.25 damage scale = 112.5 -> 113.
	// The fake still serves revision 5 until the test flips upgrade.
	base := eventCount(a)
	sendTap(t, a, time.Now().Add(700*time.Millisecond), 3, nil)
	hit := waitNewHit(t, a, base, dummyID, 2*time.Second)
	time.Sleep(150 * time.Millisecond) // light_1 recovery finishes after the tap loop
	if hit.Amount != 113 {
		t.Fatalf("first hit amount = %d, want 113 (snapshot damage scale 1.25)", hit.Amount)
	}
	if hit.AttackID != 12 {
		t.Fatalf("first hit attack id = %d, want 12 sword_light_1", hit.AttackID)
	}

	// Flip the fake to revision 6 (damage scale 1.5) and wait for the
	// periodic refresh to deliver it; the next hit is 90 * 1.5 = 135.
	// The dummy has 3000 HP so no lethal clamp.
	fake.mu.Lock()
	beforeCalls := fake.calls["u1|c1"]
	fake.upgrade = true
	fake.mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for {
		fake.mu.Lock()
		n := fake.calls["u1|c1"]
		fake.mu.Unlock()
		if n > beforeCalls {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("periodic snapshot refresh did not happen")
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitApplied("u1|c1", 6)
	time.Sleep(120 * time.Millisecond)
	base = eventCount(a)
	sendTap(t, a, time.Now().Add(700*time.Millisecond), 3, nil)
	hit2 := waitNewHit(t, a, base, dummyID, 2*time.Second)
	time.Sleep(150 * time.Millisecond)
	if hit2.Amount != 135 {
		t.Fatalf("refreshed hit amount = %d, want 135 (revision 6 damage scale 1.5)", hit2.Amount)
	}

	// Same display name, different character: its snapshot is independent
	// (damage scale 1.0 -> 90) and the fake saw the exact signed identities.
	b := joinSnapAccount(t, fx, "u2", "c2", "Twin", "cr2")
	waitApplied("u2|c2", 1)
	time.Sleep(60 * time.Millisecond)
	// The second character's snapshot carries damage scale 1.0 (revision 1)
	// and is independent of the first character's revision 6: its hit on
	// the same dummy deals the plain 90.
	base = eventCount(b)
	sendTap(t, b, time.Now().Add(700*time.Millisecond), 3, nil)
	hitB := waitNewHit(t, b, base, dummyID, 2*time.Second)
	if hitB.Amount != 90 {
		t.Fatalf("same-name second character hit = %d, want 90 (damage scale 1.0)", hitB.Amount)
	}
	fake.mu.Lock()
	badSigs, auths := fake.badSigs, fake.auths
	reqs := append([]combatsnap.Request(nil), fake.requests...)
	fake.mu.Unlock()
	if badSigs != 0 || auths != 1 {
		t.Fatalf("fake auths=%d badSigs=%d", auths, badSigs)
	}
	seen := map[string]combatsnap.Request{}
	for _, r := range reqs {
		seen[r.UserID+"|"+r.CharacterID] = r
	}
	if r, ok := seen["u1|c1"]; !ok || r.CharRef != "cr1" {
		t.Fatalf("u1 request = %+v", r)
	}
	if r, ok := seen["u2|c2"]; !ok || r.CharRef != "cr2" {
		t.Fatalf("u2 request = %+v", r)
	}
	if fetcher == nil {
		t.Fatal("fetcher not created")
	}
	req, app, drop, fail := fetcher.Stats()
	if req < 3 || app < 3 || drop != 0 || fail != 0 {
		t.Fatalf("fetcher stats requested=%d applied=%d dropped=%d failed=%d", req, app, drop, fail)
	}
	t.Logf("snapshot protocol: hit1=%d hit2=%d hitB=%d requests=%d applied=%d auths=%d",
		hit.Amount, hit2.Amount, hitB.Amount, req, app, auths)
}
