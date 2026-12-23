package e2e

// The HTTP base and the expect-file path come from operator-controlled
// environment variables (the local compose stack), never from request data.
import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/auth"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/reward"
	"github.com/tangfire/tickfire/transport"
	"github.com/tangfire/tickfire/zone"
)

// M5-3 live progression persistence (requirement5):
//
//	PROGRESSION_E2E=1 go test -run TestProgressionSettle ./internal/e2e/
//	  Nakama login -> get_profile (create) -> join_zone ticket -> zone kill
//	  -> HMAC settle -> Storage; equip + daily claim intents; duplicate and
//	  bad-signature settles probed live; expected totals written to
//	  PROGRESSION_EXPECT.
//	(after `docker compose down && up` on the same volume)
//	PROGRESSION_E2E=1 go test -run TestProgressionVerify ./internal/e2e/
//	  fresh login -> get_profile must equal the saved totals.
//
// scripts/m5_progression_e2e.sh runs both phases around the restart.
// The Nakama image must contain the progression RPCs (compose --build).

const (
	envGate      = "PROGRESSION_E2E"
	envNakama    = "NAKAMA_HTTP" // host:port, e.g.127.0.0.1:8450
	envTicket    = "ZONE_TICKET_KEY"
	envExpect    = "PROGRESSION_EXPECT"
	progCharName = "Prog"
	progDevice   = "prog-device-0001"
)

// progCharID is unique per script run (PROGRESSION_CHAR) so repeated runs
// against the persistent volume always start from a fresh profile; both
// phases share it.
func progCharID() string {
	if v := os.Getenv("PROGRESSION_CHAR"); v != "" {
		return v
	}
	return "char-prog"
}

func progressionConfig(t *testing.T) (nakamaHTTP, ticketKey string) {
	t.Helper()
	if os.Getenv(envGate) != "1" {
		t.Skipf("%s !=1: live progression e2e disabled", envGate)
	}
	nakamaHTTP = os.Getenv(envNakama)
	ticketKey = os.Getenv(envTicket)
	if nakamaHTTP == "" || ticketKey == "" {
		t.Fatalf("set %s and %s", envNakama, envTicket)
	}
	return nakamaHTTP, ticketKey
}

// --- minimal Nakama HTTP client -------------------------------------------

func nakamaPost(t *testing.T, url, bearer string, body any, basic bool) (int, []byte) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if basic {
		req.SetBasicAuth("defaultkey", "")
	} else {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, out
}

