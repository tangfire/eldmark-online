package combatsnap

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCombatSnapshotGoldenVector(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "combat_snapshot_v1.json"))
	if err != nil {
		t.Fatalf("read golden vector: %v", err)
	}
	var golden struct {
		Version  int             `json:"version"`
		Key      string          `json:"key"`
		Request  Request         `json:"request"`
		Response json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("parse golden vector: %v", err)
	}
	key := []byte(golden.Key)
	if !VerifyRequest(golden.Request, key) {
		t.Fatalf("golden request signature rejected")
	}
	if SignRequest(golden.Request, key) != golden.Request.Sig {
		t.Fatalf("golden request signature mismatch")
	}
	var snap Snapshot
	if err := json.Unmarshal(golden.Response, &snap); err != nil {
		t.Fatalf("decode golden response: %v", err)
	}
	if snap.Format != Format || snap.UserID != "u_snap" || snap.CharacterID != "c_snap" ||
		snap.CharRef != "cr_snap" || snap.Name != "Snap" || snap.Realm != 1 ||
		snap.Level != 1 || snap.Revision != 5 || snap.UpdatedAt != 1700000000 ||
		snap.PrimaryWeapon != 6 || snap.AltWeapon != 1 || snap.Consumables != [2]int{} ||
		snap.Stats.PhysicalArmor != 484 || snap.Stats.ElementalArmor != 493 ||
		snap.Stats.DamageScale != 1.0 || snap.Stats.Resistances != [6]int{} {
		t.Fatalf("golden snapshot decode = %+v", snap)
	}
	// A tampered field invalidates the signature.
	bad := golden.Request
	bad.CharRef = "cr_other"
	if VerifyRequest(bad, key) {
		t.Fatal("tampered golden request accepted")
	}
}

// fakeSnapshotNakama is the HTTP contract fake: device auth, then the RPC
// with a JSON-string body, verifying the HMAC and returning a snapshot whose
// revision advances on every call.
type fakeSnapshotNakama struct {
	key      []byte
	mu       sync.Mutex
	calls    int
	auths    int
	badSigs  int
	rev      int64
	format   int
	mismatch bool
	snapCh   chan Snapshot
}

