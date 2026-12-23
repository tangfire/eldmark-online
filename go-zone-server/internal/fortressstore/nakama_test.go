package fortressstore

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
)

// M7-01 §E: fortress Nakama Storage client contract + async persistence
// integration against a local HTTP contract fake mirroring the production
// Nakama handlers. The real Nakama container/PostgreSQL remains BLOCKED
// (Docker rc=124); no substitute is reported as a real database.

func TestFortressStoreGoldenVector(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "fortress_state_v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Version    int    `json:"version"`
		Key        string `json:"key"`
		ZoneID     string `json:"zone_id"`
		FortressID string `json:"fortress_id"`
		TS         int64  `json:"ts"`
		Expected   int64  `json:"expected_version"`
		RecordJSON string `json:"record_json"`
		RecordHash string `json:"record_hash"`
		LoadSig    string `json:"load_sig"`
		GetSig     string `json:"get_sig"`
		PutSig     string `json:"put_sig"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	key := []byte(doc.Key)
	if doc.Version != 1 || FortressRecordHash([]byte(doc.RecordJSON)) != doc.RecordHash {
		t.Fatalf("golden shape/hash mismatch")
	}
	if got := SignFortressLoad(doc.ZoneID, doc.TS, key); got != doc.LoadSig {
		t.Fatalf("load sig = %s, want %s", got, doc.LoadSig)
	}
	if got := SignFortressGet(doc.FortressID, doc.TS, key); got != doc.GetSig {
		t.Fatalf("get sig = %s, want %s", got, doc.GetSig)
	}
	if got := SignFortressPut(doc.FortressID, doc.Expected, doc.TS, []byte(doc.RecordJSON), key); got != doc.PutSig {
		t.Fatalf("put sig = %s, want %s", got, doc.PutSig)
	}
}

type fakeEntry struct {
	FortressID string          `json:"fortress_id"`
	Record     json.RawMessage `json:"record"`
	Version    int64           `json:"version"`
}

type fakeNakamaFortress struct {
	mu        sync.Mutex
	key       []byte
	token     string
	now       int64
	entries   map[string]fakeEntry
	loads     int
	gets      int
	puts      int
	badSigs   int
	failLoad  bool
	failPut   bool
	failToken bool
}

func newFakeNakamaFortress(key []byte, now int64) *fakeNakamaFortress {
	return &fakeNakamaFortress{key: key, token: "fortress-token", now: now, entries: map[string]fakeEntry{}}
}

func (f *fakeNakamaFortress) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/v2/account/authenticate/device":
		f.mu.Lock()
		fail := f.failToken
		f.mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"token":"fortress-token"}`)
	case "/v2/rpc/" + RpcIDFortressStateLoad, "/v2/rpc/" + RpcIDFortressStateGet, "/v2/rpc/" + RpcIDFortressStatePut:
		if r.Header.Get("Authorization") != "Bearer fortress-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var wrapped string
		if err := json.Unmarshal(raw, &wrapped); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		var inner any
		switch r.URL.Path {
		case "/v2/rpc/" + RpcIDFortressStateLoad:
			var req loadRequest
			if err := json.Unmarshal([]byte(wrapped), &req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.loads++
			if req.TS != f.now || req.Sig != SignFortressLoad(req.ZoneID, req.TS, f.key) {
				f.badSigs++
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if f.failLoad {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			list := make([]fakeEntry, 0, len(f.entries))
			for _, e := range f.entries {
				list = append(list, e)
			}
			inner = map[string]any{"entries": list}
		case "/v2/rpc/" + RpcIDFortressStateGet:
			var req getRequest
			if err := json.Unmarshal([]byte(wrapped), &req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.gets++
			if req.TS != f.now || req.Sig != SignFortressGet(req.FortressID, req.TS, f.key) {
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
		case "/v2/rpc/" + RpcIDFortressStatePut:
			var req putRequest
			if err := json.Unmarshal([]byte(wrapped), &req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.puts++
			if req.TS != f.now || req.Sig != SignFortressPut(req.FortressID, req.ExpectedVersion, req.TS, req.Record, f.key) {
				f.badSigs++
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if f.failPut {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			cur, exists := f.entries[req.FortressID]
			if (exists && cur.Version != req.ExpectedVersion) || (!exists && req.ExpectedVersion != 0) {
				resp := map[string]any{"ok": false, "conflict": true}
				if exists {
					resp["entry"] = cur
				}
				inner = resp
				break
			}
			next := fakeEntry{FortressID: req.FortressID, Record: append(json.RawMessage(nil), req.Record...), Version: req.ExpectedVersion + 1}
			f.entries[req.FortressID] = next
			inner = map[string]any{"ok": true, "conflict": false, "entry": next}
		}
		payload, _ := json.Marshal(inner)
		env, _ := json.Marshal(map[string]string{"payload": string(payload)})
		_, _ = w.Write(env)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeNakamaFortress) entry(id string) (fakeEntry, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entries[id]
	return e, ok
}

func (f *fakeNakamaFortress) counters() (loads, gets, puts, bad int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loads, f.gets, f.puts, f.badSigs
}

func newFakeNakamaServer(t *testing.T, fake *fakeNakamaFortress) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	return srv
}

func testFortressRecord(owner int, gate int) game.FortressRecord {
	def := game.VadoFortDefinition()
	state := game.InitialFortressState(def, 0)
	state.Owner = owner
	state.GateHealth = gate
	return game.RecordFortress(state, def, 0, 1700000000, game.NoTick)
}

func TestNakamaStoreContractConflictRestartAndErrors(t *testing.T) {
	const ts = int64(1_700_000_000)
	key := []byte("fortress-client-key")
	fake := newFakeNakamaFortress(key, ts)
	srv := newFakeNakamaServer(t, fake)
	newClient := func(zone string) *NakamaStore {
		s := NewNakamaStore(srv.URL, "serverkey", key, zone, nil)
		s.Now = func() int64 { return ts }
		return s
	}
	a := newClient("vado_gris_a")
	b := newClient("vado_gris_a")

	// Empty load and missing get.
	entries, err := a.LoadFortresses()
	if err != nil || len(entries) != 0 {
		t.Fatalf("empty load entries=%v err=%v", entries, err)
	}
	if _, ok, err := a.GetFortress("vado_gris_fort"); err != nil || ok {
		t.Fatalf("missing get ok=%v err=%v", ok, err)
	}
	// Create, update, stale conflict and restart.
	rec, created, err := a.PutFortress("vado_gris_fort", testFortressRecord(2, 2600), 0)
	if err != nil || !created || rec.Version != 1 {
		t.Fatalf("create put = %+v ok=%v err=%v", rec, created, err)
	}
	entries, err = a.LoadFortresses()
	if err != nil || len(entries) != 1 || entries[0].Version != 1 || entries[0].FortressID != "vado_gris_fort" {
		t.Fatalf("load after create = %+v err=%v", entries, err)
	}
	rec, updated, err := a.PutFortress("vado_gris_fort", testFortressRecord(2, 2400), 1)
	if err != nil || !updated || rec.Version != 2 {
		t.Fatalf("update put = %+v ok=%v err=%v", rec, updated, err)
	}
	// B still at version 1: stale write conflicts and returns the current v2.
	conflict, ok, err := b.PutFortress("vado_gris_fort", testFortressRecord(3, 100), 1)
	if err != nil || ok || conflict.Version != 2 {
		t.Fatalf("stale put ok=%v entry=%+v err=%v", ok, conflict, err)
	}
	cur, found, err := a.GetFortress("vado_gris_fort")
	if err != nil || !found || cur.Version != 2 || !strings.Contains(string(cur.Record), `"owner":2`) ||
		!strings.Contains(string(cur.Record), `"gate_health":2400`) {
		t.Fatalf("stale writer overwrote current record: found=%v entry=%+v err=%v", found, cur, err)
	}
	// Restart: a fresh client (new zone process) reads v2 and writes v3.
	c := newClient("vado_gris_a")
	entries, err = c.LoadFortresses()
	if err != nil || len(entries) != 1 || entries[0].Version != 2 {
		t.Fatalf("restart load = %+v err=%v", entries, err)
	}
	rec, restarted, err := c.PutFortress("vado_gris_fort", testFortressRecord(2, 2000), 2)
	if err != nil || !restarted || rec.Version != 3 {
		t.Fatalf("restart put = %+v ok=%v err=%v", rec, restarted, err)
	}

	// Negative paths: bad server key (auth rejected), bad signature (wrong
	// ticket key), storage failures.
	badAuth := NewNakamaStore(srv.URL, "wrong-serverkey", key, "vado_gris_a", nil)
	badAuth.Now = func() int64 { return ts }
	// The fake accepts any Basic auth above, so force a token failure instead.
	fake.mu.Lock()
	fake.failToken = true
	fake.mu.Unlock()
	if _, err := badAuth.LoadFortresses(); err == nil {
		t.Fatal("auth failure swallowed")
	}
	fake.mu.Lock()
	fake.failToken = false
	fake.mu.Unlock()

	wrongKey := NewNakamaStore(srv.URL, "serverkey", []byte("wrong-ticket-key"), "vado_gris_a", nil)
	wrongKey.Now = func() int64 { return ts }
	if _, err := wrongKey.LoadFortresses(); err == nil {
		t.Fatal("bad signature accepted")
	}
	if _, _, _, bad := fake.counters(); bad == 0 {
		t.Fatal("fake never observed a bad signature")
	}
	wrongKey.invalidateToken() // clear cached token if the forbidden response left one
	fake.mu.Lock()
	fake.failLoad = true
	fake.mu.Unlock()
	if _, err := a.LoadFortresses(); err == nil {
		t.Fatal("load failure swallowed")
	}
	fake.mu.Lock()
	fake.failLoad = false
	fake.failPut = true
	fake.mu.Unlock()
	if _, _, err := a.PutFortress("vado_gris_fort", testFortressRecord(2, 100), 3); err == nil {
		t.Fatal("put failure swallowed")
	}
	fake.mu.Lock()
	fake.failPut = false
	fake.mu.Unlock()
	loads, gets, puts, _ := fake.counters()
	t.Logf("NakamaStore contract: creates/updates/conflicts/restart; calls load=%d get=%d put=%d", loads, gets, puts)
}

func TestNakamaStoreWithFortressPersistenceAsyncAndRestart(t *testing.T) {
	const ts = int64(1_700_000_000)
	key := []byte("fortress-persist-key")
	fake := newFakeNakamaFortress(key, ts)
	srv := newFakeNakamaServer(t, fake)
	newClient := func() *NakamaStore {
		s := NewNakamaStore(srv.URL, "serverkey", key, "vado_gris_a", nil)
		s.Now = func() int64 { return ts }
		return s
	}
	nowFn := func() int64 { return ts }
	def := game.VadoFortDefinition()
	layout := game.VadoFortressLayout()
	id := def.ID

	// Instance A: first boot writes version 1 through the async worker.
	wA := game.NewWorld(game.DefaultArena())
	siteA := wA.AddFortress(def, layout, 0)
	wA.DrainEvents()
	pA := game.NewFortressPersistence(wA, newClient(), nowFn)
	if err := pA.Load(0); err != nil {
		t.Fatal(err)
	}
	wA.Step(1, map[uint16]game.Input{})
	if err := pA.Flush(1); err != nil {
		t.Fatalf("instance A initial flush: %v", err)
	}
	entry, ok := fake.entry(id)
	if !ok || entry.Version != 1 {
		t.Fatalf("initial stored entry = %+v ok=%v", entry, ok)
	}
	if st := pA.Stats(); st.PutOK != 1 || st.PutFailed != 0 || st.PutConflicts != 0 {
		t.Fatalf("instance A stats = %+v", st)
	}

	// Instance B boots from the same Nakama Storage record (loaded version 1).
	wB := game.NewWorld(game.DefaultArena())
	siteB := wB.AddFortress(def, layout, 0)
	wB.DrainEvents()
	pB := game.NewFortressPersistence(wB, newClient(), nowFn)
	if err := pB.Load(0); err != nil {
		t.Fatal(err)
	}
	if pB.Stats().Loaded != 1 {
		t.Fatalf("instance B load stats = %+v", pB.Stats())
	}

	// A becomes owner 2 → writes version 2.
	siteA.State.Owner = 2
	siteA.State.Phase = game.PhaseConsolidating
	siteA.State.PhaseTick = 1
	siteA.State.CaptainAlive = false
	wA.Step(2, map[uint16]game.Input{})
	if err := pA.Flush(2); err != nil {
		t.Fatalf("instance A major flush: %v", err)
	}
	entry, _ = fake.entry(id)
	if entry.Version != 2 || !strings.Contains(string(entry.Record), `"owner":2`) {
		t.Fatalf("instance A write = v%d %s", entry.Version, entry.Record)
	}

	// Stale B (still based on version 1) tries to write owner 3: conflict,
	// never overwrites A and does not keep retrying.
	siteB.State.Owner = 3
	siteB.State.Phase = game.PhaseConsolidating
	siteB.State.PhaseTick = 2
	siteB.State.CaptainAlive = false
	wB.Step(2, map[uint16]game.Input{})
	if err := pB.Flush(2); err == nil {
		t.Fatal("stale instance B flush unexpectedly succeeded")
	}
	if st := pB.Stats(); st.PutConflicts != 1 || st.PutOK != 0 {
		t.Fatalf("stale instance B stats = %+v", st)
	}
	// Additional ticks after the conflict never retry/overwrite.
	for tick := uint32(3); tick <= 6; tick++ {
		wB.Step(tick, map[uint16]game.Input{})
	}
	if err := pB.Flush(6); err != nil {
		// Flush returns an error if it observed a conflict; either way the
		// record must stay with A.
	}
	entry, _ = fake.entry(id)
	if entry.Version != 2 || !strings.Contains(string(entry.Record), `"owner":2`) ||
		strings.Contains(string(entry.Record), `"owner":3`) {
		t.Fatalf("stale instance overwrote storage: v%d %s", entry.Version, entry.Record)
	}

	// Restart instance C reads A's record and restores owner 2 without a
	// second initial write.
	wC := game.NewWorld(game.DefaultArena())
	siteC := wC.AddFortress(def, layout, 0)
	wC.DrainEvents()
	pC := game.NewFortressPersistence(wC, newClient(), nowFn)
	if err := pC.Load(0); err != nil {
		t.Fatal(err)
	}
	if pC.Stats().Loaded != 1 || siteC.State.Owner != 2 || siteC.State.Phase != game.PhaseConsolidating {
		t.Fatalf("restart restore stats=%+v state=%+v", pC.Stats(), siteC.State)
	}
	wC.Step(1, map[uint16]game.Input{})
	if err := pC.Flush(1); err != nil {
		t.Fatalf("restart flush: %v", err)
	}
	entry, _ = fake.entry(id)
	if entry.Version != 2 {
		t.Fatalf("unchanged restart rewrote record: v%d", entry.Version)
	}
	_ = pA.Close()
	_ = pB.Close()
	_ = pC.Close()
	t.Logf("fortress persistence via Nakama contract fake: v1 initial, A v2 owner2, stale B conflict, restart C loaded owner2")
}
