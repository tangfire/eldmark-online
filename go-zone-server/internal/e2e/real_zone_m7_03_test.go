package e2e

// M7-03 §B: independent cmd/go-zone process + two independent real UDP
// protocol clients + real Nakama/PostgreSQL.
//
// Unlike TestProgressionSettle (in-process Zone fixture), this test connects
// to a real `cmd/go-zone` process started by scripts/m7_real_nakama_e2e.sh.
// Two filler sessions consume VadoSpawns slots 0/1 (inside the keep tower's
// collision shell) and leave; the two hero clients enter with real Nakama
// device auth, real profiles, real starter-inventory equipping and real
// join_zone tickets, then fight the real courtyard bandit over UDP. The
// KillRewardSink inside cmd/go-zone posts settle_combat and progress_event to
// the real Nakama plugin; this test never calls those reward RPCs itself.
//
// Env: REAL_ZONE_E2E=1 NAKAMA_HTTP=127.0.0.1:port ZONE_ADDR=127.0.0.1:udp
//      ZONE_TICKET_KEY=... ZONE_METRICS_URL=http://127.0.0.1:port/metrics
//      REAL_ZONE_RUN=<short unique id> REAL_ZONE_EXPECT=<state json path>

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/tickfire/protocol"
)

type realZoneConfigT struct {
	nakamaHTTP string
	zoneAddr   *net.UDPAddr
	ticketKey  string
	run        string
	expectPath string
	metricsURL string
	eventBatch bool
	protocol   string
}

func realZoneEnv(t *testing.T) realZoneConfigT {
	t.Helper()
	if os.Getenv("REAL_ZONE_E2E") != "1" {
		t.Skip("REAL_ZONE_E2E != 1: independent real-zone progression disabled")
	}
	cfg := realZoneConfigT{
		nakamaHTTP: os.Getenv("NAKAMA_HTTP"),
		ticketKey:  os.Getenv("ZONE_TICKET_KEY"),
		run:        os.Getenv("REAL_ZONE_RUN"),
		expectPath: os.Getenv("REAL_ZONE_EXPECT"),
		metricsURL: os.Getenv("ZONE_METRICS_URL"),
		eventBatch: os.Getenv("REAL_ZONE_EVENT_BATCH") == "1",
		protocol:   "v3",
	}
	if cfg.eventBatch {
		cfg.protocol = "v4-batch-ack"
	}
	if cfg.nakamaHTTP == "" || cfg.ticketKey == "" || cfg.run == "" || cfg.expectPath == "" {
		t.Fatalf("set NAKAMA_HTTP, ZONE_TICKET_KEY, REAL_ZONE_RUN and REAL_ZONE_EXPECT")
	}
	addr, err := net.ResolveUDPAddr("udp", os.Getenv("ZONE_ADDR"))
	if err != nil || addr == nil {
		t.Fatalf("resolve ZONE_ADDR: %v", err)
	}
	cfg.zoneAddr = addr
	return cfg
}

type realZoneActor struct {
	Key     string `json:"-"`
	Device  string `json:"device"`
	UserID  string `json:"user_id"`
	CharID  string `json:"char_id"`
	Name    string `json:"name"`
	CharRef string `json:"char_ref"`
	Token   string `json:"-"`
	Ticket  string `json:"-"`
	IsHero  bool   `json:"is_hero"`
}

type realZoneItem struct {
	UID       int64  `json:"uid"`
	DefID     string `json:"def_id"`
	Count     int    `json:"count"`
	Container int    `json:"container"`
	Slot      int    `json:"slot"`
	Bound     bool   `json:"bound"`
}

type realZoneProfile struct {
	XPTotal  int64          `json:"xp_total"`
	Gold     int64          `json:"gold"`
	Level    int            `json:"level"`
	BagSlots int            `json:"bag_slots"`
	Items    []realZoneItem `json:"items"`
	Equipped []string       `json:"equipped"`
	Counts   map[string]int `json:"counts"`
}

