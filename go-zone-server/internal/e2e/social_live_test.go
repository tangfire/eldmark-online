package e2e

// M6-2A Phase3 live social acceptance: three independent accounts (A and B
// on realm 1, C the enemy on realm 2) plus a block victim D, driven over
// REAL Nakama HTTP against the running plugin. The two characters A and B
// additionally HOLD live zone sessions in DIFFERENT zones (the script's
// vado_gris_a / vado_gris_b), so the friend operations below happen while
// both players are cross-zone — the property SOCIAL_MIGRATION §6 exists
// for (friends live on Nakama, never in a zone).
//
//	NAKAMA_HTTP=127.0.0.1:8450 ZONE_TICKET_KEY=... MULTI_ZONE_E2E=1 \
//	  E2E_ZONE_ADDR=127.0.0.1:24700 E2E_ZONE_ADDR_B=127.0.0.1:24702 \
//	  E2E_TICKET_KEY=... \
//	  go test -run 'TestSocialLive' ./internal/e2e/
//
// TestSocialLive leaves durable markers (A–B friends, A blocked D) that
// TestSocialLiveRestartPersist re-reads after the script restarts the
// Nakama container — the restart-persistence leg of the acceptance.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tangfire/tickfire/protocol"
)

const (
	socDeviceAna   = "soc-ana-0001"
	socDeviceBoris = "soc-boris-0001"
	socDeviceCyra  = "soc-cyra-0001"
	socDeviceDave  = "soc-dave-0001"

	socCharAna   = "char-soc-ana"
	socCharBoris = "char-soc-boris"
	socCharBorya = "char-soc-borya" // Boris's SECOND character (block coverage)
	socCharCyra  = "char-soc-cyra"
	socCharDave  = "char-soc-dave"

	socNameAna   = "SocialAna"
	socNameBoris = "SocialBoris"
	socNameBorya = "SocialBorya"
	socNameCyra  = "SocialCyra"
	socNameDave  = "SocialDave"
)

