package e2e

import (
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/auth"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/combatsnap"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/reward"
	"github.com/tangfire/tickfire/protocol"
	"github.com/tangfire/tickfire/transport"
	"github.com/tangfire/tickfire/zone"
)

// M6-4 §M: two real-UDP protocol clients (sword_shield melee + bow archer,
// explicit party roster) cooperatively fight the neutral Ford Captain
// through its half-health reinforcements, with the archer disconnecting and
// reconnecting between the first and second life. The fake Nakama HTTP
// contract verifies the HMAC of every settled grant and quest event and the
// test checks actual recipients and settlement counts. A control run with
// partyRewards=false proves the default single-killer path stays unchanged.

type partyFakeNakama struct {
	key []byte

	mu          sync.Mutex
	grants      []reward.Grant
	events      []reward.GameplayEvent
	settled     map[string]bool
	seenEvent   map[string]bool
	settleCalls int
	snapCalls   int
	badSigs     int
}

func newPartyFake(key []byte) *partyFakeNakama {
	return &partyFakeNakama{key: key, settled: map[string]bool{}, seenEvent: map[string]bool{}}
}

func (f *partyFakeNakama) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/v2/account/authenticate/device"):
		_, _ = io.WriteString(w, `{"token":"party-tok"}`)
	case strings.HasPrefix(r.URL.Path, "/v2/rpc/"+combatsnap.RPCID):
		if r.Header.Get("Authorization") != "Bearer party-tok" {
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
		weapon := 6
		if req.CharacterID == "c_b" {
			weapon = 1
		}
		snap := combatsnap.Snapshot{
			Format: 1, UserID: req.UserID, CharacterID: req.CharacterID, CharRef: req.CharRef,
			Name: req.CharacterID, Realm: 1, Level: 1, Revision: 1, UpdatedAt: 1700000000,
			PrimaryWeapon: weapon, AltWeapon: 0,
			// Tanky test fixture: the two protocol bots survive the boss adds
			// while the scenario exercises the second life.
			Stats: combatsnap.Stats{PhysicalArmor: 1_000_000, ElementalArmor: 1_000_000, DamageScale: 1.0, Level: 1},
		}
		inner, _ := json.Marshal(snap)
		env, _ := json.Marshal(map[string]string{"payload": string(inner)})
		_, _ = w.Write(env)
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
		if reward.Sign(g, f.key) != g.Sig {
			f.badSigs++
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if f.settled[g.GrantID] {
			_, _ = io.WriteString(w, `{"payload":"{\"applied\":false,\"duplicate\":true}"}`)
			return
		}
		f.settled[g.GrantID] = true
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
		if reward.SignGameplay(e, f.key) != e.Sig {
			f.badSigs++
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if f.seenEvent[e.EventID] {
			_, _ = io.WriteString(w, `{"payload":"{\"applied\":0,\"duplicates\":1}"}`)
			return
		}
		f.seenEvent[e.EventID] = true
		f.events = append(f.events, e)
		_, _ = io.WriteString(w, `{"payload":"{\"applied\":1}"}`)
	default:
		http.NotFound(w, r)
	}
}

func (f *partyFakeNakama) badSigCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.badSigs
}

func (f *partyFakeNakama) snapshot() (grants []reward.Grant, events []reward.GameplayEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]reward.Grant(nil), f.grants...), append([]reward.GameplayEvent(nil), f.events...)
}

type partyBotObs struct {
	mu     sync.Mutex
	events []protocol.Event
}

func (o *partyBotObs) add(evs []protocol.Event) {
	if len(evs) == 0 {
		return
	}
	o.mu.Lock()
	o.events = append(o.events, evs...)
	o.mu.Unlock()
}

func (o *partyBotObs) spawnCount(name string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	targets := map[uint16]bool{}
	for _, ev := range o.events {
		if ev.Kind == protocol.EventSpawn && ev.Name == name {
			targets[ev.Target] = true
		}
	}
	return len(targets)
}

type partySession struct {
	fx         *zoneFixture
	fake       *partyFakeNakama
	bossNetID  uint16
	spawnPos   game.Vec3
	bossCenter game.Vec3
}