type realZoneQuest struct {
	Complete bool           `json:"complete"`
	Progress map[string]int `json:"progress"`
}

type realZoneQuestState struct {
	Active    map[string]realZoneQuest `json:"active"`
	Completed []string                 `json:"completed"`
}

type realZoneExpect struct {
	Run              string                        `json:"run"`
	Heroes           map[string]realZoneActor      `json:"heroes"`
	Profiles         map[string]realZoneProfile    `json:"profiles"`
	Quests           map[string]realZoneQuestState `json:"quests"`
	KillsBy          map[string]int                `json:"kills_by"`
	MetricsAtWrite   map[string]string             `json:"metrics_at_write"`
	RewardRPCsByTest bool                          `json:"reward_rpcs_called_directly"`
	Protocol         string                        `json:"protocol"`
	ProtocolInfo     map[string]any                `json:"protocol_info,omitempty"`
}

func realZoneProfileOf(t *testing.T, nakamaHTTP, token, charID string) realZoneProfile {
	t.Helper()
	inner := mustRPC(t, nakamaHTTP, token, "get_profile", map[string]any{"character_id": charID})
	p := realZoneProfile{
		XPTotal:  int64(inner["xp_total"].(float64)),
		Gold:     int64(inner["gold"].(float64)),
		Level:    int(inner["level"].(float64)),
		BagSlots: int(inner["bag_slots"].(float64)),
		Counts:   map[string]int{},
	}
	if raw, ok := inner["items"].([]any); ok {
		for _, it := range raw {
			m := it.(map[string]any)
			item := realZoneItem{
				UID: int64(m["uid"].(float64)), DefID: m["def_id"].(string),
				Count: int(m["count"].(float64)), Container: int(m["container"].(float64)),
				Slot: int(m["slot"].(float64)), Bound: m["bound"].(bool),
			}
			p.Items = append(p.Items, item)
			p.Counts[item.DefID] += item.Count
			if item.Container == 1 {
				p.Equipped = append(p.Equipped, item.DefID)
			}
		}
	}
	sort.Slice(p.Items, func(i, j int) bool {
		if p.Items[i].UID != p.Items[j].UID {
			return p.Items[i].UID < p.Items[j].UID
		}
		return p.Items[i].DefID < p.Items[j].DefID
	})
	sort.Strings(p.Equipped)
	return p
}

func realZoneQuestsOf(t *testing.T, nakamaHTTP, token, charID string) realZoneQuestState {
	t.Helper()
	inner := mustRPC(t, nakamaHTTP, token, "get_quests", map[string]any{"character_id": charID})
	q := realZoneQuestState{Active: map[string]realZoneQuest{}}
	if raw, ok := inner["active"].([]any); ok {
		for _, e := range raw {
			m := e.(map[string]any)
			prog := map[string]int{}
			if pm, ok := m["progress"].(map[string]any); ok {
				for k, v := range pm {
					prog[k] = int(v.(float64))
				}
			}
			q.Active[m["quest_id"].(string)] = realZoneQuest{Complete: m["complete"].(bool), Progress: prog}
		}
	}
	if raw, ok := inner["completed"].([]any); ok {
		for _, e := range raw {
			q.Completed = append(q.Completed, e.(map[string]any)["quest_id"].(string))
		}
	}
	sort.Strings(q.Completed)
	return q
}

func realZoneEquipStarter(t *testing.T, nakamaHTTP, token, charID string) {
	t.Helper()
	prof := realZoneProfileOf(t, nakamaHTTP, token, charID)
	want := map[string]bool{"rusty_sword": true, "cloth_vest": true, "cloth_helm": true}
	equipped := 0
	for _, it := range prof.Items {
		if it.Container == 0 && want[it.DefID] {
			mustRPC(t, nakamaHTTP, token, "equip_item", map[string]any{
				"character_id": charID, "item_uid": it.UID,
			})
			delete(want, it.DefID)
			equipped++
		}
	}
	if equipped != 3 || len(want) != 0 {
		t.Fatalf("real starter inventory did not yield 3 equippable items: equipped=%d missing=%v", equipped, want)
	}
}

