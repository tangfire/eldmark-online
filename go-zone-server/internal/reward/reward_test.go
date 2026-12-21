package reward

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// goldenSettle is the cross-repo contract with nakama-server
// progression_test.go: the same grant + key must produce this signature in
// both codebases (the ticket golden vector pattern).
const goldenSettle = "eE8pjKGdqByy6t3Mhxq_Ecrzz2aisLxBWRXVX8l0uW4"

func TestGoldenSettleSignature(t *testing.T) {
	g := Grant{GrantID: "g1", CharacterID: "c1", UserID: "u1", XP: 10, Gold: 1}
	got := Sign(g, []byte("shared-zone-key-0123456789abcdef"))
	if got != goldenSettle {
		t.Fatalf("golden settle signature changed:\n got %s\nwant %s", got, goldenSettle)
	}
	// Tampering and key mismatch never verify (Nakama side re-checks).
	g.XP = 11
	if Sign(g, []byte("shared-zone-key-0123456789abcdef")) == goldenSettle {
		t.Fatal("tampered grant produced the golden signature")
	}
}

// goldenGameplay is the cross-repo contract with nakama-server quest_test.go.
const goldenGameplay = "qg-2DvTsq9ZZ-VRshDTzznvh1Dhf22YjoGPOFKfU740"

func TestGoldenGameplaySignature(t *testing.T) {
	e := GameplayEvent{
		EventID: "kill:z:1:9", Type: "kill_npc", Target: "Bandit Swordsman",
		Participants: []EventSubject{{UserID: "u1", CharacterID: "c1"}},
	}
	got := SignGameplay(e, []byte("shared-zone-key-0123456789abcdef"))
	if got != goldenGameplay {
		t.Fatalf("golden gameplay signature changed: got %s want %s", got, goldenGameplay)
	}
	e.Target = "Ford Captain"
	if SignGameplay(e, []byte("shared-zone-key-0123456789abcdef")) == goldenGameplay {
		t.Fatal("tampered event produced the golden signature")
	}
}

func TestSubmitGameplayPostsProgressEvent(t *testing.T) {
	key := []byte("shared-zone-key-0123456789abcdef")
	// The handler goroutine decodes into a LOCAL map and hands it over
	// through a buffered channel: writing a shared map from the handler
	// while the test read it was a real data race (M6-2C-06 §1.2).
	posted := make(chan map[string]any, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/account/authenticate/device", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"token":"tok"}`)
	})
	mux.HandleFunc("/v2/rpc/progress_event", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var wrapped string
		if err := json.Unmarshal(raw, &wrapped); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(wrapped), &event); err != nil {
			t.Errorf("decode event: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case posted <- event:
		default:
			t.Error("unexpected extra progress_event")
		}
		body, _ := json.Marshal(map[string]any{"payload": `{"applied":1}`})
		_, _ = w.Write(body)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	s := newTestSettler(srv.URL)
	s.TicketKey = key
	s.Start()
	t.Cleanup(s.Stop)
	e := GameplayEvent{
		EventID: "kill:z:5:3", Type: "kill_npc", Target: "Hollow Guard",
		Participants: []EventSubject{{UserID: "u1", CharacterID: "c1"}},
	}
	s.SubmitGameplay(e)
	// The worker posts asynchronously: receive with a deadline instead
	// of polling shared state.
	var gotEvent map[string]any
	select {
	case gotEvent = <-posted:
	case <-time.After(3 * time.Second):
		t.Fatal("progress_event never arrived")
	}
	if gotEvent["event_id"] != "kill:z:5:3" || gotEvent["type"] != "kill_npc" ||
		gotEvent["target"] != "Hollow Guard" {
		t.Fatalf("event payload = %v", gotEvent)
	}
	sig, _ := gotEvent["sig"].(string)
	if sig == "" {
		t.Fatal("signature missing from the posted event")
	}
	pl := GameplayEvent{
		EventID: "kill:z:5:3", Type: "kill_npc", Target: "Hollow Guard",
		Participants: []EventSubject{{UserID: "u1", CharacterID: "c1"}},
		Sig:          sig,
	}
	mac := SignGameplay(pl, key)
	if mac != sig {
		t.Fatal("posted signature does not verify with the shared key")
	}
}

func TestForVictimTable(t *testing.T) {
	cases := map[string][2]int{
		"Hollow Guard":     {40, 2},
		"Bandit Swordsman": {40, 2},
		"Garrison Guard":   {60, 3},
		"Ford Captain":     {400, 50},
		"Garrison Captain": {400, 50},
	}
	for name, want := range cases {
		xp, gold, ok := ForVictim(name)
		if !ok || xp != want[0] || gold != want[1] {
			t.Fatalf("%s -> (%d,%d,%v), want %v", name, xp, gold, ok, want)
		}
	}
	if _, _, ok := ForVictim("training_dummy"); ok {
		t.Fatal("dummy must not pay rewards")
	}
}