func startPartyZone(t *testing.T, partyRewards bool, rosters func() [][]string) *partySession {
	t.Helper()
	fake := newPartyFake(testKey)
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	tx, err := transport.ListenUDP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	metrics := zone.NewMetrics()
	world := game.NewWorld(game.VadoCourtyard())
	world.InstanceID = "party-test#1"
	// Pure boss test config: huge attack gap so the two bots can kill both
	// lives; the crush telegraph is covered by TestNpcCombatProtocolCaptainSpecial.
	def := game.FordCaptain()
	def.MaxHealth = 450
	def.RespawnTicks = 120
	def.FirstAttackMinTicks, def.FirstAttackMaxTicks = 1<<20, 1<<20
	def.AttackGapMinTicks, def.AttackGapMaxTicks = 1<<20, 1<<20
	def.PerceptionRadius, def.PerceptionConeDeg, def.AwarenessRadius = 40, 360, 40
	def.LeashRadius = 40
	// Stationary boss fixture: no chase/strafe movement so both protocol
	// bots keep it in their fixed aim line; the brain still calls its
	// half-health reinforcements.
	def.ChaseSpeedScale = 0
	def.CircleDistance = 0
	boss := world.SpawnNpc("Ford Captain", def, game.Vec3{X: 0, Y: 10.2, Z: -6}, math.Pi, 0)
	// A living companion of the same Hollow group is required by the
	// original reinforcement rule; keep it passive and far from the fight so
	// the captain can call its two adds at half health.
	ally := game.HollowGuard()
	ally.Passive = true
	world.SpawnNpc("Hollow Guard", ally, game.Vec3{X: 12, Y: 10.2, Z: 10}, 0, 0)
	settler := reward.NewSettler(srv.URL, "defaultkey", testKey, "vado_gris", slog.New(slog.NewTextHandler(io.Discard, nil)))
	settler.Start()
	t.Cleanup(settler.Stop)
	world.InstallKillRewardSink(settler, "vado_gris", partyRewards, rosters, slog.Default())
	world.DrainEvents()

	adapter := game.NewAdapter(world, []game.SpawnPoint{{Pos: game.VadoSpawns()[0].Pos, Yaw: game.VadoSpawns()[0].Yaw}})
	fetcher := combatsnap.NewFetcher(srv.URL, "defaultkey", testKey, nil)
	fetcher.Every = 100 * time.Millisecond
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
	}
	adapter.SetCombatSnapshotHook(func(tg game.CombatSnapshotTarget) {
		fetcher.Request(combatsnap.Target{NetID: tg.NetID, UserID: tg.UserID,
			CharacterID: tg.CharacterID, CharRef: tg.CharRef})
	})
	actor := zone.NewActor(zone.Config{
		ZoneID: "vado_gris", TickRate: 60, MaxSessions: 16,
		Verifier: auth.NewVerifier(testKey, "vado_gris"), Metrics: metrics,
	}, adapter, tx)
	fetcher.Start()
	stop := make(chan struct{})
	var once sync.Once
	stopFn := func() {
		once.Do(func() {
			close(stop)
			_ = tx.Close()
			fetcher.Stop()
		})
	}
	go zone.ReadLoop(tx, actor, stop)
	go actor.Run(stop)
	t.Cleanup(stopFn)
	return &partySession{
		fx:   &zoneFixture{addr: tx.LocalAddr(), metrics: metrics, wire: tx, world: world, actor: actor, stop: stopFn},
		fake: fake, bossNetID: boss.NetID,
		spawnPos:   game.VadoSpawns()[0].Pos,
		bossCenter: game.Vec3{X: 0, Y: 10.2 + 0.9, Z: -6},
	}
}

