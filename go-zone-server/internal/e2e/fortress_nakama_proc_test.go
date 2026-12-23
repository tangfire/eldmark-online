package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/fortressstore"
)

// M7-01 §E: real cmd/go-zone process with -fortress-store=nakama against an
// isolated HTTP contract fake mirroring Nakama's production fortress Storage
// handlers. Proves main.go wiring, the async FortressPersistence worker over
// HTTP, and reload after a process restart without Docker. The real
// Nakama/PostgreSQL container acceptance remains BLOCKED (Docker rc=124) and
// is covered by scripts/m7_real_nakama_e2e.sh when Docker responds.

type procFortressEntry struct {
	FortressID string          `json:"fortress_id"`
	Record     json.RawMessage `json:"record"`
	Version    int64           `json:"version"`
}

type procFortressFake struct {
	mu        sync.Mutex
	key       []byte
	entries   map[string]procFortressEntry
	loads     int
	puts      int
	conflicts int
	badSigs   int
}

func newProcFortressFake(key []byte) *procFortressFake {
	return &procFortressFake{key: key, entries: map[string]procFortressEntry{}}
}

func (f *procFortressFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/v2/account/authenticate/device" {
		_, _ = io.WriteString(w, `{"token":"proc-token"}`)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/v2/rpc/") {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer proc-token" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	rpcID := strings.TrimPrefix(r.URL.Path, "/v2/rpc/")
	raw, _ := io.ReadAll(r.Body)
	var wrapped string
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var inner any
	switch rpcID {
	case fortressstore.RpcIDFortressStateLoad:
		var req struct {
			ZoneID string `json:"zone_id"`
			TS     int64  `json:"ts"`
			Sig    string `json:"sig"`
		}
		if err := json.Unmarshal([]byte(wrapped), &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.loads++
		if req.Sig != fortressstore.SignFortressLoad(req.ZoneID, req.TS, f.key) {
			f.badSigs++
			w.WriteHeader(http.StatusForbidden)
			return
		}
		list := make([]procFortressEntry, 0, len(f.entries))
		for _, e := range f.entries {
			list = append(list, e)
		}
		inner = map[string]any{"entries": list}
	case fortressstore.RpcIDFortressStateGet:
		var req struct {
			FortressID string `json:"fortress_id"`
			TS         int64  `json:"ts"`
			Sig        string `json:"sig"`
		}
		if err := json.Unmarshal([]byte(wrapped), &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Sig != fortressstore.SignFortressGet(req.FortressID, req.TS, f.key) {
			f.badSigs++
			w.WriteHeader(http.StatusForbidden)
			return
		}
		e, ok := f.entries[req.FortressID]
		if ok {
			inner = map[string]any{"found": true, "entry": e}
		} else {
			inner = map[string]any{"found": false}
		}
	case fortressstore.RpcIDFortressStatePut:
		var req struct {
			FortressID      string          `json:"fortress_id"`
			Record          json.RawMessage `json:"record"`
			ExpectedVersion int64           `json:"expected_version"`
			TS              int64           `json:"ts"`
			Sig             string          `json:"sig"`
		}
		if err := json.Unmarshal([]byte(wrapped), &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.puts++
		if req.Sig != fortressstore.SignFortressPut(req.FortressID, req.ExpectedVersion, req.TS, req.Record, f.key) {
			f.badSigs++
			w.WriteHeader(http.StatusForbidden)
			return
		}
		cur, exists := f.entries[req.FortressID]
		if (exists && cur.Version != req.ExpectedVersion) || (!exists && req.ExpectedVersion != 0) {
			f.conflicts++
			resp := map[string]any{"ok": false, "conflict": true}
			if exists {
				resp["entry"] = cur
			}
			inner = resp
			break
		}
		next := procFortressEntry{FortressID: req.FortressID,
			Record: append(json.RawMessage(nil), req.Record...), Version: req.ExpectedVersion + 1}
		f.entries[req.FortressID] = next
		inner = map[string]any{"ok": true, "conflict": false, "entry": next}
	default:
		// Heartbeat/settle/other background workers of this isolated process:
		// a benign empty RPC answer keeps the process quiet.
		inner = map[string]any{}
	}
	payload, _ := json.Marshal(inner)
	env, _ := json.Marshal(map[string]string{"payload": string(payload)})
	_, _ = w.Write(env)
}

func (f *procFortressFake) snapshot() (loads, puts, conflicts, bad int, entries []procFortressEntry) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range f.entries {
		entries = append(entries, e)
	}
	return f.loads, f.puts, f.conflicts, f.badSigs, entries
}

func startFortressNakamaProc(t *testing.T, bin, zoneID string, udpPort, metricsPort int,
	nakamaAddr, ticketKey string) (*exec.Cmd, string) {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), zoneID+".log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin,
		"-addr", fmt.Sprintf("127.0.0.1:%d", udpPort),
		"-zone", zoneID,
		"-metrics", fmt.Sprintf("127.0.0.1:%d", metricsPort),
		"-ticket-key", ticketKey,
		"-nakama-addr", nakamaAddr,
		"-fortress", "-fortress-store", "nakama",
		"-dummy=false", "-heartbeat", "0")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		t.Fatalf("start fortress zone: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
		_ = logFile.Close()
	})
	return cmd, logPath
}

