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

func TestConsumeGoldenVector(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "consume_item_v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Version int            `json:"version"`
		Key     string         `json:"key"`
		Request ConsumeRequest `json:"request"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	if !VerifyConsumeRequest(golden.Request, []byte(golden.Key)) ||
		SignConsumeRequest(golden.Request, []byte(golden.Key)) != golden.Request.Sig {
		t.Fatal("consume golden signature mismatch")
	}
	bad := golden.Request
	bad.ItemDefID = "potion_stamina"
	if VerifyConsumeRequest(bad, []byte(golden.Key)) {
		t.Fatal("tampered consume request accepted")
	}
}

type fakeConsumeNakama struct {
	key    []byte
	mu     sync.Mutex
	calls  int
	auths  int
	script []int // status per call; 0 = default 200 applied
	bodies []ConsumeRequest
}

func (f *fakeConsumeNakama) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/v2/account/authenticate/device":
		f.mu.Lock()
		f.auths++
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{"token":"consume-token"}`)
	case "/v2/rpc/" + ConsumeRPCID:
		if r.Header.Get("Authorization") != "Bearer consume-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var wrapped string
		if err := json.Unmarshal(raw, &wrapped); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var req ConsumeRequest
		if err := json.Unmarshal([]byte(wrapped), &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls++
		f.bodies = append(f.bodies, req)
		if !VerifyConsumeRequest(req, f.key) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		status := http.StatusOK
		applied, dup := true, false
		if len(f.script) >= f.calls {
			if s := f.script[f.calls-1]; s == -1 {
				applied, dup = false, true
			} else if s != 0 {
				status = s
			}
		} else if len(f.script) > 0 {
			// after the script: repeats are duplicates
			applied, dup = false, true
		}
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		inner, _ := json.Marshal(map[string]any{
			"applied": applied, "duplicate": dup, "event_id": req.EventID,
			"item_def_id": req.ItemDefID, "remaining": 2, "revision": 7,
		})
		env, _ := json.Marshal(map[string]string{"payload": string(inner)})
		_, _ = w.Write(env)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeConsumeNakama) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeConsumeNakama) bodiesCopy() []ConsumeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ConsumeRequest(nil), f.bodies...)
}

func newConsumeTest(t *testing.T, key []byte, script []int, retryBase time.Duration) (*Consumer, *fakeConsumeNakama, chan ConsumeResult) {
	t.Helper()
	fake := &fakeConsumeNakama{key: key, script: script}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	ch := make(chan ConsumeResult, 8)
	c := NewConsumer(srv.URL, "defaultkey", key, nil)
	c.RetryBase = retryBase
	c.OnResult = func(res ConsumeResult) { ch <- res }
	c.Start()
	t.Cleanup(c.Stop)
	return c, fake, ch
}

