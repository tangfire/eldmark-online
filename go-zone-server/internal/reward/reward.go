// Package reward settles combat rewards from the Go Zone into Nakama
// Storage. The zone is the kill authority: it computes XP/gold per the
// original fixed table (progression.md phase5) and posts an HMAC-signed
// grant to Nakama's settle_combat RPC over a service session. The client
// never submits rewards or progress; Nakama re-validates amounts, re-derives
// the level and applies everything idempotently (nakama-server
// progression*.go and quest*.go).
package reward

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Table is the phase-5 fixed XP/gold of progression.md §6 (hollow40/2,
// realm_guard60/3, ford_captain400/50, realm_captain400/50), keyed by the
// NPC display names this slice spawns. The M5 bandit reuses the hollow
// tier (documented in PROGRESSION_MIGRATION.md); dummies and players are
// not settled here.
var Table = map[string][2]int{
	"Hollow Guard":     {40, 2},
	"Bandit Swordsman": {40, 2},
	"Garrison Guard":   {60, 3},
	"Ford Captain":     {400, 50},
	"Garrison Captain": {400, 50},
}

// ForVictim looks up the reward of a victim display name.
func ForVictim(victimName string) (xp, gold int, ok bool) {
	row, found := Table[victimName]
	if !found {
		return 0, 0, false
	}
	return row[0], row[1], true
}

// Grant is one settle attempt (Sig filled by the settler). The json tags
// are the wire contract with nakama-server's settleRequest.
type Grant struct {
	GrantID     string `json:"grant_id"`
	CharacterID string `json:"character_id"`
	UserID      string `json:"user_id"`
	XP          int64  `json:"xp"`
	Gold        int64  `json:"gold"`
	Sig         string `json:"sig"`
}

// GameplayEvent is the zone's generic authoritative event (QUEST_MIGRATION
// section2): the zone knows nothing about quests - Nakama maps type/target
// to objectives. The json tags are the wire contract with progress_event.
type GameplayEvent struct {
	EventID      string         `json:"event_id"`
	Type         string         `json:"type"`
	Target       string         `json:"target"`
	Participants []EventSubject `json:"participants"`
	Sig          string         `json:"sig"`
}

// EventSubject is one affected character of an event.
type EventSubject struct {
	UserID      string `json:"user_id"`
	CharacterID string `json:"character_id"`
}

// gameplaySigInput mirrors nakama-server quest.go gameplaySigInput exactly
// (golden tests on both sides pin the encoding - cross-repo contract).
func gameplaySigInput(e GameplayEvent) string {
	out := "evt|" + e.EventID + "|" + e.Type + "|" + e.Target + "|"
	for i, p := range e.Participants {
		if i > 0 {
			out += ","
		}
		out += p.UserID + ":" + p.CharacterID
	}
	return out
}

// SignGameplay is the base64url HMAC-SHA256 of the canonical event string.
func SignGameplay(e GameplayEvent, key []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(gameplaySigInput(e)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// MarshalGameplay wraps the signed event as the JSON-string RPC body.
func MarshalGameplay(e GameplayEvent) ([]byte, error) {
	inner, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	return json.Marshal(string(inner))
}

// sigInput mirrors nakama-server progression.go settleSigInput exactly; the
// golden test on both sides pins the encoding (cross-repo contract).
func sigInput(g Grant) string {
	return fmt.Sprintf("%s|%s|%s|%d|%d", g.GrantID, g.CharacterID, g.UserID, g.XP, g.Gold)
}

// Settler posts grants to Nakama from a background worker (never on the
// simulation tick): service session auth, HMAC signature, bounded retries.
// Addr is operator configuration only (-nakama-addr flag / environment),
// never derived from client input: the destination is the fixed local
// Nakama of this deployment (no user-influenced URL, no redirect following
// beyond the client's default policy).
type Settler struct {
	Addr      string // Nakama HTTP base, e.g. http://127.0.0.1:8450
	ServerKey string // Nakama server key (device auth)
	TicketKey []byte // shared ZONE_TICKET_KEY (grant signing)
	ZoneID    string // grant id prefix context
	Log       *slog.Logger

	client  *http.Client
	queue   chan postItem
	done    chan struct{}
	once    sync.Once
	dropped atomic.Int64
	retries atomic.Int64

	mu    sync.Mutex
	token string
}

// NewSettler builds a settler with a bounded queue (64 grants).
func NewSettler(addr, serverKey string, ticketKey []byte, zoneID string, log *slog.Logger) *Settler {
	return &Settler{
		Addr: addr, ServerKey: serverKey, TicketKey: ticketKey, ZoneID: zoneID, Log: log,
		client: &http.Client{Timeout: 5 * time.Second},
		queue:  make(chan postItem, 64),
		done:   make(chan struct{}),
	}
}

// Start launches the worker goroutine.
func (s *Settler) Start() {
	go s.worker()
}

// Stop drains nothing further and joins the worker.
func (s *Settler) Stop() {
	s.once.Do(func() { close(s.done) })
}

// dropped counts grants/events lost to a full queue (observable bounded
// durability: there is NO persistent redelivery — a crash or a full
// queue can lose an item, and this counter is how tests and operators
// see it; M6-2C-NIGHT-02 N).
func (s *Settler) Dropped() int64 { return s.dropped.Load() }

// Retries counts re-attempts after a retryable failure (network/5xx/
// re-auth/NOT_FOUND) — the observability half of the retry ladder
// (M6-2C-NIGHT-02 S). Bounded label: one counter, never per item.
func (s *Settler) Retries() int64 { return s.retries.Load() }

// postItem is one queued HTTP RPC call.
type postItem struct {
	rpc  string // "settle_combat" | "progress_event"
	body []byte
	note string // log context
}

// Submit queues a combat reward grant without blocking the tick; a full
// queue drops with a log (the zone kill -9 durability bound of the original).
func (s *Settler) Submit(g Grant) {
	g.Sig = Sign(g, s.TicketKey)
	body, err := MarshalBody(g)
	if err != nil {
		s.Log.Error("reward marshal", "err", err)
		return
	}
	s.enqueue(postItem{rpc: "settle_combat", body: body, note: "grant " + g.GrantID})
}

// SubmitGameplay queues a generic authoritative event (quest progress on
// the Nakama side); same non-blocking contract as Submit.
func (s *Settler) SubmitGameplay(e GameplayEvent) {
	e.Sig = SignGameplay(e, s.TicketKey)
	body, err := MarshalGameplay(e)
	if err != nil {
		s.Log.Error("gameplay marshal", "err", err)
		return
	}
	s.enqueue(postItem{rpc: "progress_event", body: body, note: "event " + e.EventID})
}

func (s *Settler) enqueue(item postItem) {
	select {
	case s.queue <- item:
	default:
		s.dropped.Add(1)
		s.Log.Warn("reward queue full, dropping", "item", item.note)
	}
}

func (s *Settler) worker() {
	for {
		select {
		case <-s.done:
			return
		case item := <-s.queue:
			s.post(item)
		}
	}
}

// settle is the test-facing entry for one grant (signs and posts it).
func (s *Settler) settle(g Grant) {
	g.Sig = Sign(g, s.TicketKey)
	body, err := MarshalBody(g)
	if err != nil {
		s.Log.Error("reward marshal", "err", err)
		return
	}
	s.post(postItem{rpc: "settle_combat", body: body, note: "grant " + g.GrantID})
}

// post delivers one item with retries: re-auth on401, retry5xx/network and
// NOT_FOUND (the profile may appear after the kill), drop on definitive4xx.
func (s *Settler) post(item postItem) {
	body := item.body
	// Retryable: network/5xx, expired session (401 + re-auth) and
	// NOT_FOUND — the kill can beat the client's first get_profile, and the
	// profile appears moments later; bounded at ~30 s like the original's
	// save-retry ladder.
	backoff := []time.Duration{
		200 * time.Millisecond, 500 * time.Millisecond, time.Second,
		2 * time.Second, 4 * time.Second, 8 * time.Second, 8 * time.Second, 8 * time.Second,
	}
	for attempt := 0; ; attempt++ {
		status, payload, err := s.postRPC(item.rpc, body)
		if err == nil && status == http.StatusOK {
			s.Log.Info("reward settled", "item", item.note, "result", payload)
			return
		}
		if err == nil && status == http.StatusUnauthorized {
			s.invalidateToken()
		}
		retryable := err != nil || status >= 500 || status == http.StatusUnauthorized ||
			status == http.StatusNotFound
		if retryable {
			if attempt < len(backoff) {
				s.retries.Add(1)
				time.Sleep(backoff[attempt])
				continue
			}
			s.Log.Error("reward settle failed", "item", item.note,
				"status", status, "err", err, "payload", payload)
			return
		}
		// Definitive4xx (bad signature/argument): log and drop.
		s.Log.Error("reward settle rejected", "item", item.note,
			"status", status, "payload", payload)
		return
	}
}

func (s *Settler) invalidateToken() {
	s.mu.Lock()
	s.token = ""
	s.mu.Unlock()
}

// ensureToken authenticates the service device once (Nakama default
// expiry is2 h; a401 re-authenticates).
func (s *Settler) ensureToken(ctx context.Context) (string, error) {
	s.mu.Lock()
	if s.token != "" {
		tok := s.token
		s.mu.Unlock()
		return tok, nil
	}
	s.mu.Unlock()

	body := []byte(`{"id":"zone-settler"}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(s.Addr, "/")+"/v2/account/authenticate/device?create=true",
		bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(s.ServerKey, "")
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("device auth status %d: %s", resp.StatusCode, string(raw))
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", fmt.Errorf("device auth returned no token")
	}
	s.mu.Lock()
	s.token = out.Token
	s.mu.Unlock()
	return out.Token, nil
}

// postRPC calls /v2/rpc/<id> with the JSON-string body Nakama's HTTP
// gateway expects.
func (s *Settler) postRPC(id string, body []byte) (int, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	token, err := s.ensureToken(ctx)
	if err != nil {
		return 0, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(s.Addr, "/")+"/v2/rpc/"+id, bytes.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	// Unwrap {"payload":"..."} when present.
	var envelope struct {
		Payload string `json:"payload"`
	}
	inner := string(raw)
	if json.Unmarshal(raw, &envelope) == nil && envelope.Payload != "" {
		inner = envelope.Payload
	}
	return resp.StatusCode, inner, nil
}

// Sign is the base64url HMAC-SHA256 over the canonical grant string with
// the shared ZONE_TICKET_KEY (mirrors nakama-server SignSettle; both
// golden tests pin one vector — cross-repo contract).
func Sign(g Grant, key []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(sigInput(g)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// MarshalBody wraps the signed grant as the JSON-string RPC body.
func MarshalBody(g Grant) ([]byte, error) {
	inner, err := json.Marshal(g)
	if err != nil {
		return nil, err
	}
	return json.Marshal(string(inner))
}
