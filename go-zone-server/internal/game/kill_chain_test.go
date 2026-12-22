package game

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/reward"
	"github.com/tangfire/tickfire/protocol"
)

// M6-3C §F: the kill → contribution → eligibility → settlement request →
// quest progress → player-state chain through the production combat entry
// (World.Step / applyHit → onNPCKill → InstallKillRewardSink → reward.Settler).
//
// Layering: the zone side is production code. The Nakama side below is an
// HTTP CONTRACT FAKE (in-process httptest server) that implements the
// settle_combat / progress_event wire contract (signature check, idempotent
// grant/event application, per-character XP/gold/quest counters) — it is NOT
// a real Nakama database. The production Nakama handlers are exercised
// separately by the nakama-server module's own in-memory tests; real DB
// persistence requires Docker/Nakama, which is unavailable in this run.

var killTestKey = []byte("shared-zone-key-0123456789abcdef")

func discardLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func charKey(userID, characterID string) string { return userID + "\x00" + characterID }

// fakeNakama is the HTTP contract fake: it verifies the HMAC signatures the
// same way Nakama's settle_combat/progress_event do, applies grants and
// quest events idempotently per character, and injects faults on demand.
type fakeNakama struct {
	mu          sync.Mutex
	key         []byte
	auths       int
	settleCalls int
	eventCalls  int
	invalidSigs int
	duplicates  int
	applied     map[string]bool
	xp, gold    map[string]int64
	quest       map[string]map[string]int // charKey -> target -> count
	eventSeen   map[string]map[string]bool
	grants      []reward.Grant
	events      map[string]reward.GameplayEvent

	// fault injection
	failSettleOnce map[string]int  // grant id -> remaining 500s before applying
	rejectSettle   map[string]int  // grant id -> remaining 4xx rejects
	rejectEvent    map[string]int  // event id -> remaining 4xx rejects
	partialEvent   map[string]bool // event id: apply the first participant, then 500
}

func newFakeNakama(key []byte) *fakeNakama {
	return &fakeNakama{
		key: key, applied: map[string]bool{},
		xp: map[string]int64{}, gold: map[string]int64{},
		quest:          map[string]map[string]int{},
		eventSeen:      map[string]map[string]bool{},
		events:         map[string]reward.GameplayEvent{},
		failSettleOnce: map[string]int{}, rejectSettle: map[string]int{},
		rejectEvent: map[string]int{}, partialEvent: map[string]bool{},
	}
}

func (f *fakeNakama) applyEventLocked(e reward.GameplayEvent, limit int) int {
	seen := f.eventSeen[e.EventID]
	if seen == nil {
		seen = map[string]bool{}
		f.eventSeen[e.EventID] = seen
	}
	n := 0
	for i, p := range e.Participants {
		if limit >= 0 && i >= limit {
			break
		}
		k := charKey(p.UserID, p.CharacterID)
		if seen[k] {
			continue
		}
		seen[k] = true
		if f.quest[k] == nil {
			f.quest[k] = map[string]int{}
		}
		f.quest[k][e.Target]++
		n++
	}
	f.events[e.EventID] = e
	return n
}