func TestConsumerAcceptedDuplicateRetryAndRejection(t *testing.T) {
	key := []byte("consume-worker-key")
	// 1. Accepted on the first attempt.
	c, fake, ch := newConsumeTest(t, key, []int{0}, time.Millisecond)
	req := ConsumeRequest{EventID: "consume:1", UserID: "u", CharacterID: "c", ItemDefID: "potion_health", Count: 1}
	c.Request(req)
	select {
	case res := <-ch:
		if !res.Accepted || res.Duplicate || res.Remaining != 2 || res.Revision != 7 || res.EventID != "consume:1" {
			t.Fatalf("result = %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no consume result")
	}
	if bodies := fake.bodiesCopy(); len(bodies) != 1 || bodies[0].Sig == "" || !VerifyConsumeRequest(bodies[0], key) {
		t.Fatalf("fake bodies = %+v", bodies)
	}
	// 2. Server answers duplicate (retry after an applied response was lost).
	c2, _, ch2 := newConsumeTest(t, key, []int{0, -1}, time.Millisecond)
	c2.Request(ConsumeRequest{EventID: "consume:2", UserID: "u", CharacterID: "c", ItemDefID: "potion_health", Count: 1})
	if res := <-ch2; !res.Accepted || res.Duplicate {
		t.Fatalf("first = %+v", res)
	}
	c2.Request(ConsumeRequest{EventID: "consume:2", UserID: "u", CharacterID: "c", ItemDefID: "potion_health", Count: 1})
	if res := <-ch2; !res.Accepted || !res.Duplicate || res.Revision != 7 {
		t.Fatalf("duplicate result = %+v", res)
	}
	// 3. Transient 500 then success: one retry, one accepted result.
	c3, fake3, ch3 := newConsumeTest(t, key, []int{500, 0}, time.Millisecond)
	c3.Request(ConsumeRequest{EventID: "consume:3", UserID: "u", CharacterID: "c", ItemDefID: "potion_health", Count: 1})
	select {
	case res := <-ch3:
		if !res.Accepted {
			t.Fatalf("retry result = %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no retry result")
	}
	if _, _, _, _, _, _, retried := c3.Stats(); retried != 1 || fake3.callCount() != 2 {
		t.Fatalf("retry stats retried=%d calls=%d, want 1/2", retried, fake3.callCount())
	}
	select {
	case extra := <-ch3:
		t.Fatalf("duplicate result delivery: %+v", extra)
	default:
	}
	// 4. Definitive 409 rejection: one call, accepted=false, no retry.
	c4, fake4, ch4 := newConsumeTest(t, key, []int{409}, time.Millisecond)
	c4.Request(ConsumeRequest{EventID: "consume:4", UserID: "u", CharacterID: "c", ItemDefID: "potion_health", Count: 1})
	select {
	case res := <-ch4:
		if res.Accepted || res.Error == "" {
			t.Fatalf("rejection result = %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no rejection result")
	}
	if fake4.callCount() != 1 {
		t.Fatalf("rejection retried: calls=%d", fake4.callCount())
	}
	if _, _, _, rejected, _, _, _ := c4.Stats(); rejected != 1 {
		t.Fatalf("rejected counter = %d", rejected)
	}
	// 5. Bad signature: server 401; worker retries then fails without
	// accepting; nothing silently succeeds.
	badKey := []byte("wrong-key")
	c5, fake5, ch5 := newConsumeTest(t, key, nil, time.Millisecond)
	c5.TicketKey = badKey
	c5.Request(ConsumeRequest{EventID: "consume:5", UserID: "u", CharacterID: "c", ItemDefID: "potion_health", Count: 1})
	select {
	case res := <-ch5:
		t.Fatalf("bad key unexpectedly delivered a result: %+v", res)
	case <-time.After(150 * time.Millisecond):
	}
	if fake5.callCount() < 2 {
		t.Fatalf("bad signature was not retried: calls=%d", fake5.callCount())
	}
	if _, accepted, _, _, _, failed, _ := c5.Stats(); accepted != 0 || failed < 1 {
		t.Fatalf("bad key stats accepted=%d failed=%d", accepted, failed)
	}
	// 6. Server applied the consume but the first response was lost (500):
	// the retry is a duplicate carrying the committed revision, delivered
	// exactly once as accepted.
	c6, fake6, ch6 := newConsumeTest(t, key, []int{500, -1}, time.Millisecond)
	c6.Request(ConsumeRequest{EventID: "consume:6", UserID: "u", CharacterID: "c", ItemDefID: "potion_health", Count: 1})
	select {
	case res := <-ch6:
		if !res.Accepted || !res.Duplicate || res.Remaining != 2 || res.Revision != 7 || res.EventID != "consume:6" {
			t.Fatalf("lost-response duplicate result = %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no result after lost response retry")
	}
	if fake6.callCount() != 2 {
		t.Fatalf("lost-response retry calls = %d, want2", fake6.callCount())
	}
	if _, accepted, duplicate, _, _, _, retried := c6.Stats(); accepted != 1 || duplicate != 1 || retried != 1 {
		t.Fatalf("lost-response stats accepted=%d duplicate=%d retried=%d", accepted, duplicate, retried)
	}
	select {
	case extra := <-ch6:
		t.Fatalf("lost-response delivered twice: %+v", extra)
	default:
	}
	_ = atomic.Int64{}
}