// scriptNakama answers device auth and settle_combat like the real stack:
// JSON-string bodies, Bearer tokens, {"payload": ...} envelopes.
func scriptNakama(t *testing.T, settle func(grant map[string]any) (int, any)) (*httptest.Server, *int32) {
	t.Helper()
	var auths int32
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/account/authenticate/device", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&auths, 1)
		if u, _, ok := r.BasicAuth(); !ok || u != "defaultkey" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"token":"test-token","user_id":"service"}`)
	})
	mux.HandleFunc("/v2/rpc/settle_combat", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var wrapped string
		if err := json.Unmarshal(raw, &wrapped); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var grant map[string]any
		if err := json.Unmarshal([]byte(wrapped), &grant); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		status, inner := settle(grant)
		body, _ := json.Marshal(map[string]any{"payload": string(mustJSON(t, inner))})
		w.WriteHeader(status)
		_, _ = w.Write(body)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &auths
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newTestSettler(addr string) *Settler {
	return NewSettler(addr, "defaultkey", []byte("shared-zone-key-012456789abcdef"), "z1",
		slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestSettlerSettlesAndIsIdempotent(t *testing.T) {
	var applied int32
	srv, auths := scriptNakama(t, func(grant map[string]any) (int, any) {
		n := atomic.AddInt32(&applied, 1)
		if n == 1 {
			return http.StatusOK, map[string]any{"applied": true, "level": 2, "xp_total": 40, "gold": 2}
		}
		return http.StatusOK, map[string]any{"applied": false, "duplicate": true}
	})
	s := newTestSettler(srv.URL)
	g := Grant{GrantID: "kill:z:1:9", CharacterID: "c1", UserID: "u1", XP: 40, Gold: 2}
	s.settle(g)
	s.settle(g) // duplicate grant id: Nakama answers duplicate:true
	if atomic.LoadInt32(&applied) != 2 {
		t.Fatalf("settle calls = %d, want2", applied)
	}
	if atomic.LoadInt32(auths) < 1 {
		t.Fatal("service session never authenticated")
	}
}

func TestSettlerReauthsOn401(t *testing.T) {
	var auths, settles int32
	srv, _ := scriptNakama(t, func(grant map[string]any) (int, any) {
		n := atomic.AddInt32(&settles, 1)
		if n == 1 {
			return http.StatusUnauthorized, map[string]any{"error": "expired"}
		}
		return http.StatusOK, map[string]any{"applied": true}
	})
	// Force a stale token first: prime the cache with a bogus token.
	s := newTestSettler(srv.URL)
	s.token = "stale-token"
	_ = auths
	s.settle(Grant{GrantID: "g1", CharacterID: "c", UserID: "u", XP: 1, Gold: 0})
	if atomic.LoadInt32(&settles) != 2 {
		t.Fatalf("settle attempts = %d, want2 (401 then retry)", settles)
	}
	if s.token == "stale-token" {
		t.Fatal("token was not invalidated after401")
	}
}

func TestSettlerRetriesServerErrors(t *testing.T) {
	var settles int32
	srv, _ := scriptNakama(t, func(grant map[string]any) (int, any) {
		if atomic.AddInt32(&settles, 1) == 1 {
			return http.StatusInternalServerError, map[string]any{"error": "boom"}
		}
		return http.StatusOK, map[string]any{"applied": true}
	})
	s := newTestSettler(srv.URL)
	s.settle(Grant{GrantID: "g1", CharacterID: "c", UserID: "u", XP: 1, Gold: 0})
	if atomic.LoadInt32(&settles) != 2 {
		t.Fatalf("settle attempts = %d, want2 (5xx then retry)", settles)
	}
	if s.Retries() != 1 {
		t.Fatalf("Retries = %d, want1 (the injected 5xx)", s.Retries())
	}
}

func TestSubmitNeverBlocksAndDropsWhenFull(t *testing.T) {
	s := NewSettler("http://127.0.0.1:1", "k", []byte("k"), "z",
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	// No worker started: the queue must accept up to capacity and then drop
	// without blocking the caller (the tick goroutine calls Submit).
	done := make(chan struct{})
	go func() {
		for i := 0; i < cap(s.queue)+10; i++ {
			s.Submit(Grant{GrantID: "g"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Submit blocked on a full queue")
	}
}