func (f *fakeNakama) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/v2/account/authenticate/device"):
		f.mu.Lock()
		f.auths++
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{"token":"tok"}`)
	case strings.HasPrefix(r.URL.Path, "/v2/rpc/settle_combat"):
		raw, _ := io.ReadAll(r.Body)
		var wrapped string
		if err := json.Unmarshal(raw, &wrapped); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var g reward.Grant
		if err := json.Unmarshal([]byte(wrapped), &g); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.settleCalls++
		if g.Sig != reward.Sign(g, f.key) {
			f.invalidSigs++
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if f.rejectSettle[g.GrantID] > 0 {
			f.rejectSettle[g.GrantID]--
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if f.failSettleOnce[g.GrantID] > 0 {
			f.failSettleOnce[g.GrantID]--
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if f.applied[g.GrantID] {
			f.duplicates++
			_, _ = io.WriteString(w, `{"payload":"{\"applied\":false,\"duplicate\":true}"}`)
			return
		}
		f.applied[g.GrantID] = true
		k := charKey(g.UserID, g.CharacterID)
		f.xp[k] += g.XP
		f.gold[k] += g.Gold
		f.grants = append(f.grants, g)
		_, _ = io.WriteString(w, `{"payload":"{\"applied\":true}"}`)
	case strings.HasPrefix(r.URL.Path, "/v2/rpc/progress_event"):
		raw, _ := io.ReadAll(r.Body)
		var wrapped string
		if err := json.Unmarshal(raw, &wrapped); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var e reward.GameplayEvent
		if err := json.Unmarshal([]byte(wrapped), &e); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.eventCalls++
		if e.Sig != reward.SignGameplay(e, f.key) {
			f.invalidSigs++
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if f.rejectEvent[e.EventID] > 0 {
			f.rejectEvent[e.EventID]--
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if f.partialEvent[e.EventID] {
			delete(f.partialEvent, e.EventID)
			f.applyEventLocked(e, 1) // first participant written, then the write fails
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		n := f.applyEventLocked(e, -1)
		_, _ = fmt.Fprintf(w, `{"payload":"{\"applied\":%d}"}`, n)
	default:
		http.NotFound(w, r)
	}
}

// waitFake polls the fake state until cond holds (the settler posts from its
// background worker); cond runs with the fake lock held.
func waitFake(t *testing.T, f *fakeNakama, timeout time.Duration, what string, cond func(*fakeNakama) bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		f.mu.Lock()
		ok := cond(f)
		f.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			f.mu.Lock()
			t.Fatalf("timed out waiting for %s (grants=%d events=%d settleCalls=%d eventCalls=%d dupes=%d auths=%d invalidSigs=%d)",
				what, len(f.grants), len(f.events), f.settleCalls, f.eventCalls, f.duplicates, f.auths, f.invalidSigs)
			f.mu.Unlock()
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// startKillSink wires the production sink (InstallKillRewardSink) to a fake
// Nakama HTTP contract server and a real reward.Settler worker.
func startKillSink(t *testing.T, w *World, party bool, rosters func() [][]string) (*fakeNakama, *reward.Settler) {
	t.Helper()
	fake := newFakeNakama(killTestKey)
	srv := httptest.NewServer(fake)
	settler := reward.NewSettler(srv.URL, "defaultkey", killTestKey, "vado_gris", discardLog())
	settler.Start()
	w.InstallKillRewardSink(settler, "vado_gris", party, rosters, discardLog())
	t.Cleanup(func() {
		settler.Stop()
		srv.Close()
	})
	return fake, settler
}

func identify(e *Entity, ref, user, char string) *Entity {
	e.CharRef, e.UserID, e.CharacterID = ref, user, char
	return e
}

func highHealth(e *Entity) *Entity {
	e.MaxHealth, e.Health = 1_000_000, 1_000_000
	return e
}

// scriptedPartyInputs drives scripted players through real World.Step
// inputs: approach the living Ford Captain (else the nearest living NPC),
// face it, and tap PRIMARY every 18 ticks when within melee range. A tap
// (one real tick) keeps the sword light: holding would charge the heavy.
func scriptedPartyInputs(w *World, players []*Entity, tick uint32) map[uint16]Input {
	in := map[uint16]Input{}
	var target *Entity
	best := math.Inf(1)
	for _, id := range w.order {
		e := w.entities[id]
		if e.Type != EntityNpc || e.Dead {
			continue
		}
		if e.Name == "Ford Captain" || e.Name == "Garrison Captain" {
			target = e
			break
		}
		if d := horizontalDist(e.Char.Pos, players[0].Char.Pos); d < best {
			best = d
			target = e
		}
	}
	if target == nil {
		return in
	}
	for _, p := range players {
		if p.Dead {
			continue
		}
		pos, tpos := p.Char.Pos, target.Char.Pos
		dist := horizontalDist(pos, tpos)
		yaw := yawToward(pos, tpos)
		// Keep a fighting distance: the boss's attacks lunge forward (the
		// crush 2 m/s over its 1 s windup), so a target hugged against the
		// boss is passed through instead of hit. Approach above 3 m, back
		// off below 2.5 m, tap PRIMARY inside sword reach (3 m).
		var mv int8
		if dist > 3.0 {
			mv = 127
		} else if dist < 2.5 {
			mv = -127
		}
		var btn uint16
		if dist <= 2.95 && tick%18 == uint32(p.NetID)%18 {
			btn = btnPrimary
		}
		in[p.NetID] = Input{Tick: tick, MoveY: mv, Yaw: quantizeYaw(yaw), Buttons: btn}
	}
	return in
}

// TestKillChainFullBusinessFlow walks the whole business flow through the
// production combat entry: enter → detect (ALERT) → chase/COMBAT → fight →
// captain special (crush) → half-health reinforcements → kill → contribution
// → party reward intents → signed HTTP settlement → quest progress event →
// player state → corpse removal (300) → respawn (400, new body) → second
// life kill settles again.
func TestKillChainFullBusinessFlow(t *testing.T) {
	w := NewWorld(DefaultArena())
	w.InstanceID = "vado-test#1"
	capDef := FordCaptain()
	// Test fixture: a 4000 HP captain survives long enough for the crush
	// (third attack) and the half-health call (<= 2000) before the scripted
	// players kill it; RespawnTicks 400 puts the new body past the 300-tick
	// corpse window. Reward amounts still come from reward.ForVictim by name.
	capDef.MaxHealth = 4000
	capDef.RespawnTicks = 400
	cap := w.SpawnNpc("Ford Captain", capDef, Vec3{0, 0, 0}, 0, 0)
	// The Captain only calls its adds while a living companion remains: the
	// companion is tanky so stray sword swings during the scripted fight do
	// not kill it before the half-health threshold.
	compDef := forcedNpcDef(HollowGuard(), "light", 2000)
	compDef.MaxHealth = 100000
	companion := w.SpawnNpc("Hollow Guard", compDef, Vec3{6, 0, 6}, 0, 0)
	a := highHealth(identify(w.SpawnPlayer("Alice", SideVardheim, Vec3{-0.8, 0, -3.5}, math.Pi, 0), "cr_a", "u_a", "c_a"))
	b := highHealth(identify(w.SpawnPlayer("Bob", SideVardheim, Vec3{0.8, 0, -3.5}, math.Pi, 0), "cr_b", "u_b", "c_b"))
	fake, _ := startKillSink(t, w, true /* opt-in party path */, func() [][]string {
		return [][]string{{"cr_a", "cr_b"}}
	})
	w.DrainEvents()

	firstCapID := cap.NetID
	var firstDeathTick uint32
	var sawAlert, sawCombat, sawCrush bool
	addsSpawned := map[uint16]bool{}
	for tick := uint32(1); tick <= 8000 && !cap.Dead; tick++ {
		w.Step(tick, scriptedPartyInputs(w, []*Entity{a, b}, tick))
		for _, ev := range w.DrainEvents() {
			switch ev.Kind {
			case protocol.EventHit:
				if ev.Attacker == cap.NetID && ev.AttackID == uint32(AttackIDNpcCaptainCrush) {
					sawCrush = true
				}
			case protocol.EventSpawn:
				if ev.Name == "Hollow Guard" && ev.Target != companion.NetID && tick > 1 {
					addsSpawned[ev.Target] = true
				}
			case protocol.EventDeath:
				if ev.Target == firstCapID {
					firstDeathTick = tick
				}
			}
		}
		if cap.Npc.State == NpcAlert {
			sawAlert = true
		}
		if cap.Npc.State == NpcCombat {
			sawCombat = true
		}
	}
	if !cap.Dead {
		t.Fatalf("captain not killed by the scripted fight: health=%d state=%v adds=%d",
			cap.Health, cap.Npc.State, len(addsSpawned))
	}
	if !sawAlert || !sawCombat {
		t.Fatalf("state chain incomplete: alert=%v combat=%v", sawAlert, sawCombat)
	}
	if !sawCrush {
		t.Fatal("the captain never landed its special crush")
	}
	if len(addsSpawned) != 2 {
		t.Fatalf("half-health reinforcements spawned = %d, want 2", len(addsSpawned))
	}
	// First kill settled: two grants for the captain life (both contributors)
	// + one kill_npc quest event with both participants. Adds killed by the
	// same swings settle as their own Hollow Guard kills and do not interfere.
	countGrants := func(f *fakeNakama, eventID string) int {
		n := 0
		for _, g := range f.grants {
			if strings.HasPrefix(g.GrantID, eventID+":") {
				n++
			}
		}
		return n
	}
	wantEventID := fmt.Sprintf("kill:vado-test#1#%d#0:%d", firstCapID, firstDeathTick)
	waitFake(t, fake, 6*time.Second, "first kill settlement", func(f *fakeNakama) bool {
		_, hasEvent := f.events[wantEventID]
		return countGrants(f, wantEventID) == 2 && hasEvent
	})
	fake.mu.Lock()
	if fake.invalidSigs != 0 {
		t.Fatalf("invalid signatures posted: %d", fake.invalidSigs)
	}
	ka, kb := charKey("u_a", "c_a"), charKey("u_b", "c_b")
	gotRefs := map[string]bool{}
	for _, g := range fake.grants {
		if !strings.HasPrefix(g.GrantID, wantEventID+":") {
			continue
		}
		if g.XP != 400 || g.Gold != 50 {
			t.Fatalf("captain grant = %+v, want Ford Captain 400/50", g)
		}
		switch g.GrantID {
		case wantEventID + ":cr_a":
			if g.UserID != "u_a" || g.CharacterID != "c_a" {
				t.Fatalf("grant %s identity = %s/%s", g.GrantID, g.UserID, g.CharacterID)
			}
			gotRefs["cr_a"] = true
		case wantEventID + ":cr_b":
			if g.UserID != "u_b" || g.CharacterID != "c_b" {
				t.Fatalf("grant %s identity = %s/%s", g.GrantID, g.UserID, g.CharacterID)
			}
			gotRefs["cr_b"] = true
		default:
			t.Fatalf("unexpected captain grant id %q", g.GrantID)
		}
	}
	if len(gotRefs) != 2 {
		t.Fatalf("captain grant recipients = %v, want cr_a and cr_b", gotRefs)
	}
	ev := fake.events[wantEventID]
	if ev.Type != "kill_npc" || ev.Target != "Ford Captain" || len(ev.Participants) != 2 {
		t.Fatalf("quest event = %+v, want kill_npc Ford Captain with 2 participants", ev)
	}
	if fake.quest[ka]["Ford Captain"] != 1 || fake.quest[kb]["Ford Captain"] != 1 {
		t.Fatalf("quest counts after first kill: a=%d b=%d, want 1/1",
			fake.quest[ka]["Ford Captain"], fake.quest[kb]["Ford Captain"])
	}
	fake.mu.Unlock()

	// Corpse removal at CORPSE_TICKS (300) and respawn at the spawner clock
	// (400): a NEW body (new net id) with full health.
	corpseAt := firstDeathTick + NpcCorpseTicks
	for w.Tick < corpseAt-1 {
		w.Step(w.Tick+1, map[uint16]Input{})
		w.DrainEvents()
	}
	w.Step(corpseAt, map[uint16]Input{})
	var sawDespawn bool
	for _, ev := range w.DrainEvents() {
		if ev.Kind == protocol.EventDespawn && ev.Target == firstCapID {
			sawDespawn = true
		}
	}
	if !sawDespawn {
		t.Fatalf("no DESPAWN for the captain corpse at tick %d", corpseAt)
	}
	if w.Entity(firstCapID) != nil {
		t.Fatal("captain corpse still present at tick 300")
	}
	respawnAt := firstDeathTick + 400
	for w.Tick < respawnAt {
		w.Step(w.Tick+1, map[uint16]Input{})
		w.DrainEvents()
	}
	var cap2 *Entity
	var spawnTick uint32
	for _, e := range w.Entities() {
		if e.Type == EntityNpc && e.Name == "Ford Captain" && !e.Dead {
			cap2 = e
			spawnTick = e.SpawnTick
		}
	}
	if cap2 == nil || cap2.NetID == firstCapID {
		t.Fatalf("no fresh captain body after respawn: cap2=%v (old id %d)", cap2, firstCapID)
	}
	if spawnTick != respawnAt || cap2.Health != cap2.MaxHealth || cap2.MaxHealth != 4000 {
		t.Fatalf("respawned captain: spawnTick=%d (want %d) health=%d max=%d",
			spawnTick, respawnAt, cap2.Health, cap2.MaxHealth)
	}

	// Second life: the scripted fight kills the fresh captain; the settlement
	// uses a NEW event id (new net id) and pays the party again.
	var secondDeathTick uint32
	var secondKiller uint16
	for tick := w.Tick + 1; tick <= respawnAt+8000 && !cap2.Dead; tick++ {
		w.Step(tick, scriptedPartyInputs(w, []*Entity{a, b}, tick))
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventDeath && ev.Target == cap2.NetID {
				secondDeathTick = ev.Tick
				secondKiller = ev.Killer
			}
		}
	}
	if !cap2.Dead || secondDeathTick == 0 {
		t.Fatalf("second life captain not killed: dead=%v tick=%d health=%d", cap2.Dead, secondDeathTick, cap2.Health)
	}
	secondEventID := fmt.Sprintf("kill:vado-test#1#%d#0:%d", cap2.NetID, secondDeathTick)
	if secondEventID == wantEventID {
		t.Fatal("second life reused the first event id")
	}
	waitFake(t, fake, 6*time.Second, "second life settlement", func(f *fakeNakama) bool {
		_, hasEvent := f.events[secondEventID]
		return countGrants(f, secondEventID) == 2 && hasEvent
	})
	sumCaptainGrants := func(f *fakeNakama, user, char string) (int64, int64) {
		var xp, gold int64
		for _, g := range f.grants {
			if g.UserID != user || g.CharacterID != char {
				continue
			}
			if strings.HasPrefix(g.GrantID, wantEventID+":") || strings.HasPrefix(g.GrantID, secondEventID+":") {
				xp += g.XP
				gold += g.Gold
			}
		}
		return xp, gold
	}
	fake.mu.Lock()
	if fake.quest[ka]["Ford Captain"] != 2 || fake.quest[kb]["Ford Captain"] != 2 {
		t.Fatalf("quest counts after second kill: a=%d b=%d, want 2/2",
			fake.quest[ka]["Ford Captain"], fake.quest[kb]["Ford Captain"])
	}
	if xp, gold := sumCaptainGrants(fake, "u_a", "c_a"); xp != 800 || gold != 100 {
		t.Fatalf("a captain rewards over two lives = %d/%d, want 800/100", xp, gold)
	}
	if xp, gold := sumCaptainGrants(fake, "u_b", "c_b"); xp != 800 || gold != 100 {
		t.Fatalf("b captain rewards over two lives = %d/%d, want 800/100", xp, gold)
	}
	if _, ok := fake.events[secondEventID]; !ok {
		t.Fatalf("second life event id %q missing", secondEventID)
	}
	dupesBefore := fake.duplicates
	fake.mu.Unlock()

	// A duplicated kill callback (same victim/tick) reuses the ids: the fake
	// dedupes and nothing is paid or counted twice.
	w.onNPCKill(w.Entity(secondKiller), cap2, secondDeathTick)
	waitFake(t, fake, 4*time.Second, "duplicate kill dedupe", func(f *fakeNakama) bool {
		return f.duplicates >= dupesBefore+2
	})
	fake.mu.Lock()
	if xp, gold := sumCaptainGrants(fake, "u_a", "c_a"); xp != 800 || gold != 100 {
		t.Fatalf("duplicate kill double settled a: %d/%d", xp, gold)
	}
	if xp, gold := sumCaptainGrants(fake, "u_b", "c_b"); xp != 800 || gold != 100 {
		t.Fatalf("duplicate kill double settled b: %d/%d", xp, gold)
	}
	if fake.quest[ka]["Ford Captain"] != 2 || fake.quest[kb]["Ford Captain"] != 2 {
		t.Fatalf("duplicate kill advanced quests: a=%d b=%d",
			fake.quest[ka]["Ford Captain"], fake.quest[kb]["Ford Captain"])
	}
	fake.mu.Unlock()
	t.Logf("full chain: firstDeath=%d secondDeath=%d firstEvent=%s secondEvent=%s grants=%d dupes=%d",
		firstDeathTick, secondDeathTick, wantEventID, secondEventID, len(fake.grants), fake.duplicates)
}

// TestKillChainDefaultPathSingleKillerAndDuplicate: the DEFAULT wiring (party
// flag off) keeps the original single-killer behavior: only the killer is
// paid and appears in the quest event, even when a second player contributed.
func TestKillChainDefaultPathSingleKillerAndDuplicate(t *testing.T) {
	w := NewWorld(DefaultArena())
	w.InstanceID = "vado-test#2"
	guard := w.SpawnNpc("Hollow Guard", HollowGuard(), Vec3{0, 0, 0}, 0, 0)
	a := highHealth(identify(w.SpawnPlayer("Alice", SideVardheim, Vec3{-0.8, 0, -2.5}, math.Pi, 0), "cr_a", "u_a", "c_a"))
	b := highHealth(identify(w.SpawnPlayer("Bob", SideVardheim, Vec3{0.8, 0, -2.5}, math.Pi, 0), "cr_b", "u_b", "c_b"))
	fake, _ := startKillSink(t, w, false /* production default */, nil)
	w.DrainEvents()
	var deathTick uint32
	var killer *Entity
	for tick := uint32(1); tick <= 4000 && !guard.Dead; tick++ {
		w.Step(tick, scriptedPartyInputs(w, []*Entity{a, b}, tick))
		for _, ev := range w.DrainEvents() {
			if ev.Kind == protocol.EventDeath && ev.Target == guard.NetID {
				deathTick = ev.Tick
				killer = w.Entity(ev.Killer)
			}
		}
	}
	if !guard.Dead || killer == nil {
		t.Fatalf("guard not killed by the duel: dead=%v killer=%v", guard.Dead, killer)
	}
	wantID := fmt.Sprintf("kill:vado_gris:%d:%d", deathTick, guard.NetID)
	waitFake(t, fake, 5*time.Second, "default-path settlement", func(f *fakeNakama) bool {
		return len(f.grants) == 1 && len(f.events) == 1
	})
	fake.mu.Lock()
	g := fake.grants[0]
	if g.GrantID != wantID || g.CharacterID != killer.CharacterID || g.UserID != killer.UserID ||
		g.XP != 40 || g.Gold != 2 {
		t.Fatalf("default grant = %+v, want id %q killer %s/%s 40/2", g, wantID, killer.UserID, killer.CharacterID)
	}
	ev := fake.events[wantID]
	if ev.Type != "kill_npc" || ev.Target != "Hollow Guard" || len(ev.Participants) != 1 ||
		ev.Participants[0].CharacterID != killer.CharacterID {
		t.Fatalf("default event = %+v, want single killer participant", ev)
	}
	killerKey := charKey(killer.UserID, killer.CharacterID)
	if fake.xp[killerKey] != 40 || fake.gold[killerKey] != 2 || fake.quest[killerKey]["Hollow Guard"] != 1 {
		t.Fatalf("killer state = (%d,%d,%d)", fake.xp[killerKey], fake.gold[killerKey], fake.quest[killerKey]["Hollow Guard"])
	}
	otherKey := charKey("u_a", "c_a")
	if killerKey == otherKey {
		otherKey = charKey("u_b", "c_b")
	}
	if fake.xp[otherKey] != 0 || fake.gold[otherKey] != 0 || fake.quest[otherKey]["Hollow Guard"] != 0 {
		t.Fatalf("non-killer was paid by the default path: %+v", fake.xp[otherKey])
	}
	fake.mu.Unlock()

	// Duplicate kill callback: same grant/event ids, no second settlement.
	dupesBefore := fake.duplicates
	w.onNPCKill(killer, guard, deathTick)
	waitFake(t, fake, 4*time.Second, "default-path duplicate dedupe", func(f *fakeNakama) bool {
		return f.duplicates >= dupesBefore+1
	})
	fake.mu.Lock()
	if fake.xp[killerKey] != 40 || fake.gold[killerKey] != 2 || fake.quest[killerKey]["Hollow Guard"] != 1 {
		t.Fatalf("duplicate callback double settled: %+v", fake.xp[killerKey])
	}
	fake.mu.Unlock()
}

// TestKillChainPartyContributionsIneligibleAndOffline covers differing
// contributions, sub-threshold and idle party members, an offline
// contributor and the unknown-identity abort under the opt-in party path.
func TestKillChainPartyContributionsIneligibleAndOffline(t *testing.T) {
	light := LightCombo[0] // 90 slash
	small := &AttackDef{Name: "small_test", BaseDamage: 10}
	lethal := &AttackDef{Name: "lethal_test", BaseDamage: 1000}

	t.Run("eligible direct contributors only", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		w.InstanceID = "vado-test#3"
		npc := w.SpawnNpc("Ford Captain", FordCaptain(), Vec3{0, 0, 0}, 0, 0)
		a := highHealth(identify(w.SpawnPlayer("A", SideVardheim, Vec3{1, 0, 0}, 0, 0), "cr_a", "u_a", "c_a"))
		b := highHealth(identify(w.SpawnPlayer("B", SideVardheim, Vec3{2, 0, 0}, 0, 0), "cr_b", "u_b", "c_b"))
		c := highHealth(identify(w.SpawnPlayer("C", SideVardheim, Vec3{3, 0, 0}, 0, 0), "cr_c", "u_c", "c_c"))
		highHealth(identify(w.SpawnPlayer("D", SideVardheim, Vec3{4, 0, 0}, 0, 0), "cr_d", "u_d", "c_d"))
		fake, _ := startKillSink(t, w, true, func() [][]string {
			return [][]string{{"cr_a", "cr_b", "cr_d"}}
		})
		w.DrainEvents()
		// A: 270 (three lights), B: 180 (two lights), C: 10 (below the 10%
		// threshold of 500 = 50, and not in the party), D: 0 (in the party,
		// never acted). A lands the lethal hit.
		w.applyHit(a, npc, light, 100)
		w.applyHit(b, npc, light, 101)
		w.applyHit(a, npc, light, 102)
		w.applyHit(b, npc, light, 103)
		w.applyHit(c, npc, small, 104)
		w.applyHit(a, npc, light, 105)
		if !npc.Dead || npc.Health != 0 {
			w.applyHit(a, npc, lethal, 106)
		}
		fake.mu.Lock()
		fake.mu.Unlock()
		waitFake(t, fake, 5*time.Second, "party settlement", func(f *fakeNakama) bool {
			return len(f.grants) == 2 && len(f.events) == 1
		})
		fake.mu.Lock()
		defer fake.mu.Unlock()
		chars := map[string]bool{}
		for _, g := range fake.grants {
			chars[g.CharacterID] = true
			if g.XP != 400 || g.Gold != 50 {
				t.Fatalf("grant %+v, want 400/50", g)
			}
			if !strings.Contains(g.GrantID, "cr_") {
				t.Fatalf("grant id %q not keyed by char ref", g.GrantID)
			}
		}
		if !chars["c_a"] || !chars["c_b"] || len(chars) != 2 {
			t.Fatalf("paid characters = %v, want only c_a and c_b", chars)
		}
		ka, kb, kc, kd := charKey("u_a", "c_a"), charKey("u_b", "c_b"), charKey("u_c", "c_c"), charKey("u_d", "c_d")
		if fake.xp[ka] != 400 || fake.xp[kb] != 400 || fake.xp[kc] != 0 || fake.xp[kd] != 0 {
			t.Fatalf("xp: a=%d b=%d c=%d d=%d", fake.xp[ka], fake.xp[kb], fake.xp[kc], fake.xp[kd])
		}
		if fake.quest[ka]["Ford Captain"] != 1 || fake.quest[kb]["Ford Captain"] != 1 ||
			fake.quest[kc]["Ford Captain"] != 0 || fake.quest[kd]["Ford Captain"] != 0 {
			t.Fatalf("quest counts: a=%d b=%d c=%d d=%d",
				fake.quest[ka]["Ford Captain"], fake.quest[kb]["Ford Captain"],
				fake.quest[kc]["Ford Captain"], fake.quest[kd]["Ford Captain"])
		}
	})

	t.Run("offline contributor dropped before the kill", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		w.InstanceID = "vado-test#4"
		npc := w.SpawnNpc("Ford Captain", FordCaptain(), Vec3{0, 0, 0}, 0, 0)
		a := highHealth(identify(w.SpawnPlayer("A", SideVardheim, Vec3{1, 0, 0}, 0, 0), "cr_a", "u_a", "c_a"))
		b := highHealth(identify(w.SpawnPlayer("B", SideVardheim, Vec3{2, 0, 0}, 0, 0), "cr_b", "u_b", "c_b"))
		fake, _ := startKillSink(t, w, true, func() [][]string {
			return [][]string{{"cr_a", "cr_b"}}
		})
		w.DrainEvents()
		w.applyHit(a, npc, light, 100)
		w.applyHit(b, npc, light, 101)
		w.applyHit(b, npc, light, 102)
		// B disconnects before the kill: not in the world any more.
		w.RemoveEntity(b.NetID, protocol.DespawnLeave)
		w.applyHit(a, npc, lethal, 103)
		waitFake(t, fake, 5*time.Second, "offline settlement", func(f *fakeNakama) bool {
			return len(f.grants) == 1 && len(f.events) == 1
		})
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if fake.grants[0].CharacterID != "c_a" {
			t.Fatalf("paid %s, want only the online contributor c_a", fake.grants[0].CharacterID)
		}
		if len(fake.events) != 1 {
			t.Fatalf("events = %d, want 1", len(fake.events))
		}
		for _, ev := range fake.events {
			if len(ev.Participants) != 1 || ev.Participants[0].CharacterID != "c_a" {
				t.Fatalf("event participants = %+v, want only c_a", ev.Participants)
			}
		}
	})

	t.Run("unknown identity aborts the whole settlement", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		w.InstanceID = "vado-test#5"
		npc := w.SpawnNpc("Ford Captain", FordCaptain(), Vec3{0, 0, 0}, 0, 0)
		ghost := highHealth(w.SpawnPlayer("Ghost", SideVardheim, Vec3{1, 0, 0}, 0, 0))
		ghost.CharRef = "cr_ghost" // no UserID / CharacterID mapping
		fake, _ := startKillSink(t, w, true, func() [][]string {
			return [][]string{{"cr_ghost"}}
		})
		w.DrainEvents()
		w.applyHit(ghost, npc, lethal, 100)
		if !npc.Dead {
			t.Fatal("captain should be dead")
		}
		time.Sleep(250 * time.Millisecond)
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if fake.settleCalls != 0 || fake.eventCalls != 0 || len(fake.grants) != 0 {
			t.Fatalf("unknown identity settled partially: settle=%d event=%d grants=%d",
				fake.settleCalls, fake.eventCalls, len(fake.grants))
		}
	})
}

// TestKillChainRewardTableAndNameIsolation: reward amounts per victim (guard
// vs captain tiers) and isolation between characters that share a display
// name (and even a legacy CharacterID under different accounts).
func TestKillChainRewardTableAndNameIsolation(t *testing.T) {
	t.Run("guard and captain rewards", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		w.InstanceID = "vado-test#6"
		fake, _ := startKillSink(t, w, false, nil)
		cases := []struct {
			victim string
			def    NpcDefinition
			side   int
			xp     int64
			gold   int64
		}{
			{"Hollow Guard", HollowGuard(), SideNeutral, 40, 2},
			{"Bandit Swordsman", BanditSwordsman(), SideNeutral, 40, 2},
			{"Garrison Guard", GarrisonGuard(), SideVardheim, 60, 3},
			{"Ford Captain", FordCaptain(), SideNeutral, 400, 50},
			{"Garrison Captain", GarrisonCaptain(), SideVardheim, 400, 50},
		}
		lethal := &AttackDef{Name: "lethal_test", BaseDamage: 100000}
		for i, tc := range cases {
			npc := w.SpawnNpc(tc.victim, tc.def, Vec3{0, 0, 0}, 0, 0)
			npc.Side = tc.side
			killer := highHealth(identify(w.SpawnPlayer(fmt.Sprintf("K%d", i), SideSolmarch, Vec3{1, 0, 0}, 0, 0),
				fmt.Sprintf("cr_%d", i), fmt.Sprintf("u_%d", i), fmt.Sprintf("c_%d", i)))
			w.applyHit(killer, npc, lethal, uint32(100+i))
		}
		waitFake(t, fake, 6*time.Second, "five kill settlements", func(f *fakeNakama) bool {
			return len(f.grants) == len(cases) && len(f.events) == len(cases)
		})
		fake.mu.Lock()
		defer fake.mu.Unlock()
		for i, tc := range cases {
			k := charKey(fmt.Sprintf("u_%d", i), fmt.Sprintf("c_%d", i))
			if fake.xp[k] != tc.xp || fake.gold[k] != tc.gold || fake.quest[k][tc.victim] != 1 {
				t.Fatalf("%s reward = xp %d gold %d quest %d, want %d/%d/1",
					tc.victim, fake.xp[k], fake.gold[k], fake.quest[k][tc.victim], tc.xp, tc.gold)
			}
		}
	})

	t.Run("same display name different characters", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		w.InstanceID = "vado-test#7"
		fake, _ := startKillSink(t, w, false, nil)
		lethal := &AttackDef{Name: "lethal_test", BaseDamage: 100000}
		alice1 := highHealth(identify(w.SpawnPlayer("Alice", SideVardheim, Vec3{1, 0, 0}, 0, 0), "cr_1", "u1", "c1"))
		alice2 := highHealth(identify(w.SpawnPlayer("Alice", SideVardheim, Vec3{2, 0, 0}, 0, 0), "cr_2", "u2", "c2"))
		g1 := w.SpawnNpc("Hollow Guard", HollowGuard(), Vec3{0, 0, 0}, 0, 0)
		g2 := w.SpawnNpc("Hollow Guard", HollowGuard(), Vec3{0, 0, 0}, 0, 0)
		w.applyHit(alice1, g1, lethal, 100)
		waitFake(t, fake, 5*time.Second, "first Alice", func(f *fakeNakama) bool {
			return len(f.grants) == 1 && len(f.events) == 1
		})
		fake.mu.Lock()
		if fake.xp[charKey("u1", "c1")] != 40 || fake.xp[charKey("u2", "c2")] != 0 {
			t.Fatalf("after first Alice: up to %+v", fake.xp)
		}
		fake.mu.Unlock()
		w.applyHit(alice2, g2, lethal, 101)
		waitFake(t, fake, 5*time.Second, "second Alice", func(f *fakeNakama) bool {
			return len(f.grants) == 2 && len(f.events) == 2
		})
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if fake.xp[charKey("u1", "c1")] != 40 || fake.gold[charKey("u1", "c1")] != 2 ||
			fake.quest[charKey("u1", "c1")]["Hollow Guard"] != 1 ||
			fake.xp[charKey("u2", "c2")] != 40 || fake.gold[charKey("u2", "c2")] != 2 ||
			fake.quest[charKey("u2", "c2")]["Hollow Guard"] != 1 {
			t.Fatalf("same-name states merged: %+v %+v", fake.xp, fake.quest)
		}
	})

	t.Run("same legacy character id different accounts stay separate", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		w.InstanceID = "vado-test#8"
		npc := w.SpawnNpc("Ford Captain", FordCaptain(), Vec3{0, 0, 0}, 0, 0)
		x := highHealth(identify(w.SpawnPlayer("Alice", SideVardheim, Vec3{1, 0, 0}, 0, 0), "cr_x", "u_x", "shared-c"))
		y := highHealth(identify(w.SpawnPlayer("Alice", SideVardheim, Vec3{2, 0, 0}, 0, 0), "cr_y", "u_y", "shared-c"))
		fake, _ := startKillSink(t, w, true, func() [][]string {
			return [][]string{{"cr_x", "cr_y"}}
		})
		light := LightCombo[0]
		// Both contribute above the 10% threshold (50): x 270, y 180 + lethal.
		w.applyHit(x, npc, light, 100)
		w.applyHit(y, npc, light, 101)
		w.applyHit(x, npc, light, 102)
		w.applyHit(y, npc, light, 103)
		w.applyHit(x, npc, light, 104)
		w.applyHit(y, npc, light, 105)
		if !npc.Dead {
			w.applyHit(y, npc, &AttackDef{Name: "lethal_test", BaseDamage: 1000}, 106)
		}
		waitFake(t, fake, 5*time.Second, "shared-character-id settlement", func(f *fakeNakama) bool {
			return len(f.grants) == 2 && len(f.events) == 1
		})
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if len(fake.grants) != 2 || fake.grants[0].UserID == fake.grants[1].UserID {
			t.Fatalf("grants = %+v, want one per account", fake.grants)
		}
		if fake.xp[charKey("u_x", "shared-c")] != 400 || fake.xp[charKey("u_y", "shared-c")] != 400 {
			t.Fatalf("shared legacy CharacterID merged accounts: %+v", fake.xp)
		}
	})
}

// TestKillChainRetryPartialFailureAndIndependence covers the settlement
// failure modes: 5xx retry, partial quest write + retry without double
// counting, and the independence between the XP/gold grant and the quest
// event when either side definitively rejects its item.
func TestKillChainRetryPartialFailureAndIndependence(t *testing.T) {
	lethal := &AttackDef{Name: "lethal_test", BaseDamage: 100000}

	t.Run("settle 5xx retried once", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		w.InstanceID = "vado-test#9"
		npc := w.SpawnNpc("Hollow Guard", HollowGuard(), Vec3{0, 0, 0}, 0, 0)
		killer := highHealth(identify(w.SpawnPlayer("A", SideVardheim, Vec3{1, 0, 0}, 0, 0), "cr_a", "u_a", "c_a"))
		fake, settler := startKillSink(t, w, false, nil)
		const killTick = uint32(100)
		grantID := fmt.Sprintf("kill:vado_gris:%d:%d", killTick, npc.NetID)
		fake.mu.Lock()
		fake.failSettleOnce[grantID] = 1
		fake.mu.Unlock()
		w.applyHit(killer, npc, lethal, killTick)
		waitFake(t, fake, 5*time.Second, "retried settlement", func(f *fakeNakama) bool {
			return len(f.grants) == 1 && len(f.events) == 1
		})
		fake.mu.Lock()
		defer fake.mu.Unlock()
		k := charKey("u_a", "c_a")
		if fake.settleCalls != 2 || settler.Retries() < 1 {
			t.Fatalf("settle calls=%d retries=%d, want 2 / >=1", fake.settleCalls, settler.Retries())
		}
		if fake.xp[k] != 40 || fake.gold[k] != 2 || fake.quest[k]["Hollow Guard"] != 1 {
			t.Fatalf("after retry: xp=%d gold=%d quest=%d, want 40/2/1", fake.xp[k], fake.gold[k], fake.quest[k]["Hollow Guard"])
		}
	})

	t.Run("partial quest write retried without double counting", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		w.InstanceID = "vado-test#10"
		npc := w.SpawnNpc("Ford Captain", FordCaptain(), Vec3{0, 0, 0}, 0, 0)
		a := highHealth(identify(w.SpawnPlayer("A", SideVardheim, Vec3{1, 0, 0}, 0, 0), "cr_a", "u_a", "c_a"))
		b := highHealth(identify(w.SpawnPlayer("B", SideVardheim, Vec3{2, 0, 0}, 0, 0), "cr_b", "u_b", "c_b"))
		fake, settler := startKillSink(t, w, true, func() [][]string {
			return [][]string{{"cr_a", "cr_b"}}
		})
		const killTick = uint32(100)
		eventID := fmt.Sprintf("kill:vado-test#10#%d#0:%d", npc.NetID, killTick)
		fake.mu.Lock()
		fake.partialEvent[eventID] = true
		fake.mu.Unlock()
		light := LightCombo[0]
		w.applyHit(a, npc, light, 98)
		w.applyHit(b, npc, light, 99)
		// Both above the 50-point threshold; a's lethal hit ends it.
		w.applyHit(a, npc, &AttackDef{Name: "lethal_test", BaseDamage: 1000}, killTick)
		waitFake(t, fake, 6*time.Second, "partial quest retry", func(f *fakeNakama) bool {
			return len(f.grants) == 2 && f.eventCalls >= 2 && len(f.quest) == 2
		})
		fake.mu.Lock()
		defer fake.mu.Unlock()
		ka, kb := charKey("u_a", "c_a"), charKey("u_b", "c_b")
		if fake.quest[ka]["Ford Captain"] != 1 || fake.quest[kb]["Ford Captain"] != 1 {
			t.Fatalf("quest counters after partial retry: a=%d b=%d, want 1/1",
				fake.quest[ka]["Ford Captain"], fake.quest[kb]["Ford Captain"])
		}
		if fake.xp[ka] != 400 || fake.xp[kb] != 400 || fake.gold[ka] != 50 || fake.gold[kb] != 50 {
			t.Fatalf("rewards after partial quest retry: a=(%d,%d) b=(%d,%d)",
				fake.xp[ka], fake.gold[ka], fake.xp[kb], fake.gold[kb])
		}
		if fake.eventCalls < 2 || settler.Retries() < 1 {
			t.Fatalf("event calls=%d retries=%d, want >=2 / >=1", fake.eventCalls, settler.Retries())
		}
	})

	t.Run("settle rejected does not block the quest event", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		w.InstanceID = "vado-test#11"
		npc := w.SpawnNpc("Hollow Guard", HollowGuard(), Vec3{0, 0, 0}, 0, 0)
		killer := highHealth(identify(w.SpawnPlayer("A", SideVardheim, Vec3{1, 0, 0}, 0, 0), "cr_a", "u_a", "c_a"))
		fake, _ := startKillSink(t, w, false, nil)
		const killTick = uint32(100)
		grantID := fmt.Sprintf("kill:vado_gris:%d:%d", killTick, npc.NetID)
		fake.mu.Lock()
		fake.rejectSettle[grantID] = 1 // definitive 4xx: dropped, not retried
		fake.mu.Unlock()
		w.applyHit(killer, npc, lethal, killTick)
		waitFake(t, fake, 5*time.Second, "quest event after rejected grant", func(f *fakeNakama) bool {
			return len(f.events) == 1
		})
		fake.mu.Lock()
		defer fake.mu.Unlock()
		k := charKey("u_a", "c_a")
		if fake.xp[k] != 0 || fake.gold[k] != 0 || fake.quest[k]["Hollow Guard"] != 1 {
			t.Fatalf("state = xp %d gold %d quest %d, want 0/0/1 (grant rejected, quest still applied)",
				fake.xp[k], fake.gold[k], fake.quest[k]["Hollow Guard"])
		}
		if fake.settleCalls != 1 {
			t.Fatalf("definitive 4xx was retried: settleCalls=%d", fake.settleCalls)
		}
	})

	t.Run("quest rejected does not block the grant", func(t *testing.T) {
		w := NewWorld(DefaultArena())
		w.InstanceID = "vado-test#12"
		npc := w.SpawnNpc("Hollow Guard", HollowGuard(), Vec3{0, 0, 0}, 0, 0)
		killer := highHealth(identify(w.SpawnPlayer("A", SideVardheim, Vec3{1, 0, 0}, 0, 0), "cr_a", "u_a", "c_a"))
		fake, _ := startKillSink(t, w, false, nil)
		const killTick = uint32(100)
		eventID := fmt.Sprintf("kill:vado_gris:%d:%d", killTick, npc.NetID)
		fake.mu.Lock()
		fake.rejectEvent[eventID] = 1
		fake.mu.Unlock()
		w.applyHit(killer, npc, lethal, killTick)
		waitFake(t, fake, 5*time.Second, "grant after rejected event", func(f *fakeNakama) bool {
			return len(f.grants) == 1
		})
		fake.mu.Lock()
		defer fake.mu.Unlock()
		k := charKey("u_a", "c_a")
		if fake.xp[k] != 40 || fake.gold[k] != 2 || fake.quest[k]["Hollow Guard"] != 0 {
			t.Fatalf("state = xp %d gold %d quest %d, want 40/2/0", fake.xp[k], fake.gold[k], fake.quest[k]["Hollow Guard"])
		}
		if fake.eventCalls != 1 {
			t.Fatalf("definitive 4xx event was retried: eventCalls=%d", fake.eventCalls)
		}
	})
}

// TestKillChainSecondLifeSettlesAgain: the same net id after a respawn is a
// NEW life: the party event id changes (generation + tick) and the second
// kill settles again, doubling the player state.
func TestKillChainSecondLifeSettlesAgain(t *testing.T) {
	w := NewWorld(DefaultArena())
	w.InstanceID = "vado-test#13"
	def := BanditSwordsman()
	def.MaxHealth = 300 // test fixture: quick kill; reward tier is by name (40/2)
	def.RespawnTicks = 60
	npc := w.SpawnNpc("Bandit Swordsman", def, Vec3{0, 0, 0}, 0, 0)
	a := highHealth(identify(w.SpawnPlayer("A", SideVardheim, Vec3{1, 0, 0}, 0, 0), "cr_a", "u_a", "c_a"))
	b := highHealth(identify(w.SpawnPlayer("B", SideVardheim, Vec3{2, 0, 0}, 0, 0), "cr_b", "u_b", "c_b"))
	fake, _ := startKillSink(t, w, true, func() [][]string {
		return [][]string{{"cr_a", "cr_b"}}
	})
	light := LightCombo[0]
	lethal := &AttackDef{Name: "lethal_test", BaseDamage: 1000}
	// Life 1: a 180 (2 lights), b 90, a lethal at tick 103.
	w.applyHit(a, npc, light, 100)
	w.applyHit(b, npc, light, 101)
	w.applyHit(a, npc, light, 102)
	w.applyHit(a, npc, lethal, 103)
	if !npc.Dead {
		t.Fatal("bandit should be dead in life 1")
	}
	firstID := fmt.Sprintf("kill:vado-test#13#%d#0:103", npc.NetID)
	waitFake(t, fake, 5*time.Second, "life 1 settlement", func(f *fakeNakama) bool {
		return len(f.grants) == 2 && len(f.events) == 1
	})
	// Respawn at death+60 (same net id, generation 1).
	for tick := uint32(104); tick <= 103+60; tick++ {
		w.Step(tick, map[uint16]Input{})
	}
	if npc.Dead || npc.Health != npc.MaxHealth {
		t.Fatalf("bandit did not respawn at tick 163: dead=%v health=%d", npc.Dead, npc.Health)
	}
	// Life 2: fresh contribution ledger, kill at tick 174.
	w.applyHit(a, npc, light, 171)
	w.applyHit(b, npc, light, 172)
	w.applyHit(a, npc, lethal, 174)
	if !npc.Dead {
		t.Fatal("bandit should be dead in life 2")
	}
	w.DrainEvents()
	if npc.Dead {
		// Respawn happened through Step; corpse clock would remove at 474.
	}
	secondID := fmt.Sprintf("kill:vado-test#13#%d#1:174", npc.NetID)
	waitFake(t, fake, 5*time.Second, "life 2 settlement", func(f *fakeNakama) bool {
		return len(f.grants) == 4 && len(f.events) == 2
	})
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if _, ok := fake.events[firstID]; !ok {
		t.Fatalf("life 1 event %q missing: %v", firstID, fake.events)
	}
	if _, ok := fake.events[secondID]; !ok {
		t.Fatalf("life 2 event %q missing: %v", secondID, fake.events)
	}
	ka, kb := charKey("u_a", "c_a"), charKey("u_b", "c_b")
	if fake.xp[ka] != 80 || fake.gold[ka] != 4 || fake.quest[ka]["Bandit Swordsman"] != 2 ||
		fake.xp[kb] != 80 || fake.gold[kb] != 4 || fake.quest[kb]["Bandit Swordsman"] != 2 {
		t.Fatalf("two lives state: a=(%d,%d,%d) b=(%d,%d,%d), want 80/4/2 each",
			fake.xp[ka], fake.gold[ka], fake.quest[ka]["Bandit Swordsman"],
			fake.xp[kb], fake.gold[kb], fake.quest[kb]["Bandit Swordsman"])
	}
}