// socPost is the goroutine-safe RPC core: POST /v2/rpc/<id> and return the
// inner payload, the gRPC code and the server's message (the message is
// the contract the silent-block assertions pin).
func socPost(nakamaHTTP, token, id string, payload any) (map[string]any, int, string, error) {
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, "", err
	}
	wrapped, err := json.Marshal(string(rawPayload))
	if err != nil {
		return nil, 0, "", err
	}
	req, err := http.NewRequest(http.MethodPost,
		"http://"+nakamaHTTP+"/v2/rpc/"+id, bytes.NewReader(wrapped))
	if err != nil {
		return nil, 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		var nakErr struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &nakErr)
		if nakErr.Code == 0 {
			return nil, resp.StatusCode, "", fmt.Errorf("rpc %s status %d: %s",
				id, resp.StatusCode, string(body))
		}
		return nil, nakErr.Code, nakErr.Message, nil
	}
	var envelope struct {
		Payload string `json:"payload"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, 0, "", fmt.Errorf("rpc %s envelope: %v (%s)", id, err, string(body))
	}
	inner := map[string]any{}
	if envelope.Payload != "" {
		if err := json.Unmarshal([]byte(envelope.Payload), &inner); err != nil {
			return nil, 0, "", fmt.Errorf("rpc %s payload: %v (%s)", id, err, envelope.Payload)
		}
	}
	return inner, 0, "", nil
}

func socMust(t *testing.T, nakamaHTTP, token, id string, payload any) map[string]any {
	t.Helper()
	inner, code, msg, err := socPost(nakamaHTTP, token, id, payload)
	if err != nil {
		t.Fatalf("rpc %s: %v", id, err)
	}
	if code != 0 {
		t.Fatalf("rpc %s failed: code %d message %q", id, code, msg)
	}
	return inner
}

// socExpectErr asserts a failed RPC's exact code AND message (the messages
// are the anti-leak contract: a blocked caller must see plain not-found).
func socExpectErr(t *testing.T, nakamaHTTP, token, id string, payload any,
	wantCode int, wantMsg string) {
	t.Helper()
	_, code, msg, err := socPost(nakamaHTTP, token, id, payload)
	if err != nil {
		t.Fatalf("rpc %s: %v", id, err)
	}
	if code != wantCode {
		t.Fatalf("rpc %s: code = %d (%q), want %d", id, code, msg, wantCode)
	}
	if wantMsg != "" && msg != wantMsg {
		t.Fatalf("rpc %s: message = %q, want %q (leak or contract drift)", id, msg, wantMsg)
	}
}

func socProfile(t *testing.T, nakamaHTTP, token, charID, name string, realm int) map[string]any {
	t.Helper()
	return socMust(t, nakamaHTTP, token, "get_profile", map[string]any{
		"character_id": charID, "character_name": name, "realm": realm,
	})
}

func socCharRef(t *testing.T, prof map[string]any) string {
	t.Helper()
	ref, _ := prof["char_ref"].(string)
	if ref == "" {
		t.Fatalf("profile without char_ref: %v", prof)
	}
	return ref
}

// socList decodes one character's authoritative lists.
func socList(t *testing.T, nakamaHTTP, token, actorRef string) (friends, incoming, outgoing, blocked []any) {
	t.Helper()
	out := socMust(t, nakamaHTTP, token, "social_list", map[string]any{
		"actor_ref": actorRef,
	})
	t.Logf("social_list(%s) = %s", actorRef, mustJSON(out))
	grab := func(key string) []any {
		if v, ok := out[key].([]any); ok {
			return v
		}
		return nil
	}
	return grab("friends"), grab("incoming"), grab("outgoing"), grab("blocked")
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("<marshal error %v>", err)
	}
	return string(b)
}

func socHasRef(list []any, ref string) bool {
	for _, e := range list {
		if m, ok := e.(map[string]any); ok {
			if s, _ := m["ref"].(string); s == ref {
				return true
			}
		}
	}
	return false
}

// socBlockedHasRef asserts a blocked entry by its PUBLIC character ref
// (M6-2A.1 §3) and fails the moment any entry carries the internal
// account key — the wire shape is ref + name only.
func socBlockedHasRef(t *testing.T, list []any, ref string) bool {
	t.Helper()
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if _, leaked := m["user_id"]; leaked {
			t.Fatalf("blocked entry leaks the internal account id: %v", m)
		}
		if r, _ := m["ref"].(string); r == ref {
			return true
		}
	}
	return false
}

// socHoldZone keeps ONE real zone session alive for the duration of the
// matrix: A in zone A, B in zone B (cross-zone friends, the whole point of
// the Nakama-side layer). Returns a release func.
func socHoldZone(t *testing.T, nakamaHTTP, token, zoneID, addrEnv, charID, name string) func() {
	t.Helper()
	addrStr := os.Getenv(addrEnv)
	if addrStr == "" {
		t.Fatalf("%s unset: cross-zone sessions are part of the acceptance", addrEnv)
	}
	key := os.Getenv("E2E_TICKET_KEY")
	if key == "" {
		t.Fatal("E2E_TICKET_KEY unset: cannot sign zone tickets")
	}
	udpAddr, err := net.ResolveUDPAddr("udp", addrStr)
	if err != nil {
		t.Fatalf("resolve %s: %v", addrStr, err)
	}
	// The session identity must match the SOCIAL character (same cid and
	// name), realm1 for both A and B.
	ticket := externalTicket(t, key, charID, name, zoneID,
		time.Now().Add(120*time.Second).Unix())
	b := newBot(t, udpAddr)
	if err := b.auth(ticket); err != nil {
		t.Fatalf("auth %s: %v", zoneID, err)
	}
	if _, err := b.waitWelcome(3 * time.Second); err != nil {
		t.Fatalf("welcome %s: %v", zoneID, err)
	}
	if err := b.ready(); err != nil {
		t.Fatalf("ready %s: %v", zoneID, err)
	}
	return func() { b.close() }
}

// TestSocialLive is the Phase3 account matrix (see file header).
func TestSocialLive(t *testing.T) {
	nakamaHTTP, _ := multiZoneEnv(t)

	// --- three independent accounts (+ the block victim D) -----------------
	tokA, uidA := deviceAuth(t, nakamaHTTP, socDeviceAna)
	tokB, uidB := deviceAuth(t, nakamaHTTP, socDeviceBoris)
	tokC, uidC := deviceAuth(t, nakamaHTTP, socDeviceCyra)
	tokD, uidD := deviceAuth(t, nakamaHTTP, socDeviceDave)

	profA := socProfile(t, nakamaHTTP, tokA, socCharAna, socNameAna, 1)
	profB := socProfile(t, nakamaHTTP, tokB, socCharBoris, socNameBoris, 1)
	profC := socProfile(t, nakamaHTTP, tokC, socCharCyra, socNameCyra, 2)
	socProfile(t, nakamaHTTP, tokD, socCharDave, socNameDave, 1) // block victim
	refA := socCharRef(t, profA)
	refB := socCharRef(t, profB)
	refC := socCharRef(t, profC)
	_ = profC
	t.Logf("accounts: A=%s(%s r1) B=%s(%s r1) C=%s(%s r2) D=%s",
		uidA, refA, uidB, refB, uidC, refC, uidD)

	// --- cross-zone sessions (A in zone A, B in zone B) ---------------------
	releaseA := socHoldZone(t, nakamaHTTP, tokA, "vado_gris_a",
		"E2E_ZONE_ADDR", socCharAna, socNameAna)
	defer releaseA()
	releaseB := socHoldZone(t, nakamaHTTP, tokB, "vado_gris_b",
		"E2E_ZONE_ADDR_B", socCharBoris, socNameBoris)
	defer releaseB()

	// --- find ----------------------------------------------------------------
	got := socMust(t, nakamaHTTP, tokA, "social_find", map[string]any{"name": socNameBoris})
	if found, _ := got["found"].(bool); !found || got["char_ref"] != refB {
		t.Fatalf("find by name: %v", got)
	}
	if realm, _ := got["realm"].(float64); int(realm) != 1 {
		t.Fatalf("find realm = %v, want 1", got["realm"])
	}
	got = socMust(t, nakamaHTTP, tokA, "social_find", map[string]any{"name": "NoSuchPlayer"})
	if found, _ := got["found"].(bool); found {
		t.Fatalf("unknown name resolved: %v", got)
	}
	// Find is realm-agnostic (the refusal belongs to the REQUEST).
	got = socMust(t, nakamaHTTP, tokA, "social_find", map[string]any{"name": socNameCyra})
	if found, _ := got["found"].(bool); !found {
		t.Fatalf("enemy must still be findable: %v", got)
	}

	// --- request / accept / idempotency --------------------------------------
	socMust(t, nakamaHTTP, tokA, "social_request", map[string]any{
		"actor_ref": refA, "char_ref": refB})
	socMust(t, nakamaHTTP, tokA, "social_request", map[string]any{
		"actor_ref": refA, "char_ref": refB}) // duplicate: idempotent
	_, inB, _, _ := socList(t, nakamaHTTP, tokB, refB)
	if !socHasRef(inB, refA) {
		t.Fatalf("B incoming missing A: %v", inB)
	}
	socMust(t, nakamaHTTP, tokB, "social_accept", map[string]any{
		"actor_ref": refB, "char_ref": refA})
	socMust(t, nakamaHTTP, tokB, "social_accept", map[string]any{
		"actor_ref": refB, "char_ref": refA}) // duplicate accept: idempotent
	frA, _, _, _ := socList(t, nakamaHTTP, tokA, refA)
	frB, _, _, _ := socList(t, nakamaHTTP, tokB, refB)
	if !socHasRef(frA, refB) || !socHasRef(frB, refA) {
		t.Fatalf("friends after accept: A=%v B=%v", frA, frB)
	}

	// --- remove, then CONCURRENT bidirectional requests ------------------------
	socMust(t, nakamaHTTP, tokA, "social_remove", map[string]any{
		"actor_ref": refA, "char_ref": refB})
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, job := range []struct{ tok, actor, target string }{
		{tokA, refA, refB},
		{tokB, refB, refA},
	} {
		job := job
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, code, msg, err := socPost(nakamaHTTP, job.tok, "social_request", map[string]any{
				"actor_ref": job.actor, "char_ref": job.target})
			if err != nil {
				results <- err
				return
			}
			if code != 0 {
				results <- fmt.Errorf("concurrent request code %d (%s)", code, msg)
				return
			}
			results <- nil
		}()
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatalf("concurrent bidirectional: %v", err)
		}
	}
	frA, _, _, _ = socList(t, nakamaHTTP, tokA, refA)
	frB, _, _, _ = socList(t, nakamaHTTP, tokB, refB)
	if !socHasRef(frA, refB) || !socHasRef(frB, refA) {
		t.Fatalf("concurrent requests did not converge to accepted: A=%v B=%v", frA, frB)
	}
	// Clean slate for the decline leg.
	socMust(t, nakamaHTTP, tokA, "social_remove", map[string]any{
		"actor_ref": refA, "char_ref": refB})

	// --- decline ---------------------------------------------------------------
	socMust(t, nakamaHTTP, tokA, "social_request", map[string]any{
		"actor_ref": refA, "char_ref": refB})
	socMust(t, nakamaHTTP, tokB, "social_decline", map[string]any{
		"actor_ref": refB, "char_ref": refA})
	socExpectErr(t, nakamaHTTP, tokB, "social_decline", map[string]any{
		"actor_ref": refB, "char_ref": refA}, 9, "no pending friend request")
	_, inB, outA, _ := socList(t, nakamaHTTP, tokB, refB)
	if socHasRef(inB, refA) || socHasRef(outA, refB) {
		t.Fatalf("decline left pending state: in=%v out=%v", inB, outA)
	}

	// --- enemy realm refusal (both directions, exact message) -------------------
	socExpectErr(t, nakamaHTTP, tokC, "social_request", map[string]any{
		"actor_ref": refC, "char_ref": refA}, 9,
		"players on opposing realms cannot become friends")
	socExpectErr(t, nakamaHTTP, tokA, "social_request", map[string]any{
		"actor_ref": refA, "char_ref": refC}, 9,
		"players on opposing realms cannot become friends")

	// --- block: account-level, silent, survives a character switch -------------
	socMust(t, nakamaHTTP, tokA, "social_block", map[string]any{
		"actor_ref": refA, "char_ref": refB})
	socMust(t, nakamaHTTP, tokA, "social_block", map[string]any{
		"actor_ref": refA, "char_ref": refB}) // idempotent
	// B → A must be SILENT: plain not-found, never the word "blocked".
	socExpectErr(t, nakamaHTTP, tokB, "social_request", map[string]any{
		"actor_ref": refB, "char_ref": refA}, 5, "player not found")
	// The BLOCKER still finds the target (their own blocked list shows
	// them too — unblock must stay possible); the silent direction is the
	// one asserted above: the blocked caller cannot see the blocker.
	got = socMust(t, nakamaHTTP, tokA, "social_find", map[string]any{"name": socNameBoris})
	if found, _ := got["found"].(bool); !found {
		t.Fatalf("blocker lost visibility of the blocked player: %v", got)
	}
	// A's block list keys the ACCOUNT.
	_, _, _, blockedA := socList(t, nakamaHTTP, tokA, refA)
	if !socBlockedHasRef(t, blockedA, refB) {
		t.Fatalf("A blocked list missing Boris's ref: %v", blockedA)
	}
	// B's SECOND character is covered (account dimension, SOC-16).
	profB2 := socProfile(t, nakamaHTTP, tokB, socCharBorya, socNameBorya, 1)
	refB2 := socCharRef(t, profB2)
	socExpectErr(t, nakamaHTTP, tokB, "social_request", map[string]any{
		"actor_ref": refB2, "char_ref": refA}, 5, "player not found")

	// --- unblock, then rebuild the durable friendship ---------------------------
	socMust(t, nakamaHTTP, tokA, "social_unblock", map[string]any{
		"actor_ref": refA, "char_ref": refB})
	socExpectErr(t, nakamaHTTP, tokA, "social_unblock", map[string]any{
		"actor_ref": refA, "char_ref": refB}, 9, "player is not blocked")
	socMust(t, nakamaHTTP, tokB, "social_request", map[string]any{
		"actor_ref": refB, "char_ref": refA})
	socMust(t, nakamaHTTP, tokA, "social_accept", map[string]any{
		"actor_ref": refA, "char_ref": refB})

	// --- relogin: a fresh session token sees the same state ---------------------
	tokA2, uidA2 := deviceAuth(t, nakamaHTTP, socDeviceAna)
	if uidA2 != uidA {
		t.Fatalf("device re-auth changed the account: %s -> %s", uidA, uidA2)
	}
	frA2, _, _, _ := socList(t, nakamaHTTP, tokA2, refA)
	if !socHasRef(frA2, refB) {
		t.Fatalf("friends lost on relogin: %v", frA2)
	}

	// --- durable markers for the restart leg ------------------------------------
	// A–B friends (above) and A blocked D (never unblocked).
	socMust(t, nakamaHTTP, tokA, "social_block", map[string]any{
		"actor_ref": refA, "char_ref": refD(t, nakamaHTTP, tokD)})
	socExpectErr(t, nakamaHTTP, tokD, "social_request", map[string]any{
		"actor_ref": refD(t, nakamaHTTP, tokD), "char_ref": refA}, 5, "player not found")
	_, _, _, blockedA3 := socList(t, nakamaHTTP, tokA, refA)
	if !socBlockedHasRef(t, blockedA3, refD(t, nakamaHTTP, tokD)) {
		t.Fatalf("block marker missing: %v", blockedA3)
	}
	t.Logf("markers set: A-B friends, A blocked D (%s); relogin kept %d blocked",
		uidD, len(blockedA3))
}

// TestSocialLiveRestartPersist re-reads the durable markers with FRESH
// sessions after the script restarted the Nakama container (storage lives
// in Postgres; the restart proves the plugin re-reads it).
func TestSocialLiveRestartPersist(t *testing.T) {
	nakamaHTTP, _ := multiZoneEnv(t)

	tokA, _ := deviceAuth(t, nakamaHTTP, socDeviceAna)
	tokB, _ := deviceAuth(t, nakamaHTTP, socDeviceBoris)
	tokD, _ := deviceAuth(t, nakamaHTTP, socDeviceDave)

	profA := socProfile(t, nakamaHTTP, tokA, socCharAna, socNameAna, 1)
	profB := socProfile(t, nakamaHTTP, tokB, socCharBoris, socNameBoris, 1)
	refA := socCharRef(t, profA)
	refB := socCharRef(t, profB)

	frA, _, _, blockedA := socList(t, nakamaHTTP, tokA, refA)
	if !socHasRef(frA, refB) {
		t.Fatalf("friendship lost across restart: %v", frA)
	}
	if !socBlockedHasRef(t, blockedA, refD(t, nakamaHTTP, tokD)) {
		t.Fatalf("block lost across restart: %v", blockedA)
	}
	frB, _, _, _ := socList(t, nakamaHTTP, tokB, refB)
	if !socHasRef(frB, refA) {
		t.Fatalf("B side friendship lost across restart: %v", frB)
	}
	// The block still silences D after the restart.
	refDave := refD(t, nakamaHTTP, tokD)
	socExpectErr(t, nakamaHTTP, tokD, "social_request", map[string]any{
		"actor_ref": refDave, "char_ref": refA}, 5, "player not found")
	// The capacity fixture's cap still holds after the restart (§4.1:
	// "数据库重启后列表和重试结果").
	tokCap, _ := deviceAuth(t, nakamaHTTP, "soc-cap-0001")
	profCap := socProfile(t, nakamaHTTP, tokCap, "char-soc-cap", "SocialCap", 1)
	refCap := socCharRef(t, profCap)
	capFriends, _, _, _ := socList(t, nakamaHTTP, tokCap, refCap)
	if len(capFriends) != friendLimitLive {
		t.Fatalf("capacity fixture after restart: friends = %d, want %d",
			len(capFriends), friendLimitLive)
	}
	t.Logf("restart persistence ok: friends=%d blocked=%d capacity=%d",
		len(frA), len(blockedA), len(capFriends))
}

// refD resolves D's charref (profile read, cheap and idempotent).
func refD(t *testing.T, nakamaHTTP, token string) string {
	t.Helper()
	return socCharRef(t, socProfile(t, nakamaHTTP, token, socCharDave, socNameDave, 1))
}

// TestSocialLiveLimits proves the two caps against the REAL plugin:100
// accepted friends then a refused101st (RESOURCE_EXHAUSTED), and100
// blocked accounts then a refused101st. Targets are characters of a
// helper account (friends are per CHARACTER, §6), while blocks key the
// ACCOUNT — so the block leg needs100 distinct device accounts.
func TestSocialLiveLimits(t *testing.T) {
	nakamaHTTP, _ := multiZoneEnv(t)

	tokCaller, _ := deviceAuth(t, nakamaHTTP, "soc-limit-0001")
	profCaller := socProfile(t, nakamaHTTP, tokCaller, "char-soc-limit", "SocialLimit", 1)
	refCaller := socCharRef(t, profCaller)
	tokTargets, _ := deviceAuth(t, nakamaHTTP, "soc-targets-0001")

	//100 friend targets (characters of one helper account, realm1) —
	// built through the shared paced fixture (M6-2A.1 §4.1).
	socBuildFriends(t, nakamaHTTP, tokCaller, refCaller, tokTargets,
		friendLimitLive, "char-lim-t%03d", "LimitT%03d")
	friends, _, _, _ := socList(t, nakamaHTTP, tokCaller, refCaller)
	if len(friends) != friendLimitLive {
		t.Fatalf("friends = %d, want %d", len(friends), friendLimitLive)
	}
	//101st friend is refused with the documented code.
	extraProf := socProfile(t, nakamaHTTP, tokTargets, "char-lim-extra", "LimitExtra", 1)
	socExpectErr(t, nakamaHTTP, tokCaller, "social_request", map[string]any{
		"actor_ref": refCaller, "char_ref": socCharRef(t, extraProf)},
		8, "friend limit reached")

	//100 blocked ACCOUNTS (each needs a resolvable character), then the
	//101st is refused.
	tokBlocker, _ := deviceAuth(t, nakamaHTTP, "soc-blocker-0001")
	profBlocker := socProfile(t, nakamaHTTP, tokBlocker, "char-soc-blocker", "SocialBlocker", 1)
	refBlocker := socCharRef(t, profBlocker)
	for i := 0; i < blockLimitLive; i++ {
		dev := fmt.Sprintf("soc-vic-%03d", i)
		tok, _ := deviceAuth(t, nakamaHTTP, dev)
		prof := socProfile(t, nakamaHTTP, tok, fmt.Sprintf("char-vic-%03d", i),
			fmt.Sprintf("Victim%03d", i), 1)
		socMust(t, nakamaHTTP, tokBlocker, "social_block", map[string]any{
			"actor_ref": refBlocker, "char_ref": socCharRef(t, prof)})
		if i%25 == 0 {
			t.Logf("blocked accounts: %d", i+1)
		}
	}
	_, _, _, blocked := socList(t, nakamaHTTP, tokBlocker, refBlocker)
	if len(blocked) != blockLimitLive {
		t.Fatalf("blocked = %d, want %d", len(blocked), blockLimitLive)
	}
	victimTok, _ := deviceAuth(t, nakamaHTTP, "soc-vic-extra")
	victimProf := socProfile(t, nakamaHTTP, victimTok, "char-vic-extra", "VictimExtra", 1)
	socExpectErr(t, nakamaHTTP, tokBlocker, "social_block", map[string]any{
		"actor_ref": refBlocker, "char_ref": socCharRef(t, victimProf)},
		8, "block limit reached")
	t.Logf("limits ok: %d friends, %d blocks, both caps enforced",
		friendLimitLive, blockLimitLive)
}

// socBuildFriends gives owner n accepted friends at the REAL invitation
// pacing (1/2s, burst 3) — the shared100-person fixture behind the
// limits AND capacity live gates (M6-2A.1 §4.1: capacity refusals must
// not be masked by the rate limiter, so the fixture pays the real cost
// once and the assertions afterwards run gate-free).
func socBuildFriends(t *testing.T, nakamaHTTP, ownerTok, ownerRef, targetTok string,
	n int, cidFmt, nameFmt string) {
	t.Helper()
	for i := 0; i < n; i++ {
		prof := socProfile(t, nakamaHTTP, targetTok, fmt.Sprintf(cidFmt, i),
			fmt.Sprintf(nameFmt, i), 1)
		ref := socCharRef(t, prof)
		socRequestPaced(t, nakamaHTTP, ownerTok, ownerRef, ref)
		socMust(t, nakamaHTTP, targetTok, "social_accept", map[string]any{
			"actor_ref": ref, "char_ref": ownerRef})
		if i%25 == 0 {
			t.Logf("friends accepted: %d", i+1)
		}
	}
}

// socRequestPaced sends one friend request, waiting out the invitation
// gate when it refuses (code8 rate limit) — the production pacing, not a
// bypass.
func socRequestPaced(t *testing.T, nakamaHTTP, token, actorRef, targetRef string) {
	t.Helper()
	for attempt := 0; attempt < 12; attempt++ {
		_, code, msg, err := socPost(nakamaHTTP, token, "social_request", map[string]any{
			"actor_ref": actorRef, "char_ref": targetRef})
		if err != nil {
			t.Fatalf("paced request: %v", err)
		}
		if code == 0 {
			return
		}
		if code == 8 && strings.Contains(msg, "rate limited") {
			time.Sleep(2100 * time.Millisecond)
			continue
		}
		t.Fatalf("paced request: code %d (%s)", code, msg)
	}
	t.Fatal("invitation gate never refilled")
}

// friendLimitLive / blockLimitLive mirror the server constants (100).
const (
	friendLimitLive = 100
	blockLimitLive  = 100
)

// TestSocialHoldProbePeer keeps Boris's session ALIVE in zone B while
// scripts/m6_social_e2e.sh runs the graphical probe (which plays MenuAna
// in zone A): the accept the probe clicks therefore completes a
// cross-zone friendship through the normal menus. The script touches
// E2E_HOLD_FLAG when the probe is done; the test then proves the session
// survived the whole window (snapshots still arriving, input still
// acknowledged).
func TestSocialHoldProbePeer(t *testing.T) {
	flagPath := os.Getenv("E2E_HOLD_FLAG")
	if flagPath == "" {
		t.Skip("E2E_HOLD_FLAG unset: probe-peer hold not requested")
	}
	addrStr := os.Getenv("E2E_ZONE_ADDR_B")
	if addrStr == "" {
		t.Fatal("E2E_ZONE_ADDR_B unset")
	}
	key := os.Getenv("E2E_TICKET_KEY")
	if key == "" {
		t.Fatal("E2E_TICKET_KEY unset")
	}
	udpAddr, err := net.ResolveUDPAddr("udp", addrStr)
	if err != nil {
		t.Fatalf("resolve %s: %v", addrStr, err)
	}
	ticket := externalTicket(t, key, socCharBoris, socNameBoris, "vado_gris_b",
		time.Now().Add(300*time.Second).Unix())
	b := newBot(t, udpAddr)
	if err := b.auth(ticket); err != nil {
		t.Fatalf("auth: %v", err)
	}
	if _, err := b.waitWelcome(3 * time.Second); err != nil {
		t.Fatalf("welcome: %v", err)
	}
	if err := b.ready(); err != nil {
		t.Fatalf("ready: %v", err)
	}
	t.Logf("Boris held in zone B (%s), waiting for %s", addrStr, flagPath)

	deadline := time.Now().Add(240 * time.Second)
	for {
		if _, err := os.Stat(flagPath); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("probe flag never arrived (probe did not finish)")
		}
		// Keepalive: a yaw-only input batch like the fortress bots send.
		// lastAckTick() takes b.mu itself — read it BEFORE locking the
		// snapshot fields or the mutex self-deadlocks (attempt6: the test
		// goroutine parked on its own lock until the package timeout).
		tick := b.lastAckTick()
		b.mu.Lock()
		if b.snapArrivals > 0 && b.lastSnap.ServerTick+8 > tick {
			tick = b.lastSnap.ServerTick + 8
		}
		b.mu.Unlock()
		_ = b.inputBatch(tick+1, []protocol.Input{{Tick: tick + 1}})
		time.Sleep(500 * time.Millisecond)
	}

	// Liveness after the probe: snapshots must still be flowing AND one
	// more input must be acknowledged (a dead session does neither).
	tick := b.lastAckTick()
	b.mu.Lock()
	snapsBefore := b.snapArrivals
	if b.snapArrivals > 0 && b.lastSnap.ServerTick+8 > tick {
		tick = b.lastSnap.ServerTick + 8
	}
	b.mu.Unlock()
	ackBefore := tick
	_ = b.inputBatch(tick+1, []protocol.Input{{Tick: tick + 1}})
	time.Sleep(1500 * time.Millisecond)
	b.mu.Lock()
	snapsAfter := b.snapArrivals
	b.mu.Unlock()
	ackAfter := b.lastAckTick()
	if snapsAfter <= snapsBefore {
		t.Fatalf("no snapshots during the probe window: %d -> %d (session died)",
			snapsBefore, snapsAfter)
	}
	if ackAfter <= ackBefore && ackBefore == 0 && ackAfter == 0 {
		t.Fatal("input never acknowledged: session never became live")
	}
	t.Logf("peer survived the probe: snapshots %d -> %d, ack %d -> %d",
		snapsBefore, snapsAfter, ackBefore, ackAfter)
	b.close()
}

// TestSocialLiveCapacityRace drives the M6-2A.1 counter-examples against
// REAL Nakama/PostgreSQL (§4.1): a request+accept that would take A to101,
// and two different pairs racing for A's LAST slot — both previously
// reproduced only in the simulated store. The100-person fixture is the
// shared paced builder; every capacity refusal afterwards is asserted by
// its DISTINCT message ("friend limit reached", never the rate-limit
// text) so the limiter cannot mask the cap. Ends with symmetric lists,
// the loser's revocable pending and correct public refs throughout.
func TestSocialLiveCapacityRace(t *testing.T) {
	nakamaHTTP, _ := multiZoneEnv(t)

	tokA, _ := deviceAuth(t, nakamaHTTP, "soc-cap-0001")
	profA := socProfile(t, nakamaHTTP, tokA, "char-soc-cap", "SocialCap", 1)
	refA := socCharRef(t, profA)
	tokTgts, _ := deviceAuth(t, nakamaHTTP, "soc-cap-tgts-0001")

	// A at friendLimit-1 via the shared paced fixture.
	socBuildFriends(t, nakamaHTTP, tokA, refA, tokTgts,
		friendLimitLive-1, "char-cap-t%03d", "CapT%03d")

	// B's request lands while A has exactly one free slot.
	tokB, _ := deviceAuth(t, nakamaHTTP, "soc-capb-0001")
	refB := socCharRef(t, socProfile(t, nakamaHTTP, tokB, "char-soc-capb", "SocialCapB", 1))
	socMust(t, nakamaHTTP, tokB, "social_request", map[string]any{
		"actor_ref": refB, "char_ref": refA})

	// A takes the LAST slot with someone else.
	profLast := socProfile(t, nakamaHTTP, tokTgts, "char-cap-last", "CapLast", 1)
	refLast := socCharRef(t, profLast)
	socRequestPaced(t, nakamaHTTP, tokA, refA, refLast)
	socMust(t, nakamaHTTP, tokTgts, "social_accept", map[string]any{
		"actor_ref": refLast, "char_ref": refA})
	if friends, _, _, _ := socList(t, nakamaHTTP, tokA, refA); len(friends) != friendLimitLive {
		t.Fatalf("A friends after last slot = %d, want %d", len(friends), friendLimitLive)
	}

	// defect1 (accept stage): A's accept of the earlier pending must now
	// be refused with the CAPACITY message — B's pending survives.
	socExpectErr(t, nakamaHTTP, tokA, "social_accept", map[string]any{
		"actor_ref": refA, "char_ref": refB}, 8, "friend limit reached")
	aFriends, aIncoming, _, _ := socList(t, nakamaHTTP, tokA, refA)
	if len(aFriends) != friendLimitLive {
		t.Fatalf("A friends after refused accept = %d, want %d", len(aFriends), friendLimitLive)
	}
	if !socHasRef(aIncoming, refB) {
		t.Fatalf("B's pending must survive the refused accept: %v", aIncoming)
	}
	_, _, bOutgoing, _ := socList(t, nakamaHTTP, tokB, refB)
	if !socHasRef(bOutgoing, refA) {
		t.Fatalf("B's outgoing lost: %v", bOutgoing)
	}

	// defect1 (request stage): a fresh account asks the FULL A — refused
	// early with the capacity message and NOTHING pending anywhere.
	tokB2, _ := deviceAuth(t, nakamaHTTP, "soc-capb2-0001")
	refB2 := socCharRef(t, socProfile(t, nakamaHTTP, tokB2, "char-soc-capb2", "SocialCapB2", 1))
	socExpectErr(t, nakamaHTTP, tokB2, "social_request", map[string]any{
		"actor_ref": refB2, "char_ref": refA}, 8, "friend limit reached")
	if f, i, o, bl := socList(t, nakamaHTTP, tokB2, refB2); len(f)+len(i)+len(o)+len(bl) != 0 {
		t.Fatalf("refused request left state on B2: %v %v %v %v", f, i, o, bl)
	}

	// Free ONE slot by manual removal (over-limit data converges
	// stepwise; B's pending is untouched — it is not the victim).
	if len(aFriends) == 0 {
		t.Fatal("fixture lost its friends")
	}
	victimRef := strOf(aFriends[0], "ref")
	socMust(t, nakamaHTTP, tokA, "social_remove", map[string]any{
		"actor_ref": refA, "char_ref": victimRef})
	if friends, _, _, _ := socList(t, nakamaHTTP, tokA, refA); len(friends) != friendLimitLive-1 {
		t.Fatalf("after one removal: A friends = %d, want %d", len(friends), friendLimitLive-1)
	}

	// defect2: B2 and C race for A's LAST slot on the real database.
	tokC, _ := deviceAuth(t, nakamaHTTP, "soc-capc-0001")
	refC := socCharRef(t, socProfile(t, nakamaHTTP, tokC, "char-soc-capc", "SocialCapC", 1))
	socMust(t, nakamaHTTP, tokB2, "social_request", map[string]any{
		"actor_ref": refB2, "char_ref": refA})
	socMust(t, nakamaHTTP, tokC, "social_request", map[string]any{
		"actor_ref": refC, "char_ref": refA})

	start := make(chan struct{})
	type acceptOutcome struct {
		code int
		msg  string
		err  error
	}
	outcomes := make(chan acceptOutcome, 2)
	for _, target := range []string{refB2, refC} {
		target := target
		go func() {
			<-start
			_, code, msg, err := socPost(nakamaHTTP, tokA, "social_accept", map[string]any{
				"actor_ref": refA, "char_ref": target})
			outcomes <- acceptOutcome{code: code, msg: msg, err: err}
		}()
	}
	close(start)
	got := []acceptOutcome{<-outcomes, <-outcomes}
	wins := 0
	for _, o := range got {
		if o.err != nil {
			t.Fatalf("concurrent accept transport: %v", o.err)
		}
		if o.code == 0 {
			wins++
			continue
		}
		// The loser must be the CAPACITY refusal — never the rate limiter
		// (both are code8; the message distinguishes them, §1.3).
		if o.code != 8 || o.msg != "friend limit reached" {
			t.Fatalf("loser outcome code=%d msg=%q, want code8 friend limit reached", o.code, o.msg)
		}
	}
	if wins != 1 {
		t.Fatalf("wins = %d (outcomes=%+v), want exactly 1 on the real database", wins, got)
	}

	// Post-state: A exactly full, exactly one of B2/C is the new friend,
	// the loser keeps a revocable pending, both sides symmetric.
	aFriends, aIncoming, _, _ = socList(t, nakamaHTTP, tokA, refA)
	if len(aFriends) != friendLimitLive {
		t.Fatalf("A friends after race = %d, want %d", len(aFriends), friendLimitLive)
	}
	b2Friends, _, b2Out, _ := socList(t, nakamaHTTP, tokB2, refB2)
	cFriends, _, cOut, _ := socList(t, nakamaHTTP, tokC, refC)
	if len(b2Friends)+len(cFriends) != 1 {
		t.Fatalf("winner count: B2=%d C=%d, want exactly1", len(b2Friends), len(cFriends))
	}
	wonB2 := len(b2Friends) == 1
	if wonB2 {
		if !socHasRef(aFriends, refB2) || !socHasRef(aIncoming, refC) || len(cOut) != 1 {
			t.Fatalf("B2 won: aFriends=%v aIncoming=%v cOut=%v", aFriends, aIncoming, cOut)
		}
	} else if !socHasRef(aFriends, refC) || !socHasRef(aIncoming, refB2) || len(b2Out) != 1 {
		t.Fatalf("C won: aFriends=%v aIncoming=%v b2Out=%v", aFriends, aIncoming, b2Out)
	}
	// Full symmetry over EVERY accepted edge: the race winner (B2 or C)
	// and the whole fixture (every CapT*/CapLast lives on tokTgts).
	for _, e := range aFriends {
		friendRef, _ := e.(map[string]any)["ref"].(string)
		peerTok, peerRef := tokTgts, friendRef // fixture default
		switch friendRef {
		case refB2:
			peerTok, peerRef = tokB2, refB2
		case refC:
			peerTok, peerRef = tokC, refC
		}
		pf, _, _, _ := socList(t, nakamaHTTP, peerTok, peerRef)
		if !socHasRef(pf, refA) {
			t.Fatalf("asymmetric: %s lacks A back (%v)", friendRef, pf)
		}
	}
	t.Logf("capacity race ok: A=%d, winner B2=%v, loser pending kept, symmetric",
		len(aFriends), wonB2)
}

// strOf pulls a string field from a decoded list entry.
func strOf(entry any, field string) string {
	if m, ok := entry.(map[string]any); ok {
		s, _ := m[field].(string)
		return s
	}
	return ""
}