func fetchMetrics(t *testing.T, port int) string {
	t.Helper()
	client := &http.Client{Timeout: time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/metrics", port))
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return string(raw)
}

func waitFortressMetric(t *testing.T, cmd *exec.Cmd, logPath string, port int, pattern string) string {
	t.Helper()
	re := regexp.MustCompile("^" + pattern + "$")
	deadline := time.Now().Add(8 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		last = fetchMetrics(t, port)
		for _, line := range strings.Split(last, "\n") {
			if re.MatchString(strings.TrimSpace(line)) {
				return line
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	raw, _ := os.ReadFile(logPath)
	tail := string(raw)
	if len(tail) > 1200 {
		tail = tail[len(tail)-1200:]
	}
	t.Fatalf("metric %q never appeared (last metrics:\n%s\nlog:\n%s)", pattern, last, tail)
	return ""
}

func stopFortressProc(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
	cmd.Process = nil
}

func TestZoneProcessFortressNakamaStorageWriteAndRestart(t *testing.T) {
	fake := newProcFortressFake(testKey)
	srv := httptest.NewServer(fake)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	bin := buildZoneBinary(t)
	zoneID := "vado_gris"
	const key = "vado_gris_fort"

	// First process: empty Storage -> Load returns no entries -> initial state
	// pending -> async worker PUTs version 1 over HTTP.
	udp1, metrics1 := freeUDPPort(t), freeTCPPort(t)
	cmd1, log1 := startFortressNakamaProc(t, bin, zoneID, udp1, metrics1, addr, string(testKey))
	putLine := waitFortressMetric(t, cmd1, log1, metrics1, "game_fortress_persist_put_ok [1-9][0-9]*")
	loads, puts, conflicts, bad, entries := fake.snapshot()
	if len(entries) != 1 || entries[0].FortressID != key || entries[0].Version != 1 {
		t.Fatalf("after first process entries=%+v", entries)
	}
	if bad != 0 || conflicts != 0 || puts < 1 || loads < 1 {
		t.Fatalf("first process counters loads=%d puts=%d conflicts=%d bad=%d", loads, puts, conflicts, bad)
	}
	stopFortressProc(cmd1)

	// Second process (restart): loads version 1 from the fake Nakama Storage;
	// no pending initial write is needed.
	udp2, metrics2 := freeUDPPort(t), freeTCPPort(t)
	cmd2, log2 := startFortressNakamaProc(t, bin, zoneID, udp2, metrics2, addr, string(testKey))
	loadedLine := waitFortressMetric(t, cmd2, log2, metrics2, "game_fortress_persist_loaded [1-9][0-9]*")
	if !strings.HasSuffix(loadedLine, " 1") {
		t.Fatalf("restart loaded metric = %q, want 1", loadedLine)
	}
	loads2, _, conflicts2, bad2, entries2 := fake.snapshot()
	if len(entries2) != 1 || entries2[0].Version != 1 {
		t.Fatalf("restart rewrote/missed entry: %+v", entries2)
	}
	if loads2 < 2 || conflicts2 != 0 || bad2 != 0 {
		t.Fatalf("restart counters loads=%d conflicts=%d bad=%d", loads2, conflicts2, bad2)
	}
	stopFortressProc(cmd2)
	t.Logf("real cmd/go-zone + -fortress-store=nakama: initial %s; restart %s; entries=%d v%d (HTTP contract fake, not real PostgreSQL)",
		strings.TrimSpace(putLine), strings.TrimSpace(loadedLine), len(entries2), entries2[0].Version)
}