func realZoneJoinActor(t *testing.T, cfg realZoneConfigT, key, suffix, name string, hero bool) *realZoneActor {
	t.Helper()
	dev := fmt.Sprintf("m7z-%s-%s", suffix, cfg.run)
	charID := fmt.Sprintf("cz-%s-%s", suffix, cfg.run)
	if len(name) > 28 {
		name = name[:28]
	}
	token, uid := deviceAuth(t, cfg.nakamaHTTP, dev)
	prof := mustRPC(t, cfg.nakamaHTTP, token, "get_profile", map[string]any{
		"character_id": charID, "character_name": name, "realm": 1,
	})
	a := &realZoneActor{
		Key: key, Device: dev, UserID: uid, CharID: charID, Name: name,
		CharRef: prof["char_ref"].(string), Token: token, IsHero: hero,
	}
	if hero {
		// Real inventory/equipment path: starter items are moved by the
		// production equip_item RPC; nothing is forced by test configuration.
		realZoneEquipStarter(t, cfg.nakamaHTTP, token, charID)
		if _, code := rpc(t, cfg.nakamaHTTP, token, "accept_quest", map[string]any{
			"character_id": charID, "quest_id": "daily_patrol",
		}); code != 0 {
			t.Fatalf("hero %s accept_quest daily_patrol code=%d", key, code)
		}
	}
	joined := mustRPC(t, cfg.nakamaHTTP, token, "join_zone", map[string]any{
		"character_id": charID, "character_name": name,
	})
	ticket, _ := joined["ticket"].(string)
	if ticket == "" {
		t.Fatalf("hero %s join_zone returned no ticket: %v", key, joined)
	}
	a.Ticket = ticket
	return a
}

func realZoneConnectBot(t *testing.T, cfg realZoneConfigT, actor *realZoneActor) (*bot, protocol.Snapshot) {
	t.Helper()
	ver := protocol.VersionV3
	if cfg.eventBatch {
		ver = protocol.VersionV4
	}
	b := newBotVersion(t, cfg.zoneAddr, true, ver)
	if err := b.auth(actor.Ticket); err != nil {
		t.Fatalf("%s auth: %v", actor.Key, err)
	}
	w, err := b.waitWelcome(5 * time.Second)
	if err != nil {
		t.Fatalf("%s welcome: %v", actor.Key, err)
	}
	if w.ZoneID != "vado_gris" {
		t.Fatalf("%s welcome zone=%q", actor.Key, w.ZoneID)
	}
	pi := b.protocolInfo()
	if cfg.eventBatch {
		if pi.Version != protocol.VersionV4 || pi.WelcomeVersion != protocol.VersionV4 ||
			!pi.EventBatch || !pi.AckBatch ||
			pi.WelcomeCaps&(protocol.CapEventBatch|protocol.CapEventAckBatch) != protocol.CapEventBatch|protocol.CapEventAckBatch {
			t.Fatalf("%s v4 negotiation failed: %+v", actor.Key, pi)
		}
	} else if pi.Version != protocol.VersionV3 || pi.EventBatch || pi.AckBatch {
		t.Fatalf("%s v3 negotiation failed: %+v", actor.Key, pi)
	}
	if err := b.ready(); err != nil {
		t.Fatalf("%s ready: %v", actor.Key, err)
	}
	if _, err := b.waitSpawnNamed(actor.Name, 5*time.Second); err != nil {
		t.Fatalf("%s spawn: %v", actor.Key, err)
	}
	snap, err := b.waitSnapshotAfter(0, 5*time.Second)
	if err != nil {
		t.Fatalf("%s snapshot: %v", actor.Key, err)
	}
	return b, snap
}

func realZoneEventsMark(b *bot) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.events)
}