func (f *fakeSnapshotNakama) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/v2/account/authenticate/device":
		if user, pass, ok := r.BasicAuth(); !ok || user != "defaultkey" || pass != "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		f.auths++
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{"token":"svc-token"}`)
	case r.URL.Path == "/v2/rpc/"+RPCID:
		if r.Header.Get("Authorization") != "Bearer svc-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var wrapped string
		if err := json.Unmarshal(raw, &wrapped); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var req Request
		if err := json.Unmarshal([]byte(wrapped), &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls++
		if !VerifyRequest(req, f.key) {
			f.badSigs++
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.rev++
		snap := Snapshot{
			Format: Format, UserID: req.UserID, CharacterID: req.CharacterID, CharRef: req.CharRef,
			Name: "Snap", Realm: 1, Level: 1, Revision: f.rev, UpdatedAt: 1700000000,
			PrimaryWeapon: 6, AltWeapon: 1,
			Stats: Stats{PhysicalArmor: 484, ElementalArmor: 493, DamageScale: 1.0, Level: 1},
		}
		if f.format != 0 {
			snap.Format = f.format
		}
		if f.mismatch {
			snap.UserID = "someone-else"
		}
		inner, _ := json.Marshal(snap)
		env, _ := json.Marshal(map[string]string{"payload": string(inner)})
		_, _ = w.Write(env)
		if f.snapCh != nil {
			select {
			case f.snapCh <- snap:
			default:
			}
		}
	default:
		http.NotFound(w, r)
	}
}

func TestFetcherRequestAndPeriodicRefresh(t *testing.T) {
	fake := &fakeSnapshotNakama{key: []byte("snap-test-key"), snapCh: make(chan Snapshot, 16)}
	srv := httptest.NewServer(fake)
	defer srv.Close()

	var mu sync.Mutex
	var got []Snapshot
	done := make(chan struct{}, 16)
	f := NewFetcher(srv.URL, "defaultkey", fake.key, nil)
	f.Every = 15 * time.Millisecond
	f.Targets = func() []Target {
		return []Target{{NetID: 7, UserID: "u1", CharacterID: "c1", CharRef: "cr1"}}
	}
	f.OnSnapshot = func(tgt Target, snap Snapshot) {
		if tgt.NetID != 7 || tgt.UserID != "u1" || tgt.CharacterID != "c1" {
			t.Errorf("callback target = %+v", tgt)
		}
		mu.Lock()
		got = append(got, snap)
		mu.Unlock()
		select {
		case done <- struct{}{}:
		default:
		}
	}
	f.Start()
	defer f.Stop()
	f.Request(Target{NetID: 7, UserID: "u1", CharacterID: "c1", CharRef: "cr1"})

	// One explicit request + periodic refresh: at least two snapshots arrive.
	for i := 0; i < 2; i++ {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("snapshot %d not delivered", i+1)
		}
	}
	f.Stop()
	mu.Lock()
	if len(got) < 2 || got[0].Revision < 1 || got[0].Stats.PhysicalArmor != 484 ||
		got[0].PrimaryWeapon != 6 || got[0].AltWeapon != 1 {
		t.Fatalf("snapshots = %+v", got)
	}
	mu.Unlock()
	req, app, drop, fail := f.Stats()
	if req < 2 || app < 2 || drop != 0 || fail != 0 {
		t.Fatalf("stats requested=%d applied=%d dropped=%d failed=%d", req, app, drop, fail)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.badSigs != 0 || fake.calls < 2 || fake.auths != 1 {
		t.Fatalf("fake calls=%d auths=%d badSigs=%d", fake.calls, fake.auths, fake.badSigs)
	}
}

func TestFetcherRejectsBadResponsesWithoutBlocking(t *testing.T) {
	for _, tc := range []struct {
		name     string
		format   int
		mismatch bool
		badKey   bool
	}{
		{"future format", Format + 1, false, false},
		{"identity mismatch", 0, true, false},
		{"wrong key rejected by server", 0, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := []byte("snap-test-key")
			serverKey := key
			if tc.badKey {
				serverKey = []byte("other-key")
			}
			fake := &fakeSnapshotNakama{key: serverKey, format: tc.format, mismatch: tc.mismatch}
			srv := httptest.NewServer(fake)
			defer srv.Close()
			f := NewFetcher(srv.URL, "defaultkey", key, nil)
			var applied atomic.Int64
			f.OnSnapshot = func(Target, Snapshot) { applied.Add(1) }
			f.Start()
			defer f.Stop()
			f.Request(Target{NetID: 1, UserID: "u1", CharacterID: "c1", CharRef: "cr1"})
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				_, _, _, fail := f.Stats()
				if fail >= 1 {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			if _, _, _, fail := f.Stats(); fail < 1 {
				t.Fatalf("failed=%d, want >= 1", fail)
			}
			if applied.Load() != 0 {
				t.Fatalf("bad snapshot delivered: applied=%d", applied.Load())
			}
		})
	}
}

func TestRequestQueueIsBoundedAndNonBlocking(t *testing.T) {
	f := NewFetcher("http://127.0.0.1:1", "k", []byte("key"), nil)
	// No worker started: fill the bounded queue; Request must never block.
	for i := 0; i < MaxQueue+10; i++ {
		f.Request(Target{NetID: uint16(i + 1), UserID: "u", CharacterID: "c"})
	}
	req, _, drop, _ := f.Stats()
	if req != int64(MaxQueue+10) || drop != 10 {
		t.Fatalf("requested=%d dropped=%d, want %d/10", req, drop, MaxQueue+10)
	}
}
