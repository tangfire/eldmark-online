package e2e

// M6-1 live multi-zone control plane (requirements5 and8):
//
//	MULTI_ZONE_E2E=1 NAKAMA_HTTP=127.0.0.1:8450 ZONE_TICKET_KEY=... \
//	  go test -run TestMultiZoneLive ./internal/e2e/
//
// Two REAL go-zone processes (the same cmd/go-zone binary the graphical
// script runs, built here so the test is self-contained) heartbeat into the
// running Nakama registry. The test covers registration, the /status
// observability endpoint (zone id, tick, sessions, capacity, draining,
// endpoint), allocation (explicit / least-loaded / unknown), the idempotent
// handoff_save barrier, a live session count, and kill -> lost -> restart ->
// recovery. scripts/m6_zone_switch_e2e.sh runs it between the compose stack
// and the graphical run; without the gate the test costs one Skip.

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	envMultiZone    = "MULTI_ZONE_E2E"
	mzZoneAUDP      = 24710
	mzZoneAMetrics  = 24711
	mzZoneBUDP      = 24712
	mzZoneBMetrics  = 24713
	mzMaxPlayers    = 64
	mzZoneAID       = "mz_live_a"
	mzZoneBID       = "mz_live_b"
	mzCharID        = "char-mz-live"
	mzCharName      = "MzLive"
	mzDevice        = "mz-live-0001"
	mzRegisterWait  = 20 * time.Second
	mzLostWait      = 15 * time.Second
	mzRecoverWait   = 15 * time.Second
	mzStatusWait    = 10 * time.Second
	mzSessionsWait  = 5 * time.Second
	mzPollInterval  = 250 * time.Millisecond
	mzUnknownZoneID = "mz_not_a_zone"
)

func multiZoneEnv(t *testing.T) (nakamaHTTP, ticketKey string) {
	t.Helper()
	if os.Getenv(envMultiZone) != "1" {
		t.Skipf("%s != 1: live multi-zone e2e disabled", envMultiZone)
	}
	nakamaHTTP = os.Getenv(envNakama)
	ticketKey = os.Getenv(envTicket)
	if nakamaHTTP == "" || ticketKey == "" {
		t.Fatalf("set %s and %s", envNakama, envTicket)
	}
	return nakamaHTTP, ticketKey
}

// --- real zone processes ---------------------------------------------------

// zoneProc is one running cmd/go-zone process bound to fixed ports (the
// graphical script's layout, offset so both can coexist with leftovers).
type zoneProc struct {
	zoneID      string
	udpPort     int
	metricsPort int
	cmd         *exec.Cmd
	logPath     string
	logFile     *os.File
	stopped     bool
}

// buildZoneBinary compiles cmd/go-zone from the module root (tests run with
// cwd = internal/e2e).
func buildZoneBinary(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above " + dir)
		}
		dir = parent
	}
	out := filepath.Join(t.TempDir(), "go-zone")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", out, "./cmd/go-zone")
	cmd.Dir = dir
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build go-zone: %v\n%s", err, raw)
	}
	return out
}

func startZoneProc(t *testing.T, bin, zoneID string, udpPort, metricsPort int,
	nakamaHTTP, ticketKey string) *zoneProc {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), zoneID+".log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	p := &zoneProc{zoneID: zoneID, udpPort: udpPort, metricsPort: metricsPort,
		logPath: logPath, logFile: logFile}
	p.cmd = exec.Command(bin,
		"-addr", fmt.Sprintf("127.0.0.1:%d", udpPort),
		"-zone", zoneID,
		"-metrics", fmt.Sprintf("127.0.0.1:%d", metricsPort),
		"-max-players", strconv.Itoa(mzMaxPlayers),
		"-ticket-key", ticketKey,
		"-nakama-addr", nakamaHTTP,
		"-public-host", "127.0.0.1")
	p.cmd.Stdout = logFile
	p.cmd.Stderr = logFile
	if err := p.cmd.Start(); err != nil {
		t.Fatalf("start zone %s: %v", zoneID, err)
	}
	t.Cleanup(func() {
		p.stop()
		_ = logFile.Close()
	})
	return p
}

// stop kills the process once (Cleanup and the kill phase may both call it).
func (p *zoneProc) stop() {
	if p.stopped || p.cmd.Process == nil {
		return
	}
	p.stopped = true
	_ = p.cmd.Process.Kill()
	_, _ = p.cmd.Process.Wait()
}