func realZoneLatestSpawn(t *testing.T, b *bot, name string) (protocol.Event, int, bool) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	count := 0
	var last protocol.Event
	for _, e := range b.events {
		if e.Kind == protocol.EventSpawn && e.Name == name {
			count++
			last = e
		}
	}
	return last, count, count > 0
}

func realZoneDeathSince(b *bot, target uint16, mark int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := mark; i < len(b.events); i++ {
		e := b.events[i]
		if e.Kind == protocol.EventDeath && e.Target == target {
			return true
		}
	}
	return false
}

func realZoneRespawnCount(b *bot, target uint16) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, e := range b.events {
		if e.Kind == protocol.EventRespawn && e.Target == target {
			n++
		}
	}
	return n
}

// realZoneWaitNextBandit waits for the bandit's next life after a death.
// cmd/go-zone respawns the same body (RESPAWN event, same net id) when the
// spawner clock is within the corpse window, and spawns a fresh body (SPAWN
// event, new net id) when the clock is longer (the acceptance run uses an
// 8 s respawn > 5 s corpse window, so a new SPAWN is expected). It keeps the
// given bots alive with neutral inputs and returns the new target net id.
func realZoneWaitNextBandit(t *testing.T, watcher *bot, oldTarget uint16, beforeSpawns, beforeRespawns int,
	timeout time.Duration, idle ...*bot) uint16 {
	t.Helper()
	deadline := time.Now().Add(timeout)
	lastKeep := time.Now()
	for time.Now().Before(deadline) {
		ev, count, ok := realZoneLatestSpawn(t, watcher, "Bandit Swordsman")
		if ok && count > beforeSpawns {
			t.Logf("bandit respawn: new SPAWN id=%d count=%d", ev.Target, count)
			return ev.Target
		}
		if realZoneRespawnCount(watcher, oldTarget) > beforeRespawns {
			t.Logf("bandit respawn: same-body RESPAWN id=%d", oldTarget)
			return oldTarget
		}
		if time.Since(lastKeep) > 250*time.Millisecond {
			keepAliveTick(watcher)
			for _, o := range idle {
				keepAliveTick(o)
			}
			lastKeep = time.Now()
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("never saw next bandit life after id %d within %s", oldTarget, timeout)
	return 0
}

func realZoneKillBandit(t *testing.T, attacker, idle *bot, target uint16) {
	t.Helper()
	post := game.Vec3{X: -14, Y: 10.2, Z: -14}
	mark := realZoneEventsMark(attacker)
	walkTo(t, attacker, post, 2.0, 15*time.Second, idle)
	swingUntil(t, attacker, post, "bandit death", 25*time.Second, func() bool {
		return realZoneDeathSince(attacker, target, mark)
	}, idle)
}

func realZoneFetchMetrics(t *testing.T, cfg realZoneConfigT) string {
	t.Helper()
	if cfg.metricsURL == "" {
		return ""
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(cfg.metricsURL)
	if err != nil {
		t.Fatalf("metrics GET: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return string(raw)
}

func realZoneMetricValue(metrics, key string) (int64, bool) {
	for _, line := range strings.Split(metrics, "\n") {
		if strings.HasPrefix(line, key+" ") {
			v, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, key+" ")), 10, 64)
			if err == nil {
				return v, true
			}
		}
	}
	return 0, false
}

func realZoneWaitSessions(t *testing.T, cfg realZoneConfigT, want int, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last string
	for time.Now().Before(deadline) {
		last = realZoneFetchMetrics(t, cfg)
		if v, ok := realZoneMetricValue(last, "tickfire_zone_sessions"); ok && int(v) == want {
			return last
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("zone sessions never reached %d; last metrics:\n%s", want, last)
	return last
}

func realZoneWaitProfile(t *testing.T, cfg realZoneConfigT, token, charID string,
	wantXP, wantGold int64, timeout time.Duration) realZoneProfile {
	t.Helper()
	deadline := time.Now().Add(timeout)
	last := realZoneProfile{}
	for time.Now().Before(deadline) {
		last = realZoneProfileOf(t, cfg.nakamaHTTP, token, charID)
		if last.XPTotal == wantXP && last.Gold == wantGold {
			return last
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("profile xp/gold never reached %d/%d; last=%+v", wantXP, wantGold, last)
	return last
}

func TestRealZoneProgression(t *testing.T) {
	cfg := realZoneEnv(t)
	// Real accounts: two fillers consume spawn slots 0/1 (tower shell), then
	// leave; the two heroes enter slots 2/3 with real tickets and equipment.
	actors := []*realZoneActor{
		realZoneJoinActor(t, cfg, "fillA", "fa", "FillA"+cfg.run, false),
		realZoneJoinActor(t, cfg, "fillB", "fb", "FillB"+cfg.run, false),
		realZoneJoinActor(t, cfg, "heroA", "ha", "HeroA"+cfg.run, true),
		realZoneJoinActor(t, cfg, "heroB", "hb", "HeroB"+cfg.run, true),
	}
	bots := map[string]*bot{}
	snaps := map[string]protocol.Snapshot{}
	for _, a := range actors {
		b, snap := realZoneConnectBot(t, cfg, a)
		bots[a.Key] = b
		snaps[a.Key] = snap
	}
	heroA, heroB := bots["heroA"], bots["heroB"]
	if absf(float64(snaps["heroA"].Own.Z)) < 8.0 || absf(float64(snaps["heroB"].Own.Z)) < 8.0 {
		t.Fatalf("heroes did not spawn in slots 2/3: A=(%.2f,%.2f,%.2f) B=(%.2f,%.2f,%.2f)",
			snaps["heroA"].Own.X, snaps["heroA"].Own.Y, snaps["heroA"].Own.Z,
			snaps["heroB"].Own.X, snaps["heroB"].Own.Y, snaps["heroB"].Own.Z)
	}
	// Fillers leave so the measurement of active sessions is exactly the two
	// independent hero UDP clients.
	_ = bots["fillA"].leave()
	_ = bots["fillB"].leave()
	metrics := realZoneWaitSessions(t, cfg, 2, 5*time.Second)
	t.Logf("real zone: two hero UDP sessions active (heroA z=%.2f, heroB z=%.2f)",
		snaps["heroA"].Own.Z, snaps["heroB"].Own.Z)

	// Wait for the real Nakama snapshot fetch on join to settle.
	time.Sleep(500 * time.Millisecond)
	initial, count, ok := realZoneLatestSpawn(t, heroA, "Bandit Swordsman")
	if !ok {
		t.Fatalf("bandit SPAWN missing from join roster")
	}
	target := initial.Target
	t.Logf("bandit initial spawn count=%d id=%d", count, target)

	// Kill 1 by heroA (idle heroB keeps alive).
	spawns, respawns := count, realZoneRespawnCount(heroA, target)
	realZoneKillBandit(t, heroA, heroB, target)
	t.Logf("kill #1 by heroA complete")
	target = realZoneWaitNextBandit(t, heroA, target, spawns, respawns, 16*time.Second, heroB)
	// Kill 2 by heroB after respawn.
	_, spawns, _ = realZoneLatestSpawn(t, heroA, "Bandit Swordsman")
	respawns = realZoneRespawnCount(heroA, target)
	realZoneKillBandit(t, heroB, heroA, target)
	t.Logf("kill #2 by heroB complete")
	target = realZoneWaitNextBandit(t, heroA, target, spawns, respawns, 16*time.Second, heroB)
	// Kill 3 by heroA (daily_patrol needs 2 kills on the same character).
	realZoneKillBandit(t, heroA, heroB, target)
	t.Logf("kill #3 by heroA complete")

	// Real Nakama settlement/quest events come from cmd/go-zone's KillRewardSink
	// (never from this test calling settle_combat/progress_event).
	heroAProfile := realZoneWaitProfile(t, cfg, actors[2].Token, actors[2].CharID, 80, 4, 20*time.Second)
	heroBProfile := realZoneWaitProfile(t, cfg, actors[3].Token, actors[3].CharID, 40, 2, 20*time.Second)
	questsA := realZoneQuestsOf(t, cfg.nakamaHTTP, actors[2].Token, actors[2].CharID)
	questsB := realZoneQuestsOf(t, cfg.nakamaHTTP, actors[3].Token, actors[3].CharID)
	dailyA, ok := questsA.Active["daily_patrol"]
	if !ok || !dailyA.Complete || dailyA.Progress["kill_two"] != 2 {
		t.Fatalf("heroA daily_patrol not complete 2/2: %+v (all=%+v)", dailyA, questsA)
	}
	dailyB, ok := questsB.Active["daily_patrol"]
	if !ok || dailyB.Complete || dailyB.Progress["kill_two"] != 1 {
		t.Fatalf("heroB daily_patrol expected 1/2 active: %+v (all=%+v)", dailyB, questsB)
	}
	claim := mustRPC(t, cfg.nakamaHTTP, actors[2].Token, "claim_quest", map[string]any{
		"character_id": actors[2].CharID, "quest_id": "daily_patrol",
	})
	if int64(claim["xp_gained"].(float64)) != 60 || int64(claim["gold_gained"].(float64)) != 10 {
		t.Fatalf("claim daily_patrol reward: %v", claim)
	}
	if _, code := rpc(t, cfg.nakamaHTTP, actors[2].Token, "claim_quest", map[string]any{
		"character_id": actors[2].CharID, "quest_id": "daily_patrol",
	}); code != 6 {
		t.Fatalf("duplicate claim_quest expected code 6, got %d", code)
	}
	heroAProfile = realZoneProfileOf(t, cfg.nakamaHTTP, actors[2].Token, actors[2].CharID)
	if heroAProfile.XPTotal != 140 || heroAProfile.Gold != 14 || heroAProfile.Level != 1 {
		t.Fatalf("heroA final profile: %+v", heroAProfile)
	}
	// Starter inventory was moved by the real equip_item RPC; counts unchanged.
	for _, p := range []realZoneProfile{heroAProfile, heroBProfile} {
		if len(p.Equipped) != 3 || p.Counts["potion_health"] != 3 || p.Counts["potion_stamina"] != 2 {
			t.Fatalf("equipment/consumables changed unexpectedly: %+v", p)
		}
	}
	questsA = realZoneQuestsOf(t, cfg.nakamaHTTP, actors[2].Token, actors[2].CharID)
	questsB = realZoneQuestsOf(t, cfg.nakamaHTTP, actors[3].Token, actors[3].CharID)

	// Real zone combat metrics: two sessions, real attacks/hits/deaths.
	deadline := time.Now().Add(5 * time.Second)
	var attacks, hits, deaths int64
	for time.Now().Before(deadline) {
		metrics = realZoneFetchMetrics(t, cfg)
		attacks, _ = realZoneMetricValue(metrics, "game_attacks_started")
		hits, _ = realZoneMetricValue(metrics, "game_hits_resolved")
		deaths, _ = realZoneMetricValue(metrics, "game_deaths")
		if attacks > 0 && hits > 0 && deaths >= 3 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if attacks == 0 || hits == 0 || deaths < 3 {
		t.Fatalf("real zone metrics missing combat: attacks=%d hits=%d deaths=%d\n%s", attacks, hits, deaths, metrics)
	}
	sessions, _ := realZoneMetricValue(metrics, "tickfire_zone_sessions")
	if sessions != 2 {
		t.Fatalf("active UDP sessions=%d want 2\n%s", sessions, metrics)
	}
	// M7-06 D: explicit protocol-mode assertions on both clients and server.
	infoA, infoB := heroA.protocolInfo(), heroB.protocolInfo()
	if cfg.eventBatch {
		for name, pi := range map[string]botProtocolInfo{"heroA": infoA, "heroB": infoB} {
			if pi.Version != protocol.VersionV4 || !pi.EventBatch || !pi.AckBatch ||
				pi.EventBatchDatagrams == 0 || pi.EventBatchEvents == 0 ||
				pi.AckBatchDatagrams == 0 || pi.AckBatchItems == 0 {
				t.Fatalf("%s v4 batch/ack traffic missing: %+v", name, pi)
			}
		}
		for _, key := range []string{"tickfire_zone_event_batch_datagrams", "tickfire_zone_event_batch_events",
			"tickfire_zone_event_ack_batch_datagrams", "tickfire_zone_event_ack_items"} {
			v, ok := realZoneMetricValue(metrics, key)
			if !ok || v <= 0 {
				t.Fatalf("server v4 metric %s=%d ok=%v, want >0\n%s", key, v, ok, metrics)
			}
		}
		for _, key := range []string{"tickfire_zone_event_batch_encode_errors", "tickfire_zone_events_queue_rejected",
			"tickfire_zone_kick_overflow", "tickfire_zone_event_ack_batches_throttled"} {
			if v, _ := realZoneMetricValue(metrics, key); v != 0 {
				t.Fatalf("server v4 error counter %s=%d, want 0", key, v)
			}
		}
	} else {
		for name, pi := range map[string]botProtocolInfo{"heroA": infoA, "heroB": infoB} {
			if pi.Version != protocol.VersionV3 || pi.EventBatch || pi.AckBatch ||
				pi.EventBatchDatagrams != 0 || pi.AckBatchDatagrams != 0 ||
				pi.AckSingleDatagrams == 0 || pi.AckSingleItems == 0 {
				t.Fatalf("%s v3 traffic unexpected: %+v", name, pi)
			}
		}
		for _, key := range []string{"tickfire_zone_event_batch_datagrams", "tickfire_zone_event_ack_batch_datagrams"} {
			if v, _ := realZoneMetricValue(metrics, key); v != 0 {
				t.Fatalf("server v3 metric %s=%d, want 0", key, v)
			}
		}
		for _, key := range []string{"tickfire_zone_event_single_datagrams", "tickfire_zone_event_ack_datagrams"} {
			if v, ok := realZoneMetricValue(metrics, key); !ok || v <= 0 {
				t.Fatalf("server v3 metric %s=%d ok=%v, want >0", key, v, ok)
			}
		}
	}
	t.Logf("protocol mode %s negotiated: heroA=%+v heroB=%+v", cfg.protocol, infoA, infoB)

	state := realZoneExpect{
		Run: cfg.run,
		Heroes: map[string]realZoneActor{
			"heroA": *actors[2], "heroB": *actors[3],
		},
		Profiles: map[string]realZoneProfile{
			"heroA": heroAProfile, "heroB": heroBProfile,
		},
		Quests: map[string]realZoneQuestState{
			"heroA": questsA, "heroB": questsB,
		},
		KillsBy:          map[string]int{"heroA": 2, "heroB": 1},
		RewardRPCsByTest: false,
		Protocol:         cfg.protocol,
		ProtocolInfo: map[string]any{
			"heroA_wire_version": infoA.Version, "heroA_event_batch": infoA.EventBatch,
			"heroA_ack_batch": infoA.AckBatch, "heroA_event_batch_datagrams": infoA.EventBatchDatagrams,
			"heroA_event_batch_events": infoA.EventBatchEvents, "heroA_ack_batch_datagrams": infoA.AckBatchDatagrams,
			"heroA_ack_batch_items": infoA.AckBatchItems, "heroA_ack_single_datagrams": infoA.AckSingleDatagrams,
			"heroB_wire_version": infoB.Version, "heroB_event_batch": infoB.EventBatch,
			"heroB_ack_batch": infoB.AckBatch, "heroB_event_batch_datagrams": infoB.EventBatchDatagrams,
			"heroB_event_batch_events": infoB.EventBatchEvents, "heroB_ack_batch_datagrams": infoB.AckBatchDatagrams,
			"heroB_ack_batch_items": infoB.AckBatchItems, "heroB_ack_single_datagrams": infoB.AckSingleDatagrams,
		},
		MetricsAtWrite: map[string]string{
			"game_attacks_started":   strconv.FormatInt(attacks, 10),
			"game_hits_resolved":     strconv.FormatInt(hits, 10),
			"game_deaths":            strconv.FormatInt(deaths, 10),
			"tickfire_zone_sessions": strconv.FormatInt(sessions, 10),
		},
	}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.expectPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("REAL_ZONE_PHASE1_OK protocol=%s heroA xp=%d gold=%d; heroB xp=%d gold=%d; attacks=%d hits=%d deaths=%d sessions=%d",
		cfg.protocol, heroAProfile.XPTotal, heroAProfile.Gold, heroBProfile.XPTotal, heroBProfile.Gold,
		attacks, hits, deaths, sessions)
}

func TestRealZoneProgressionVerify(t *testing.T) {
	cfg := realZoneEnv(t)
	raw, err := os.ReadFile(cfg.expectPath)
	if err != nil {
		t.Fatalf("read expected state: %v", err)
	}
	var want realZoneExpect
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	for key, w := range want.Profiles {
		actor := want.Heroes[key]
		token, uid := deviceAuth(t, cfg.nakamaHTTP, actor.Device)
		if uid != actor.UserID {
			t.Fatalf("%s re-login uid=%s want %s", key, uid, actor.UserID)
		}
		got := realZoneProfileOf(t, cfg.nakamaHTTP, token, actor.CharID)
		if got.XPTotal != w.XPTotal || got.Gold != w.Gold || got.Level != w.Level ||
			got.BagSlots != w.BagSlots || len(got.Items) != len(w.Items) || len(got.Equipped) != len(w.Equipped) {
			t.Fatalf("%s profile after restart=%+v want=%+v", key, got, w)
		}
		for i := range w.Items {
			if got.Items[i] != w.Items[i] {
				t.Fatalf("%s item[%d] after restart=%+v want=%+v", key, i, got.Items[i], w.Items[i])
			}
		}
		for i := range w.Equipped {
			if got.Equipped[i] != w.Equipped[i] {
				t.Fatalf("%s equipped after restart=%v want=%v", key, got.Equipped, w.Equipped)
			}
		}
		q := realZoneQuestsOf(t, cfg.nakamaHTTP, token, actor.CharID)
		wq := want.Quests[key]
		if len(q.Completed) != len(wq.Completed) {
			t.Fatalf("%s completed quests=%v want=%v", key, q.Completed, wq.Completed)
		}
		for i := range wq.Completed {
			if q.Completed[i] != wq.Completed[i] {
				t.Fatalf("%s completed quests=%v want=%v", key, q.Completed, wq.Completed)
			}
		}
		for qid, wa := range wq.Active {
			ga, ok := q.Active[qid]
			if !ok || ga.Complete != wa.Complete {
				t.Fatalf("%s active quest %s=%+v want=%+v", key, qid, ga, wa)
			}
			for obj, n := range wa.Progress {
				if ga.Progress[obj] != n {
					t.Fatalf("%s quest %s progress %s=%d want %d", key, qid, obj, ga.Progress[obj], n)
				}
			}
		}
		// The account can still obtain a fresh real join ticket after restart.
		joined := mustRPC(t, cfg.nakamaHTTP, token, "join_zone", map[string]any{
			"character_id": actor.CharID, "character_name": actor.Name,
		})
		if tk, _ := joined["ticket"].(string); tk == "" {
			t.Fatalf("%s join_zone after restart returned no ticket", key)
		}
		t.Logf("restart verify %s: xp=%d gold=%d level=%d items=%d equipped=%v quests=%v",
			key, got.XPTotal, got.Gold, got.Level, len(got.Items), got.Equipped, q.Completed)
	}
	t.Logf("REAL_ZONE_PHASE2_OK protocol=%s restart readback + fresh join_zone tickets", cfg.protocol)
}

func absf(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
