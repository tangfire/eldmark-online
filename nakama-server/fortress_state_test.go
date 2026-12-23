package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// M7-01 §E: fortress persistence Nakama Storage backend contract. The real
// PostgreSQL/Nakama container is BLOCKED (Docker rc=124); these tests run the
// production RPC handlers against a versioned in-memory fake that mirrors the
// Storage OCC semantics, plus the shared cross-repo signature golden vector.

type fakeFortressStorage struct {
	mu       sync.Mutex
	entries  map[string]fortressEntryWire
	failLoad error
	failPut  error
	puts     int
}

func newFakeFortressStorage() *fakeFortressStorage {
	return &fakeFortressStorage{entries: map[string]fortressEntryWire{}}
}

func (f *fakeFortressStorage) LoadFortresses(context.Context) ([]fortressEntryWire, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failLoad != nil {
		return nil, f.failLoad
	}
	out := make([]fortressEntryWire, 0, len(f.entries))
	for _, e := range f.entries {
		out = append(out, e)
	}
	return out, nil
}

func (f *fakeFortressStorage) GetFortress(_ context.Context, id string) (fortressEntryWire, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failLoad != nil {
		return fortressEntryWire{}, false, f.failLoad
	}
	e, ok := f.entries[id]
	return e, ok, nil
}

func (f *fakeFortressStorage) PutFortress(_ context.Context, id string, record json.RawMessage, expected int64) (fortressEntryWire, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.puts++
	if f.failPut != nil {
		return fortressEntryWire{}, false, f.failPut
	}
	cur, exists := f.entries[id]
	if exists && cur.Version != expected {
		return cur, false, nil
	}
	if !exists && expected != 0 {
		return fortressEntryWire{}, false, nil
	}
	next := fortressEntryWire{FortressID: id, Record: append(json.RawMessage(nil), record...), Version: expected + 1}
	f.entries[id] = next
	return next, true, nil
}