// logTail returns the last ~600 bytes of the zone log for failure messages.
func (p *zoneProc) logTail() string {
	raw, err := os.ReadFile(p.logPath)
	if err != nil {
		return p.logPath + ": " + err.Error()
	}
	if len(raw) > 600 {
		raw = raw[len(raw)-600:]
	}
	return p.logPath + ":\n" + string(raw)
}

// waitStatus polls the zone's /status endpoint until it answers.
func (p *zoneProc) waitStatus(t *testing.T, timeout time.Duration) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		status, err := p.fetchStatus()
		if err == nil {
			return status
		}
		lastErr = err
		time.Sleep(mzPollInterval)
	}
	t.Fatalf("zone %s /status never answered: %v\n%s", p.zoneID, lastErr, p.logTail())
	return nil
}

func (p *zoneProc) fetchStatus() (map[string]any, error) {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/status", p.metricsPort))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", string(raw), err)
	}
	return out, nil
}

// --- registry helpers ------------------------------------------------------

// mzZones lists the registry as the control plane sees it right now.
func mzZones(t *testing.T, nakamaHTTP, token string) []map[string]any {
	t.Helper()
	inner := mustRPC(t, nakamaHTTP, token, "get_zones", map[string]any{})
	raw, ok := inner["zones"].([]any)
	if !ok {
		t.Fatalf("get_zones payload: %v", inner)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if rec, ok := item.(map[string]any); ok {
			out = append(out, rec)
		}
	}
	return out
}

func mzFind(zones []map[string]any, zoneID string) (map[string]any, bool) {
	for _, rec := range zones {
		if rec["zone_id"] == zoneID {
			return rec, true
		}
	}
	return nil, false
}

func mzWaitStatus(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(mzPollInterval)
	}
	t.Fatalf("timeout waiting for %s", what)
}

// mzJoin issues join_zone and returns the inner payload plus the gRPC code.
func mzJoin(t *testing.T, nakamaHTTP, token, zoneID string) (map[string]any, int) {
	t.Helper()
	// Realm intent (M6-2A): join_zone creates a fresh character only when
	// the identity intent is complete (name + open realm); without it the
	// RPC rejects with ErrRealmUnset.
	payload := map[string]any{"character_id": mzCharID, "character_name": mzCharName, "realm": 1}
	if zoneID != "" {
		payload["zone_id"] = zoneID
	}
	return rpc(t, nakamaHTTP, token, "join_zone", payload)
}

// --- the test --------------------------------------------------------------