func drivePartyBot(t *testing.T, b *bot, aimYaw uint16, aimPitch int16, obs *partyBotObs,
	press func(tick uint32) uint16, move func(snap protocol.Snapshot) int8,
	stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	seenSeq := map[uint32]bool{}
	var lastSnapTick, lastSent uint32
	started := false
	for {
		select {
		case <-stop:
			return
		default:
		}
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
		obs.add(fresh)
		if !have {
			time.Sleep(2 * time.Millisecond)
			continue
		}
		if snap.ServerTick != lastSnapTick {
			lastSnapTick = snap.ServerTick
			targetTick := snap.ServerTick + 8
			if !started {
				started = true
				lastSent = targetTick - 2
			}
			if targetTick > lastSent+30 {
				lastSent = targetTick - 30
			}
			var my int8
			if move != nil {
				my = move(snap)
			}
			var batch []protocol.Input
			for tk := lastSent + 1; tk <= targetTick; tk++ {
				batch = append(batch, protocol.Input{Tick: tk, MoveY: my, Yaw: aimYaw, Pitch: aimPitch, Buttons: press(tk)})
			}
			_ = b.inputBatch(targetTick, batch)
			lastSent = targetTick
		}
		waitUntil := time.Now().Add(100 * time.Millisecond)
		for time.Now().Before(waitUntil) {
			b.mu.Lock()
			c := b.snapArrivals
			b.mu.Unlock()
			if c > arr {
				break
			}
			time.Sleep(1 * time.Millisecond)
		}
	}
}

func partyGrantsForEvent(grants []reward.Grant, eventID string) []reward.Grant {
	var out []reward.Grant
	for _, g := range grants {
		// Party path keys grants "<eventID>:<charref>"; the default
		// single-killer path uses the event id itself as the grant id.
		if g.GrantID == eventID || strings.HasPrefix(g.GrantID, eventID+":") {
			out = append(out, g)
		}
	}
	return out
}

func partyEventsFor(events []reward.GameplayEvent, target string) []reward.GameplayEvent {
	var out []reward.GameplayEvent
	for _, e := range events {
		if e.Type == "kill_npc" && e.Target == target {
			out = append(out, e)
		}
	}
	return out
}