func goldenFortress(t *testing.T) (key []byte, zone, id string, ts, expected int64, raw []byte, loadSig, getSig, putSig string) {
	t.Helper()
	rawDoc, err := os.ReadFile(filepath.Join("..", "testdata", "fortress_state_v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Version         int             `json:"version"`
		Key             string          `json:"key"`
		ZoneID          string          `json:"zone_id"`
		FortressID      string          `json:"fortress_id"`
		TS              int64           `json:"ts"`
		ExpectedVersion int64           `json:"expected_version"`
		RecordJSON      string          `json:"record_json"`
		RecordHash      string          `json:"record_hash"`
		LoadSig         string          `json:"load_sig"`
		GetSig          string          `json:"get_sig"`
		PutSig          string          `json:"put_sig"`
		Record          json.RawMessage `json:"record"`
	}
	if err := json.Unmarshal(rawDoc, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Version != 1 || doc.Key == "" || doc.ZoneID == "" || doc.FortressID == "" || doc.RecordJSON == "" {
		t.Fatalf("golden vector shape: %+v", doc)
	}
	if fortressRecordHash([]byte(doc.RecordJSON)) != doc.RecordHash {
		t.Fatalf("golden record hash mismatch")
	}
	return []byte(doc.Key), doc.ZoneID, doc.FortressID, doc.TS, doc.ExpectedVersion,
		[]byte(doc.RecordJSON), doc.LoadSig, doc.GetSig, doc.PutSig
}

func TestFortressStateGoldenVector(t *testing.T) {
	key, zone, id, ts, expected, raw, loadSig, getSig, putSig := goldenFortress(t)
	if got := SignFortressLoad(zone, ts, key); got != loadSig {
		t.Fatalf("load sig = %s, want %s", got, loadSig)
	}
	if got := SignFortressGet(id, ts, key); got != getSig {
		t.Fatalf("get sig = %s, want %s", got, getSig)
	}
	if got := SignFortressPut(id, expected, ts, raw, key); got != putSig {
		t.Fatalf("put sig = %s, want %s", got, putSig)
	}
	oldNow := fortressNow
	fortressNow = func() time.Time { return time.Unix(ts, 0) }
	defer func() { fortressNow = oldNow }()
	if !verifyFortressLoad(fortressLoadRequest{ZoneID: zone, TS: ts, Sig: loadSig}, key) {
		t.Fatal("golden load request rejected")
	}
	if !verifyFortressGet(fortressGetRequest{FortressID: id, TS: ts, Sig: getSig}, key) {
		t.Fatal("golden get request rejected")
	}
	if !verifyFortressPut(fortressPutRequest{FortressID: id, Record: raw, ExpectedVersion: expected, TS: ts, Sig: putSig}, key) {
		t.Fatal("golden put request rejected")
	}
	// Tampering with any signed field is rejected.
	bad := fortressPutRequest{FortressID: id, Record: raw, ExpectedVersion: expected + 1, TS: ts, Sig: putSig}
	if verifyFortressPut(bad, key) {
		t.Fatal("tampered expected_version accepted")
	}
	badRecord := append([]byte(nil), raw...)
	badRecord[len(badRecord)-2] = '9'
	if verifyFortressPut(fortressPutRequest{FortressID: id, Record: badRecord, ExpectedVersion: expected, TS: ts, Sig: putSig}, key) {
		t.Fatal("tampered record accepted")
	}
	if verifyFortressLoad(fortressLoadRequest{ZoneID: zone, TS: ts, Sig: loadSig}, []byte("wrong-key")) {
		t.Fatal("wrong key accepted")
	}
	// Outside the ±300 s window the captured request is stale.
	fortressNow = func() time.Time { return time.Unix(ts+fortressSigWindowSec+1, 0) }
	if verifyFortressLoad(fortressLoadRequest{ZoneID: zone, TS: ts, Sig: loadSig}, key) {
		t.Fatal("stale request accepted")
	}
}

func TestFortressStateHandlersLoadGetPutVersionConflictAndRestart(t *testing.T) {
	key, zone, id, ts, _, raw, loadSig, getSig, putSig := goldenFortress(t)
	oldNow := fortressNow
	fortressNow = func() time.Time { return time.Unix(ts, 0) }
	defer func() { fortressNow = oldNow }()
	store := newFakeFortressStorage()
	load := rpcFortressStateLoad(store, key)
	get := rpcFortressStateGet(store, key)
	put := rpcFortressStatePut(store, key)
	ctx := context.Background()

	// Empty load and missing get.
	lr := mustCallC(t, load, ctx, fortressLoadRequest{ZoneID: zone, TS: ts, Sig: loadSig})
	if entries := lr["entries"].([]any); len(entries) != 0 {
		t.Fatalf("empty load entries = %v", entries)
	}
	gr := mustCallC(t, get, ctx, fortressGetRequest{FortressID: id, TS: ts, Sig: getSig})
	if gr["found"] != false {
		t.Fatalf("missing get = %v", gr)
	}

	// Create expected_version=0 -> version 1; get/load return it.
	pr := mustCallC(t, put, ctx, fortressPutRequest{
		FortressID: id, Record: raw, ExpectedVersion: 0, TS: ts,
		Sig: SignFortressPut(id, 0, ts, raw, key),
	})
	if pr["ok"] != true || pr["conflict"] != false {
		t.Fatalf("create put = %v", pr)
	}
	entry := pr["entry"].(map[string]any)
	if int64(entry["version"].(float64)) != 1 {
		t.Fatalf("created version = %v, want 1", entry["version"])
	}
	gr = mustCallC(t, get, ctx, fortressGetRequest{FortressID: id, TS: ts, Sig: getSig})
	if gr["found"] != true || int64(gr["entry"].(map[string]any)["version"].(float64)) != 1 {
		t.Fatalf("get after create = %v", gr)
	}
	lr = mustCallC(t, load, ctx, fortressLoadRequest{ZoneID: zone, TS: ts, Sig: loadSig})
	if len(lr["entries"].([]any)) != 1 {
		t.Fatalf("load after create = %v", lr)
	}

	// Two zone instances both loaded version 1. A writes version 2; B's stale
	// expected_version=1 conflicts and never overwrites A.
	recA := []byte(`{"schema":1,"owner":2,"phase":"consolidating","phase_ends_at_unix":1700000010,"captain_alive":false,"captain_respawn_at_unix":null,"gate_health":2600,"capture_realm":0,"capture_progress":0,"last_reset_at_unix":1700000000}`)
	recB := []byte(`{"schema":1,"owner":3,"phase":"capturing","phase_ends_at_unix":null,"captain_alive":false,"captain_respawn_at_unix":null,"gate_health":100,"capture_realm":1,"capture_progress":7,"last_reset_at_unix":1700000000}`)
	putA := mustCallC(t, put, ctx, fortressPutRequest{
		FortressID: id, Record: recA, ExpectedVersion: 1, TS: ts,
		Sig: SignFortressPut(id, 1, ts, recA, key),
	})
	if putA["ok"] != true || int64(putA["entry"].(map[string]any)["version"].(float64)) != 2 {
		t.Fatalf("instance A put = %v", putA)
	}
	putB := mustCallC(t, put, ctx, fortressPutRequest{
		FortressID: id, Record: recB, ExpectedVersion: 1, TS: ts,
		Sig: SignFortressPut(id, 1, ts, recB, key),
	})
	if putB["ok"] != false || putB["conflict"] != true ||
		int64(putB["entry"].(map[string]any)["version"].(float64)) != 2 {
		t.Fatalf("stale instance B put = %v", putB)
	}
	cur, _, _ := store.GetFortress(ctx, id)
	if cur.Version != 2 || string(cur.Record) != string(recA) {
		t.Fatalf("stale writer overwrote newer record: v%d %s", cur.Version, cur.Record)
	}

	// Service restart: new handler closures over the same storage read v2 and
	// a new write continues from version 2 -> 3.
	load2 := rpcFortressStateLoad(store, key)
	get2 := rpcFortressStateGet(store, key)
	put2 := rpcFortressStatePut(store, key)
	lr2 := mustCallC(t, load2, ctx, fortressLoadRequest{ZoneID: zone, TS: ts, Sig: loadSig})
	entries := lr2["entries"].([]any)
	if len(entries) != 1 || int64(entries[0].(map[string]any)["version"].(float64)) != 2 {
		t.Fatalf("restart load = %v", lr2)
	}
	gr2 := mustCallC(t, get2, ctx, fortressGetRequest{FortressID: id, TS: ts, Sig: getSig})
	if gr2["found"] != true || int64(gr2["entry"].(map[string]any)["version"].(float64)) != 2 {
		t.Fatalf("restart get = %v", gr2)
	}
	recC := []byte(`{"schema":1,"owner":2,"phase":"garrisoned","phase_ends_at_unix":null,"captain_alive":true,"captain_respawn_at_unix":null,"gate_health":9000,"capture_realm":0,"capture_progress":0,"last_reset_at_unix":1700000000}`)
	putC := mustCallC(t, put2, ctx, fortressPutRequest{
		FortressID: id, Record: recC, ExpectedVersion: 2, TS: ts,
		Sig: SignFortressPut(id, 2, ts, recC, key),
	})
	if putC["ok"] != true || int64(putC["entry"].(map[string]any)["version"].(float64)) != 3 {
		t.Fatalf("restart put = %v", putC)
	}

	// Negative contract cases: bad signature, stale timestamp, invalid record,
	// negative expected version, and storage failures.
	expectRPCCode(t, put, ctx, fortressPutRequest{
		FortressID: id, Record: raw, ExpectedVersion: 3, TS: ts, Sig: "tampered",
	}, 16, "fortress put bad signature")
	fortressNow = func() time.Time { return time.Unix(ts+fortressSigWindowSec+5, 0) }
	expectRPCCode(t, load, ctx, fortressLoadRequest{ZoneID: zone, TS: ts, Sig: loadSig}, 16,
		"fortress load stale timestamp")
	fortressNow = func() time.Time { return time.Unix(ts, 0) }
	expectRPCCode(t, put, ctx, fortressPutRequest{
		FortressID: id, Record: []byte(`[1,2]`), ExpectedVersion: 3, TS: ts,
		Sig: SignFortressPut(id, 3, ts, []byte(`[1,2]`), key),
	}, 3, "fortress put non-object record")
	expectRPCCode(t, put, ctx, fortressPutRequest{
		FortressID: id, Record: raw, ExpectedVersion: -1, TS: ts,
		Sig: SignFortressPut(id, -1, ts, raw, key),
	}, 3, "fortress put negative expected version")
	store.failPut = errors.New("storage unavailable")
	expectRPCCode(t, put, ctx, fortressPutRequest{
		FortressID: id, Record: raw, ExpectedVersion: 3, TS: ts,
		Sig: SignFortressPut(id, 3, ts, raw, key),
	}, 13, "fortress put storage failure")
	store.failPut = nil
	store.failLoad = errors.New("storage unavailable")
	expectRPCCode(t, load, ctx, fortressLoadRequest{ZoneID: zone, TS: ts, Sig: loadSig}, 13,
		"fortress load storage failure")
	store.failLoad = nil
	_ = get
	_ = putSig
	t.Logf("fortress Nakama Storage contract: create v1, stale instance conflict v2, restart read v2/write v3, negatives rejected")
}

// M7-02 §B: Nakama storage versions are MD5 hashes of the stored value, so the
// plugin stores the monotonic protocol version inside a value envelope and
// keeps reading legacy raw-record objects as version 1.
func TestFortressStoredValueEnvelopeAndLegacyRawRecord(t *testing.T) {
	s := &nkFortressStorage{}
	rec := json.RawMessage(`{"schema":1,"owner":2,"phase":"consolidating","gate_health":2600}`)
	env, err := json.Marshal(storedFortressValue{Version: 7, Record: rec})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := s.entryFromObject("fortress:vado_gris_fort", string(env))
	if err != nil {
		t.Fatalf("envelope: %v", err)
	}
	if entry.FortressID != "vado_gris_fort" || entry.Version != 7 || string(entry.Record) != string(rec) {
		t.Fatalf("envelope entry = %+v", entry)
	}
	legacy, err := s.entryFromObject("fortress:vado_gris_fort", string(rec))
	if err != nil {
		t.Fatalf("legacy: %v", err)
	}
	if legacy.Version != 1 || string(legacy.Record) != string(rec) {
		t.Fatalf("legacy entry = %+v", legacy)
	}
	if _, err := s.entryFromObject("fortress:x", "not-json"); err == nil {
		t.Fatal("invalid storage value accepted")
	}
	if _, err := s.entryFromObject("fortress:x", "{}"); err != nil {
		t.Fatalf("empty legacy object should still be readable for discard path: %v", err)
	}
}