// TestMultiZoneLive drives the M6-1 control plane against two real zone
// processes: registration and heartbeat, /status observability, allocation,
// the idempotent handoff save, and kill -> lost -> restart -> recovery.
func TestMultiZoneLive(t *testing.T) {
	nakamaHTTP, ticketKey := multiZoneEnv(t)
	bin := buildZoneBinary(t)

	zoneA := startZoneProc(t, bin, mzZoneAID, mzZoneAUDP, mzZoneAMetrics,
		nakamaHTTP, ticketKey)
	zoneB := startZoneProc(t, bin, mzZoneBID, mzZoneBUDP, mzZoneBMetrics,
		nakamaHTTP, ticketKey)

	//1. Registration: both zones must be live in the registry (the reporter
	// beats every2 s; the first beat is immediate).
	zoneA.waitStatus(t, mzStatusWait)
	zoneB.waitStatus(t, mzStatusWait)
	token, _ := deviceAuth(t, nakamaHTTP, mzDevice)
	mzWaitStatus(t, "both zones registered live", mzRegisterWait, func() bool {
		zones := mzZones(t, nakamaHTTP, token)
		ra, okA := mzFind(zones, mzZoneAID)
		rb, okB := mzFind(zones, mzZoneBID)
		return okA && okB && ra["status"] == "live" && rb["status"] == "live"
	})

	//2. /status observability (requirement8): zone id, tick, sessions,
	// capacity, draining and endpoint for every zone.
	statusA := zoneA.waitStatus(t, mzStatusWait)
	statusB := zoneB.waitStatus(t, mzStatusWait)
	t.Logf("zone_a /status: %v", statusA)
	t.Logf("zone_b /status: %v", statusB)
	for _, tc := range []struct {
		st       map[string]any
		zoneID   string
		endpoint string
	}{{statusA, mzZoneAID, fmt.Sprintf("127.0.0.1:%d", mzZoneAUDP)},
		{statusB, mzZoneBID, fmt.Sprintf("127.0.0.1:%d", mzZoneBUDP)}} {
		if tc.st["zone_id"] != tc.zoneID {
			t.Errorf("/status zone_id = %v, want %s", tc.st["zone_id"], tc.zoneID)
		}
		if tc.st["endpoint"] != tc.endpoint {
			t.Errorf("/status endpoint = %v, want %s", tc.st["endpoint"], tc.endpoint)
		}
		if tick, _ := tc.st["tick"].(float64); tick < 1 {
			t.Errorf("/status %s tick = %v, want > 0", tc.zoneID, tc.st["tick"])
		}
		if max, _ := tc.st["max_sessions"].(float64); int(max) != mzMaxPlayers {
			t.Errorf("/status %s max_sessions = %v, want %d", tc.zoneID, tc.st["max_sessions"], mzMaxPlayers)
		}
		if sessions, ok := tc.st["sessions"].(float64); !ok || sessions < 0 {
			t.Errorf("/status %s sessions = %v, want a count", tc.zoneID, tc.st["sessions"])
		}
		if draining, ok := tc.st["draining"].(bool); !ok || draining {
			t.Errorf("/status %s draining = %v, want false", tc.zoneID, tc.st["draining"])
		}
	}

	//3. Allocation: explicit zone (strict), empty request (least-loaded —
	// both idle, so the lexicographic tie-break picks A) and unknown zone
	// (error).
	joinedB, code := mzJoin(t, nakamaHTTP, token, mzZoneBID)
	if code != 0 {
		t.Fatalf("join_zone(%s) code %d", mzZoneBID, code)
	}
	if joinedB["zone_id"] != mzZoneBID || joinedB["host"] != "127.0.0.1" ||
		int(joinedB["port"].(float64)) != mzZoneBUDP {
		t.Fatalf("join_zone(%s) landed on %v", mzZoneBID, joinedB)
	}
	if ticket, _ := joinedB["ticket"].(string); ticket == "" {
		t.Fatal("join_zone(B) returned no ticket")
	}
	if proto, _ := joinedB["protocol_version"].(float64); proto < 1 {
		t.Errorf("join_zone(B) protocol_version = %v", joinedB["protocol_version"])
	}
	joinedAny, code := mzJoin(t, nakamaHTTP, token, "")
	if code != 0 {
		t.Fatalf("join_zone() code %d", code)
	}
	if joinedAny["zone_id"] != mzZoneAID {
		t.Errorf("least-loaded join picked %v, want idle tie-break %s",
			joinedAny["zone_id"], mzZoneAID)
	}
	if _, code = mzJoin(t, nakamaHTTP, token, mzUnknownZoneID); code == 0 {
		t.Fatalf("join_zone(%s) unexpectedly succeeded", mzUnknownZoneID)
	} else {
		t.Logf("join_zone(%s) rejected with code %d (expected)", mzUnknownZoneID, code)
	}

	//4. The pre-switch save barrier: same save_id twice -> duplicate receipt
	// with the identical authoritative snapshot (nothing travels back).
	saveID := fmt.Sprintf("mz-%d", time.Now().UnixNano())
	savePayload := map[string]any{"character_id": mzCharID, "save_id": saveID,
		"from_zone": mzZoneAID}
	first := mustRPC(t, nakamaHTTP, token, "handoff_save", savePayload)
	if dup, _ := first["duplicate"].(bool); dup {
		t.Fatalf("first handoff_save reported duplicate: %v", first)
	}
	second := mustRPC(t, nakamaHTTP, token, "handoff_save", savePayload)
	if dup, _ := second["duplicate"].(bool); !dup {
		t.Fatalf("repeated save_id not marked duplicate: %v", second)
	}
	for _, field := range []string{"level", "xp_total", "gold"} {
		if first[field] != second[field] {
			t.Errorf("handoff_save snapshot drifted on %s: %v -> %v",
				field, first[field], second[field])
		}
	}
	t.Logf("handoff_save receipt: level=%v xp=%v gold=%v (duplicate replay ok)",
		first["level"], first["xp_total"], first["gold"])

	//5. A real session on A must show up in /status (requirement8's live
	// connection count).
	ticketA := func() string {
		joined, code := mzJoin(t, nakamaHTTP, token, mzZoneAID)
		if code != 0 {
			t.Fatalf("join_zone(%s) code %d", mzZoneAID, code)
		}
		tk, _ := joined["ticket"].(string)
		if tk == "" {
			t.Fatalf("join_zone(%s) returned no ticket", mzZoneAID)
		}
		return tk
	}()
	botA := newBot(t, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: mzZoneAUDP})
	if err := botA.auth(ticketA); err != nil {
		t.Fatalf("auth on A: %v", err)
	}
	if _, err := botA.waitWelcome(5 * time.Second); err != nil {
		t.Fatalf("welcome on A: %v", err)
	}
	if err := botA.ready(); err != nil {
		t.Fatalf("ready on A: %v", err)
	}
	if _, err := botA.waitSpawnNamed(mzCharName, 5*time.Second); err != nil {
		t.Fatalf("own spawn on A: %v", err)
	}
	mzWaitStatus(t, "one live session on zone A", mzSessionsWait, func() bool {
		st, err := zoneA.fetchStatus()
		if err != nil {
			return false
		}
		sessions, _ := st["sessions"].(float64)
		return int(sessions) == 1
	})
	st, _ := zoneA.fetchStatus()
	t.Logf("zone_a with a live session: tick=%v sessions=%v/%v draining=%v",
		st["tick"], st["sessions"], st["max_sessions"], st["draining"])
	botA.close()

	//6. Kill A: the heartbeat TTL must mark it lost while B stays live, and
	// an explicit join to the dead zone must fail.
	zoneA.stop()
	mzWaitStatus(t, "zone A lost, zone B live", mzLostWait, func() bool {
		zones := mzZones(t, nakamaHTTP, token)
		ra, okA := mzFind(zones, mzZoneAID)
		rb, okB := mzFind(zones, mzZoneBID)
		return okA && ra["status"] == "lost" && okB && rb["status"] == "live"
	})
	if _, code := mzJoin(t, nakamaHTTP, token, mzZoneAID); code == 0 {
		t.Fatalf("join_zone(%s) succeeded while the zone was dead", mzZoneAID)
	} else {
		t.Logf("join_zone(%s) while dead rejected with code %d (expected)", mzZoneAID, code)
	}

	//7. Restart A on the same ports: it must re-register and accept joins
	// again (control-plane recovery).
	zoneA = startZoneProc(t, bin, mzZoneAID, mzZoneAUDP, mzZoneAMetrics,
		nakamaHTTP, ticketKey)
	mzWaitStatus(t, "zone A live again after restart", mzRecoverWait, func() bool {
		zones := mzZones(t, nakamaHTTP, token)
		ra, ok := mzFind(zones, mzZoneAID)
		return ok && ra["status"] == "live"
	})
	statusA = zoneA.waitStatus(t, mzStatusWait)
	t.Logf("zone_a after restart /status: %v", statusA)
	if draining, _ := statusA["draining"].(bool); draining {
		t.Errorf("restarted zone A is draining: %v", statusA["draining"])
	}
	if uptime, _ := statusA["uptime_sec"].(float64); uptime >= 60 {
		t.Errorf("restarted zone A uptime_sec = %v, want a fresh process", uptime)
	}
	joinedBack, code := mzJoin(t, nakamaHTTP, token, mzZoneAID)
	if code != 0 || joinedBack["zone_id"] != mzZoneAID {
		t.Fatalf("join_zone(%s) after restart: code %d payload %v", mzZoneAID, code, joinedBack)
	}
	if ticket, _ := joinedBack["ticket"].(string); ticket == "" {
		t.Fatal("join_zone(A) after restart returned no ticket")
	}
	if strings.TrimSpace(fmt.Sprint(joinedBack["host"])) == "" {
		t.Fatal("join_zone(A) after restart returned no host")
	}

	// Final capacity/tick summary for the run log (the script also snapshots
	// /status into the results directory).
	t.Logf("recovered zone_a tick=%v sessions=%v/%v; zone_b /status: %v",
		statusA["tick"], statusA["sessions"], statusA["max_sessions"],
		func() map[string]any {
			st, err := zoneB.fetchStatus()
			if err != nil {
				return map[string]any{"error": err.Error()}
			}
			return st
		}())
}