func waitParty(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func TestPartyBossProtocolSwordBowReconnectSecondLifeAndDefaultControl(t *testing.T) {
	sess := startPartyZone(t, true, func() [][]string {
		return [][]string{{"cr_s", "cr_b"}}
	})
	aimYaw, aimPitch := game.AimLookFor(sess.spawnPos, sess.bossCenter, false)
	yawQ, pitchQ := e2eQuantizeYaw(aimYaw), e2ePitchQ(aimPitch)
	press := func(tick uint32) uint16 {
		if tick%45 == 0 {
			return protocol.BtnPrimary
		}
		return 0
	}

	// Sword bot (default sword_shield via snapshot) and bow bot (snapshot bow).
	sword := joinSnapAccount(t, sess.fx, "u_s", "c_s", "Swordy", "cr_s")
	time.Sleep(80 * time.Millisecond)
	bow := joinSnapAccount(t, sess.fx, "u_b", "c_b", "Archer", "cr_b")
	time.Sleep(120 * time.Millisecond)
	swordObs, bowObs := &partyBotObs{}, &partyBotObs{}
	stop := make(chan struct{})
	swordDone, bowDone := make(chan struct{}), make(chan struct{})
	keepRange := func(snap protocol.Snapshot) int8 {
		z := snap.Own.Z
		if z > -4.6 {
			return 127 // step toward the boss (-Z)
		}
		if z < -5.0 {
			return -127 // back away toward the spawn (+Z)
		}
		return 0
	}
	go drivePartyBot(t, sword, yawQ, pitchQ, swordObs, press, keepRange, stop, swordDone)
	go drivePartyBot(t, bow, yawQ, pitchQ, bowObs, press, nil, stop, bowDone)

	// First life: party rewards pay BOTH contributors (2 grants, 2 participants).
	life1Deadline := time.Now().Add(10 * time.Second)
	for {
		grants, events := sess.fake.snapshot()
		if len(partyEventsFor(events, "Ford Captain")) >= 1 &&
			len(partyGrantsForEvent(grants, partyEventsFor(events, "Ford Captain")[0].EventID)) == 2 {
			break
		}
		if time.Now().After(life1Deadline) {
			swordObs.mu.Lock()
			sev := append([]protocol.Event(nil), swordObs.events...)
			swordObs.mu.Unlock()
			bowObs.mu.Lock()
			bev := append([]protocol.Event(nil), bowObs.events...)
			bowObs.mu.Unlock()
			sess.fake.mu.Lock()
			sc, bs := sess.fake.settleCalls, sess.fake.badSigs
			sess.fake.mu.Unlock()
			t.Fatalf("timeout first life: grants=%d events=%d settleCalls=%d badSigs=%d swordEvents=%d bowEvents=%d sv=%v bv=%v",
				len(grants), len(events), sc, bs, len(sev), len(bev), summarizeEvents(sev), summarizeEvents(bev))
		}
		time.Sleep(20 * time.Millisecond)
	}
	grants1, events1 := sess.fake.snapshot()
	ev1 := partyEventsFor(events1, "Ford Captain")[0]
	g1 := partyGrantsForEvent(grants1, ev1.EventID)
	if len(ev1.Participants) != 2 || len(g1) != 2 {
		t.Fatalf("life 1 party recipients: participants=%d grants=%d, want 2/2", len(ev1.Participants), len(g1))
	}
	recipients := map[string]int64{}
	for _, g := range g1 {
		recipients[g.UserID+"/"+g.CharacterID] = g.XP
		if g.XP != 400 || g.Gold != 50 {
			t.Fatalf("life1 grant = %+v, want 400/50", g)
		}
	}
	if recipients["u_s/c_s"] != 400 || recipients["u_b/c_b"] != 400 {
		t.Fatalf("life1 recipients = %v, want u_s/c_s and u_b/c_b each 400", recipients)
	}

	// Archer disconnects and reconnects with the same identity between lives.
	close(stop)
	<-swordDone
	<-bowDone
	bow.close()
	time.Sleep(120 * time.Millisecond)
	bow = joinSnapAccount(t, sess.fx, "u_b", "c_b", "Archer", "cr_b")
	time.Sleep(120 * time.Millisecond)
	stop2 := make(chan struct{})
	swordDone2, bowDone2 := make(chan struct{}), make(chan struct{})
	go drivePartyBot(t, sword, yawQ, pitchQ, swordObs, press, keepRange, stop2, swordDone2)
	go drivePartyBot(t, bow, yawQ, pitchQ, bowObs, press, nil, stop2, bowDone2)

	// Second life: the respawned captain settles again with fresh event id
	// and two recipients; no double settlement of life 1.
	life2Deadline := time.Now().Add(12 * time.Second)
	for {
		grants, events := sess.fake.snapshot()
		evs := partyEventsFor(events, "Ford Captain")
		if len(evs) >= 2 && len(partyGrantsForEvent(grants, evs[1].EventID)) == 2 {
			break
		}
		if time.Now().After(life2Deadline) {
			swordObs.mu.Lock()
			sev := append([]protocol.Event(nil), swordObs.events...)
			swordObs.mu.Unlock()
			bowObs.mu.Lock()
			bev := append([]protocol.Event(nil), bowObs.events...)
			bowObs.mu.Unlock()
			sess.fake.mu.Lock()
			sc, bs := sess.fake.settleCalls, sess.fake.badSigs
			sess.fake.mu.Unlock()
			t.Fatalf("timeout second life: grants=%d events=%d settleCalls=%d badSigs=%d grantIDs=%v eventIDs=%v sv=%v bv=%v",
				len(grants), len(events), sc, bs, grantIDs(grants), eventIDs(events), summarizeEvents(sev), summarizeEvents(bev))
		}
		time.Sleep(20 * time.Millisecond)
	}
	close(stop2)
	<-swordDone2
	<-bowDone2
	grants2, events2 := sess.fake.snapshot()
	evs2 := partyEventsFor(events2, "Ford Captain")
	if len(evs2) < 2 || evs2[0].EventID == evs2[1].EventID {
		t.Fatalf("two lives events = %+v", evs2)
	}
	gLife1 := partyGrantsForEvent(grants2, evs2[0].EventID)
	gLife2 := partyGrantsForEvent(grants2, evs2[1].EventID)
	if len(gLife1) != 2 || len(gLife2) != 2 || len(evs2[1].Participants) != 2 {
		t.Fatalf("settlement counts: life1=%d life2=%d participants2=%d", len(gLife1), len(gLife2), len(evs2[1].Participants))
	}
	seenRecipients := map[string]bool{}
	for _, g := range gLife2 {
		seenRecipients[g.UserID+"/"+g.CharacterID] = true
	}
	if !seenRecipients["u_s/c_s"] || !seenRecipients["u_b/c_b"] {
		t.Fatalf("life2 recipients after reconnect = %v", seenRecipients)
	}
	if bad := sess.fake.badSigCount(); bad != 0 {
		t.Fatalf("bad grant/event signatures = %d", bad)
	}
	// One passive companion + the two half-health adds (distinct net ids).
	if swordObs.spawnCount("Hollow Guard") < 3 && bowObs.spawnCount("Hollow Guard") < 3 {
		t.Fatalf("captain half-health reinforcements not observed: sword=%d bow=%d",
			swordObs.spawnCount("Hollow Guard"), bowObs.spawnCount("Hollow Guard"))
	}
	t.Logf("party scenario: life1 event=%s recipients=%d; life2 event=%s recipients=%d; reinforcements observed",
		evs2[0].EventID, len(gLife1), evs2[1].EventID, len(gLife2))

	// --- Default control: partyRewards=false keeps the original single
	// killer settlement (one grant, one participant) through the same
	// production InstallKillRewardSink wiring.
	ctrl := startPartyZone(t, false, nil)
	aimYaw2, aimPitch2 := game.AimLookFor(ctrl.spawnPos, ctrl.bossCenter, false)
	yawQ2, pitchQ2 := e2eQuantizeYaw(aimYaw2), e2ePitchQ(aimPitch2)
	swordC := joinSnapAccount(t, ctrl.fx, "u_s", "c_s", "Swordy", "cr_s")
	time.Sleep(80 * time.Millisecond)
	bowC := joinSnapAccount(t, ctrl.fx, "u_b", "c_b", "Archer", "cr_b")
	time.Sleep(120 * time.Millisecond)
	obsC := &partyBotObs{}
	stopC := make(chan struct{})
	doneS, doneB := make(chan struct{}), make(chan struct{})
	go drivePartyBot(t, swordC, yawQ2, pitchQ2, obsC, press, keepRange, stopC, doneS)
	go drivePartyBot(t, bowC, yawQ2, pitchQ2, obsC, press, nil, stopC, doneB)
	waitParty(t, 10*time.Second, "default single-killer settlement", func() bool {
		_, events := ctrl.fake.snapshot()
		return len(partyEventsFor(events, "Ford Captain")) >= 1
	})
	close(stopC)
	<-doneS
	<-doneB
	grantsC, eventsC := ctrl.fake.snapshot()
	evC := partyEventsFor(eventsC, "Ford Captain")[0]
	gC := partyGrantsForEvent(grantsC, evC.EventID)
	if len(evC.Participants) != 1 || len(gC) != 1 {
		t.Fatalf("default single-killer control: participants=%d grants=%d, want 1/1", len(evC.Participants), len(gC))
	}
	if gC[0].UserID+"/"+gC[0].CharacterID != "u_s/c_s" && gC[0].UserID+"/"+gC[0].CharacterID != "u_b/c_b" {
		t.Fatalf("default killer identity = %+v", gC[0])
	}
	if bad := ctrl.fake.badSigCount(); bad != 0 {
		t.Fatalf("control bad signatures = %d", bad)
	}
	t.Logf("default single-killer control: event=%s recipient=%s/%s grants=1 participants=1",
		evC.EventID, gC[0].UserID, gC[0].CharacterID)
}

func summarizeEvents(evs []protocol.Event) string {
	counts := map[string]int{}
	for _, ev := range evs {
		key := "kind" + itoa(int(ev.Kind))
		if ev.Kind == protocol.EventSpawn {
			key += ":" + ev.Name
		}
		if ev.Kind == protocol.EventHit {
			key += ":a" + itoa(int(ev.AttackID)) + ":amt" + itoa(int(ev.Amount)) + ":atk" + itoa(int(ev.Attacker)) + ":tgt" + itoa(int(ev.Target))
		}
		if ev.Kind == protocol.EventDeath {
			key += ":tgt" + itoa(int(ev.Target)) + ":k" + itoa(int(ev.Killer))
		}
		counts[key]++
	}
	out := ""
	for k, v := range counts {
		out += k + "=" + itoa(v) + " "
	}
	return out
}

func grantIDs(gs []reward.Grant) []string {
	var out []string
	for _, g := range gs {
		out = append(out, g.GrantID)
	}
	return out
}

func eventIDs(es []reward.GameplayEvent) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.EventID+"/"+e.Target)
	}
	return out
}