func deviceAuth(t *testing.T, nakamaHTTP, deviceID string) (token, userID string) {
	t.Helper()
	status, raw := nakamaPost(t,
		"http://"+nakamaHTTP+"/v2/account/authenticate/device?create=true",
		"", map[string]string{"id": deviceID}, true)
	if status != http.StatusOK {
		t.Fatalf("device auth status %d: %s", status, string(raw))
	}
	var out struct {
		Token  string `json:"token"`
		UserID string `json:"user_id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Token == "" {
		t.Fatalf("device auth returned no token: %s", string(raw))
	}
	if out.UserID == "" {
		// This Nakama omits user_id in the response: decode it from the
		// JWT payload ({"uid": ...}).
		out.UserID = jwtUserID(out.Token)
	}
	if out.Token == "" || out.UserID == "" {
		t.Fatalf("device auth incomplete: %s", string(raw))
	}
	return out.Token, out.UserID
}

func jwtUserID(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		UID string `json:"uid"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	return claims.UID
}

// rpc calls an RPC and returns the inner payload map (or the Nakama error
// code, e.g.6 ALREADY_EXISTS,16 UNAUTHENTICATED,3 INVALID_ARGUMENT).
func rpc(t *testing.T, nakamaHTTP, token, id string, payload any) (map[string]any, int) {
	t.Helper()
	// Nakama's HTTP RPC body is the payload as a JSON *string* (the same
	// shape the README's cURL examples use).
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	wrapped, err := json.Marshal(string(rawPayload))
	if err != nil {
		t.Fatal(err)
	}
	status, raw := nakamaPost(t, "http://"+nakamaHTTP+"/v2/rpc/"+id, token, json.RawMessage(wrapped), false)
	if status != http.StatusOK {
		var nakErr struct {
			Code int `json:"code"`
		}
		_ = json.Unmarshal(raw, &nakErr)
		if nakErr.Code == 0 {
			t.Fatalf("rpc %s status %d: %s", id, status, string(raw))
		}
		return nil, nakErr.Code
	}
	var envelope struct {
		Payload string `json:"payload"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("rpc %s envelope: %v (%s)", id, err, string(raw))
	}
	inner := map[string]any{}
	if envelope.Payload != "" {
		if err := json.Unmarshal([]byte(envelope.Payload), &inner); err != nil {
			t.Fatalf("rpc %s payload: %v (%s)", id, err, envelope.Payload)
		}
	}
	return inner, 0
}

func mustRPC(t *testing.T, nakamaHTTP, token, id string, payload any) map[string]any {
	t.Helper()
	inner, code := rpc(t, nakamaHTTP, token, id, payload)
	if code != 0 {
		t.Fatalf("rpc %s failed with code %d", id, code)
	}
	return inner
}

// profile is the subset the tests compare across the restart.
type profile struct {
	XP       int64    `json:"xp_total"`
	Gold     int64    `json:"gold"`
	Level    int      `json:"level"`
	Equipped []string `json:"equipped"`
}

func readProfile(t *testing.T, nakamaHTTP, token string) profile {
	t.Helper()
	inner := mustRPC(t, nakamaHTTP, token, "get_profile",
		map[string]any{"character_id": progCharID()})
	var p profile
	p.XP = int64(inner["xp_total"].(float64))
	p.Gold = int64(inner["gold"].(float64))
	p.Level = int(inner["level"].(float64))
	if items, ok := inner["items"].([]any); ok {
		for _, raw := range items {
			item := raw.(map[string]any)
			if int(item["container"].(float64)) == 1 {
				p.Equipped = append(p.Equipped, item["def_id"].(string))
			}
		}
	}
	return p
}

// --- the zone fixture with the live settler --------------------------------

// startRewardZone mirrors cmd/go-zone's -nakama-addr wiring in-process: a
// verifier for the real join_zone ticket, a harmless bandit to kill, and
// the reward settler pointed at the live Nakama.
func startRewardZone(t *testing.T, nakamaHTTP, ticketKey string) *zoneFixture {
	t.Helper()
	tx, err := transport.ListenUDP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	metrics := zone.NewMetrics()
	world := game.NewWorld(game.VadoCourtyard())
	def := game.BanditSwordsman()
	// Test overrides: one-hitter dummy that never fights back (the same
	// pattern as the M5 duel), so the settle flow is deterministic.
	def.MaxHealth = 100
	def.AttackGapMinTicks = 1 << 20
	def.AttackGapMaxTicks = 1 << 20
	def.FirstAttackMinTicks = 1 << 20
	def.FirstAttackMaxTicks = 1 << 20
	world.SpawnNpc("Bandit Swordsman", def, game.Vec3{X: 0, Y: 10.2, Z: -8}, 0, 0)
	// A passive fort so the quest's target (Ford Captain) exists and can be
	// killed without a fight (the -fort-passive-garrison knob).
	fortDef := game.VadoFortDefinition()
	fortDef.PassiveDefenders = true
	fortDef.GateHealth = 100
	world.AddFortress(fortDef, game.VadoFortressLayout(), 0)

	settler := reward.NewSettler("http://"+nakamaHTTP, "defaultkey",
		[]byte(ticketKey), "vado_gris", slog.Default())
	settler.Start()
	world.SetNPCKillSink(func(killer, victim *game.Entity, tick uint32) {
		if xp, gold, ok := reward.ForVictim(victim.Name); ok {
			settler.Submit(reward.Grant{
				GrantID:     fmt.Sprintf("kill:vado_gris:%d:%d", tick, victim.NetID),
				CharacterID: killer.CharacterID,
				UserID:      killer.UserID,
				XP:          int64(xp),
				Gold:        int64(gold),
			})
		}
		// The generic gameplay event that advances quest objectives
		// (mirrors cmd/go-zone's -nakama-addr wiring).
		settler.SubmitGameplay(reward.GameplayEvent{
			EventID: fmt.Sprintf("kill:vado_gris:%d:%d", tick, victim.NetID),
			Type:    "kill_npc",
			Target:  victim.Name,
			Participants: []reward.EventSubject{
				{UserID: killer.UserID, CharacterID: killer.CharacterID},
			},
		})
	})
	t.Cleanup(settler.Stop)

	adapter := game.NewAdapter(world, game.VadoSpawns())
	actor := zone.NewActor(zone.Config{
		ZoneID:   "vado_gris",
		TickRate: 60,
		Verifier: auth.NewVerifier([]byte(ticketKey), "vado_gris"),
		Metrics:  metrics,
	}, adapter, tx)
	stop := make(chan struct{})
	go zone.ReadLoop(tx, actor, stop)
	go actor.Run(stop)
	t.Cleanup(func() {
		close(stop)
		_ = tx.Close()
	})
	return &zoneFixture{addr: tx.LocalAddr(), metrics: metrics, wire: tx, world: world,
		stop: func() { close(stop); tx.Close() }}
}

// joinRealTicket joins the zone with the ticket Nakama issued (requirement5:
// login -> profile -> zone with the same character identity).
func joinRealTicket(t *testing.T, fx *zoneFixture, ticket, name string) *bot {
	t.Helper()
	b := newBot(t, fx.addr)
	if err := b.auth(ticket); err != nil {
		t.Fatal(err)
	}
	if _, err := b.waitWelcome(3 * time.Second); err != nil {
		ticketZone := ""
		if parts := strings.Split(ticket, "."); len(parts) == 2 {
			if raw, derr := base64.RawURLEncoding.DecodeString(parts[0]); derr == nil {
				var c struct {
					Zone string `json:"zone"`
				}
				if json.Unmarshal(raw, &c) == nil {
					ticketZone = c.Zone
				}
			}
		}
		t.Fatalf("welcome: %v (ticket zone=%q)", err, ticketZone)
	}
	if err := b.ready(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.waitSpawnNamed(name, 3*time.Second); err != nil {
		t.Fatalf("own spawn: %v", err)
	}
	return b
}

// --- phase1: settle --------------------------------------------------------

func TestProgressionSettle(t *testing.T) {
	nakamaHTTP, ticketKey := progressionConfig(t)

	//1. Nakama device login + profile read (creates the default profile).
	token, userID := deviceAuth(t, nakamaHTTP, progDevice)
	prof := mustRPC(t, nakamaHTTP, token, "get_profile", map[string]any{
		"character_id": progCharID(), "character_name": progCharName, "realm": 1,
	})
	if int(prof["level"].(float64)) != 1 || int64(prof["xp_total"].(float64)) != 0 ||
		int64(prof["gold"].(float64)) != 0 {
		t.Fatalf("fresh profile wrong: %v", prof)
	}
	items := prof["items"].([]any)
	if len(items) != 5 {
		t.Fatalf("starter items = %d, want5 (sword, vest, helm, health x3, stamina x2)", len(items))
	}

	//2. Quest intents: accept the closed-loop quest; the chained fort quest
	// must be refused until its prerequisite is completed (FAILED_PRECONDITION).
	accepted := mustRPC(t, nakamaHTTP, token, "accept_quest", map[string]any{
		"character_id": progCharID(), "quest_id": "ford_captain_felled",
	})
	if accepted["ok"] != true {
		t.Fatalf("accept_quest: %v", accepted)
	}
	if _, code := rpc(t, nakamaHTTP, token, "accept_quest", map[string]any{
		"character_id": progCharID(), "quest_id": "fort_conquer",
	}); code != 9 {
		t.Fatalf("prereq quest code = %d, want9", code)
	}
	quests := mustRPC(t, nakamaHTTP, token, "get_quests",
		map[string]any{"character_id": progCharID()})
	active := quests["active"].([]any)
	if len(active) != 1 || active[0].(map[string]any)["quest_id"] != "ford_captain_felled" {
		t.Fatalf("active quests = %v", active)
	}

	//3. join_zone: Nakama issues the zone ticket for the same character.
	joined := mustRPC(t, nakamaHTTP, token, "join_zone", map[string]any{
		"character_id": progCharID(), "character_name": progCharName,
	})
	t.Logf("join_zone response zone_id=%v host=%v port=%v", joined["zone_id"], joined["host"], joined["port"])
	ticket := joined["ticket"].(string)
	if ticket == "" {
		t.Fatal("join_zone returned no ticket")
	}

	//3. Enter the zone and kill the bandit with real inputs.
	fx := startRewardZone(t, nakamaHTTP, ticketKey)
	b := joinRealTicket(t, fx, ticket, progCharName)
	banditID := func() uint16 {
		ev, err := b.waitSpawnNamed("Bandit Swordsman", 3*time.Second)
		if err != nil {
			t.Fatalf("bandit spawn: %v", err)
		}
		return ev.Target
	}()
	banditPos := game.Vec3{X: 0, Y: 10.2, Z: -8}
	walkTo(t, b, banditPos, 2.0, 15*time.Second)
	swingUntil(t, b, banditPos, "bandit death", 20*time.Second, func() bool {
		return deathSeen(b, banditID)
	})

	//4. The settler posts the grant; poll the profile until Storage shows it.
	deadline := time.Now().Add(15 * time.Second)
	var after profile
	for time.Now().Before(deadline) {
		after = readProfile(t, nakamaHTTP, token)
		if after.XP > 0 {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if after.XP != 40 || after.Gold != 2 {
		t.Fatalf("settled profile = xp %d gold %d, want40/2 (bandit tier)", after.XP, after.Gold)
	}
	if after.Level != 1 {
		t.Fatalf("level = %d, want1 at40 XP", after.Level)
	}

	//5. Quest progress is event-driven: kill the Ford Captain in the zone
	// and watch the server advance the objective (no client counter).
	captainID := func() uint16 {
		ev, err := b.waitSpawnNamed("Ford Captain", 3*time.Second)
		if err != nil {
			t.Fatalf("captain spawn: %v", err)
		}
		return ev.Target
	}()
	captainPos := game.VadoCaptainSpawn()
	walkTo(t, b, captainPos, 2.0, 15*time.Second)
	swingUntil(t, b, captainPos, "captain death", 20*time.Second, func() bool {
		return deathSeen(b, captainID)
	})
	questDone := false
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		q := mustRPC(t, nakamaHTTP, token, "get_quests",
			map[string]any{"character_id": progCharID()})
		for _, raw := range q["active"].([]any) {
			entry := raw.(map[string]any)
			if entry["quest_id"] == "ford_captain_felled" && entry["complete"] == true {
				questDone = true
			}
		}
		if questDone {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if !questDone {
		t.Fatal("quest objective never completed from the zone event")
	}
	// Claim: the reward values come from the server table (100 XP /20 gold).
	questClaim := mustRPC(t, nakamaHTTP, token, "claim_quest", map[string]any{
		"character_id": progCharID(), "quest_id": "ford_captain_felled",
	})
	if int64(questClaim["xp_gained"].(float64)) != 100 ||
		int64(questClaim["gold_gained"].(float64)) != 20 {
		t.Fatalf("quest reward from server table: %v", questClaim)
	}
	// Duplicate claim is refused.
	if _, code := rpc(t, nakamaHTTP, token, "claim_quest", map[string]any{
		"character_id": progCharID(), "quest_id": "ford_captain_felled",
	}); code != 6 {
		t.Fatalf("duplicate quest claim code = %d, want6", code)
	}
	// The chained quest becomes acceptable only now.
	if _, code := rpc(t, nakamaHTTP, token, "accept_quest", map[string]any{
		"character_id": progCharID(), "quest_id": "fort_conquer",
	}); code != 0 {
		t.Fatalf("fort_conquer after prereq code = %d, want0", code)
	}

	//5. Live idempotency: the same grant id twice applies exactly once.
	grant := map[string]any{
		"grant_id": "e2e-duplicate-probe", "character_id": progCharID(),
		"user_id": userID, "xp": float64(5), "gold": float64(1),
	}
	grant["sig"] = signProbeGrant(t, ticketKey, grant)
	first, code := rpc(t, nakamaHTTP, token, "settle_combat", grant)
	if code != 0 || first["applied"] != true {
		t.Fatalf("first settle: code=%d body=%v", code, first)
	}
	second, code := rpc(t, nakamaHTTP, token, "settle_combat", grant)
	if code != 0 || second["duplicate"] != true || second["applied"] != false {
		t.Fatalf("duplicate settle: code=%d body=%v", code, second)
	}
	//6. Bad signature is rejected (UNAUTHENTICATED=16).
	bad := map[string]any{
		"grant_id": "e2e-bad-sig", "character_id": progCharID(),
		"user_id": userID, "xp": float64(999), "gold": float64(999), "sig": "AAAA",
	}
	if _, code := rpc(t, nakamaHTTP, token, "settle_combat", bad); code != 16 {
		t.Fatalf("bad signature code = %d, want16", code)
	}
	after = readProfile(t, nakamaHTTP, token)

	//7. Equip intent: the rusty sword moves bag -> equipment, server-side.
	var swordUID float64 = -1
	for _, raw := range items {
		item := raw.(map[string]any)
		if item["def_id"] == "rusty_sword" {
			swordUID = item["uid"].(float64)
		}
	}
	if swordUID < 0 {
		t.Fatal("no rusty_sword uid in the profile")
	}
	mustRPC(t, nakamaHTTP, token, "equip_item", map[string]any{
		"character_id": progCharID(), "item_uid": swordUID,
	})
	after = readProfile(t, nakamaHTTP, token)
	if len(after.Equipped) != 1 || after.Equipped[0] != "rusty_sword" {
		t.Fatalf("equipped = %v, want [rusty_sword]", after.Equipped)
	}
	// Illegal equip: an unknown uid is NOT_FOUND (no state change).
	if _, code := rpc(t, nakamaHTTP, token, "equip_item", map[string]any{
		"character_id": progCharID(), "item_uid": 9999,
	}); code != 5 {
		t.Fatalf("unknown uid code = %d, want5", code)
	}
	// Unauthorized user id in the payload is PERMISSION_DENIED=7.
	if _, code := rpc(t, nakamaHTTP, token, "get_profile", map[string]any{
		"character_id": progCharID(), "user_id": "someone-else",
	}); code != 7 {
		t.Fatalf("stolen user id code = %d, want7", code)
	}

	//8. Daily claim intent (server-computed XP), duplicate -> ALREADY_EXISTS=6.
	claim := mustRPC(t, nakamaHTTP, token, "claim_reward", map[string]any{
		"character_id": progCharID(), "kind": "daily",
	})
	gained := int64(claim["xp_gained"].(float64))
	if gained != 360 { //0.06 * r(1) =0.06*6000
		t.Fatalf("daily xp = %d, want360", gained)
	}
	if _, code := rpc(t, nakamaHTTP, token, "claim_reward", map[string]any{
		"character_id": progCharID(), "kind": "daily",
	}); code != 6 {
		t.Fatalf("duplicate claim code = %d, want6", code)
	}

	//9. Hand the exact totals to the verify phase (after the restart).
	final := readProfile(t, nakamaHTTP, token)
	body, err := json.Marshal(final)
	if err != nil {
		t.Fatal(err)
	}
	path := os.Getenv(envExpect)
	if path == "" {
		path = "progression_expect.json"
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("settle phase ok: xp=%d gold=%d level=%d equipped=%v -> %s",
		final.XP, final.Gold, final.Level, final.Equipped, path)
}

// --- phase2: verify after the restart --------------------------------------

func TestProgressionVerify(t *testing.T) {
	nakamaHTTP, _ := progressionConfig(t)
	// A fresh session of the SAME device: Nakama derives the same account.
	token, _ := deviceAuth(t, nakamaHTTP, progDevice)
	final := readProfile(t, nakamaHTTP, token)

	path := os.Getenv(envExpect)
	if path == "" {
		path = "progression_expect.json"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("expected totals from the settle phase: %v", err)
	}
	var want profile
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if final.XP != want.XP || final.Gold != want.Gold || final.Level != want.Level {
		t.Fatalf("after restart: got xp=%d gold=%d level=%d, want %+v",
			final.XP, final.Gold, final.Level, want)
	}
	if len(final.Equipped) != len(want.Equipped) {
		t.Fatalf("after restart: equipped %v, want %v", final.Equipped, want.Equipped)
	}
	// Quest state persists too: the captain quest is completed, the fort
	// quest is active (accepted right after the restart of the claim flow).
	q := mustRPC(t, nakamaHTTP, token, "get_quests",
		map[string]any{"character_id": progCharID()})
	completed := false
	for _, raw := range q["completed"].([]any) {
		if raw.(map[string]any)["quest_id"] == "ford_captain_felled" {
			completed = true
		}
	}
	if !completed {
		t.Fatalf("after restart: completed quests = %v", q["completed"])
	}
	t.Logf("verify phase ok: xp=%d gold=%d level=%d equipped=%v quests completed=%v",
		final.XP, final.Gold, final.Level, final.Equipped, completed)
}

// signProbeGrant signs a test grant the way the zone does (shared key).
func signProbeGrant(t *testing.T, key string, grant map[string]any) string {
	t.Helper()
	g := reward.Grant{
		GrantID:     grant["grant_id"].(string),
		CharacterID: grant["character_id"].(string),
		UserID:      grant["user_id"].(string),
		XP:          int64(grant["xp"].(float64)),
		Gold:        int64(grant["gold"].(float64)),
	}
	return reward.Sign(g, []byte(key))
}
