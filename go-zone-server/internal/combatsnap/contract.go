// Package combatsnap fetches the authoritative combat snapshot that Nakama
// derives from the saved character (level, equipment, armor and weapon
// slots) into the Go Zone. The HTTP call and the service-session token live
// on a bounded background worker, never on the 60 Hz simulation loop; the
// zone only hands the worker a target list and receives immutable results.
package combatsnap

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// RPCID is the Nakama RPC the zone calls.
	RPCID = "zone_combat_snapshot"
	// ConsumeRPCID is the signed consumable consumption RPC.
	ConsumeRPCID = "zone_consume_item"
	// Format is the snapshot contract version understood by this zone.
	Format = 1
)

// Request is the signed server-to-server fetch request. Its canonical
// signature input ("snap|uid|cid|charref") mirrors nakama-server
// combat_snapshot.go (cross-repo golden test).
type Request struct {
	UserID      string `json:"user_id"`
	CharacterID string `json:"character_id"`
	CharRef     string `json:"char_ref"`
	Sig         string `json:"sig"`
}

// Stats mirrors nakama-server CombatStatsSnapshot.
type Stats struct {
	PhysicalArmor  int     `json:"physical_armor"`
	ElementalArmor int     `json:"elemental_armor"`
	Resistances    [6]int  `json:"resistances"`
	DamageScale    float64 `json:"damage_scale"`
	Level          int     `json:"level"`
}

// Snapshot mirrors nakama-server CombatSnapshot.
type Snapshot struct {
	Format        int    `json:"format"`
	UserID        string `json:"user_id"`
	CharacterID   string `json:"character_id"`
	CharRef       string `json:"char_ref"`
	Name          string `json:"name"`
	Realm         int    `json:"realm"`
	Level         int    `json:"level"`
	XPTotal       int64  `json:"xp_total"`
	Revision      int64  `json:"revision"`
	UpdatedAt     int64  `json:"updated_at"`
	PrimaryWeapon int    `json:"primary_weapon"`
	AltWeapon     int    `json:"alt_weapon"`
	Consumables   [2]int `json:"consumables"`
	Stats         Stats  `json:"stats"`
}

// Target identifies one online player to refresh.
type Target struct {
	NetID       uint16
	UserID      string
	CharacterID string
	CharRef     string
}

func sigInput(userID, characterID, charRef string) string {
	return "snap|" + userID + "|" + characterID + "|" + charRef
}

// SignRequest returns the base64url HMAC-SHA256 of the request fields.
func SignRequest(r Request, key []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(sigInput(r.UserID, r.CharacterID, r.CharRef)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyRequest checks a request signature in constant time.
func VerifyRequest(r Request, key []byte) bool {
	return hmac.Equal([]byte(SignRequest(r, key)), []byte(r.Sig))
}

// MaxQueue bounds the pending fetch queue; a full queue drops the request
// (the periodic refresh will retry the same player).
const MaxQueue = 128

// Fetcher is a bounded background worker that posts signed snapshot RPCs to
// Nakama and delivers successful snapshots through OnSnapshot (called from
// the worker goroutine; the callback must be non-blocking).
type Fetcher struct {
	Addr      string // Nakama HTTP base, e.g. http://127.0.0.1:8450
	ServerKey string
	TicketKey []byte
	Log       *slog.Logger

	// Targets lists the players to refresh periodically (called from the
	// worker goroutine every Every; may be nil when Every == 0).
	Targets func() []Target
	Every   time.Duration
	// OnSnapshot receives a validated snapshot for a target.
	OnSnapshot func(t Target, s Snapshot)

	client *http.Client
	queue  chan Target

	mu    sync.Mutex
	token string

	done chan struct{}
	once sync.Once

	requested atomic.Int64
	applied   atomic.Int64
	dropped   atomic.Int64
	failed    atomic.Int64
}

// NewFetcher builds a fetcher with a bounded queue and a short HTTP timeout.
func NewFetcher(addr, serverKey string, ticketKey []byte, log *slog.Logger) *Fetcher {
	if log == nil {
		log = slog.Default()
	}
	return &Fetcher{
		Addr: addr, ServerKey: serverKey, TicketKey: ticketKey, Log: log,
		client: &http.Client{Timeout: 3 * time.Second},
		queue:  make(chan Target, MaxQueue),
		done:   make(chan struct{}),
	}
}

// Start launches the worker (and the periodic refresh ticker if Every > 0).
func (f *Fetcher) Start() {
	go f.worker()
}

// Stop asks the worker to exit once the current request returns.
func (f *Fetcher) Stop() {
	f.once.Do(func() { close(f.done) })
}

// Request enqueues one target without blocking the caller (tick or join).
func (f *Fetcher) Request(t Target) {
	if t.UserID == "" || t.CharacterID == "" {
		return
	}
	f.requested.Add(1)
	select {
	case f.queue <- t:
	default:
		f.dropped.Add(1)
		f.Log.Warn("combat snapshot queue full, dropping", "user", t.UserID, "char", t.CharacterID)
	}
}

// Stats returns cumulative counters for observability and tests.
func (f *Fetcher) Stats() (requested, applied, dropped, failed int64) {
	return f.requested.Load(), f.applied.Load(), f.dropped.Load(), f.failed.Load()
}

func (f *Fetcher) worker() {
	var ticker *time.Ticker
	var ticks <-chan time.Time
	if f.Every > 0 && f.Targets != nil {
		ticker = time.NewTicker(f.Every)
		ticks = ticker.C
		defer ticker.Stop()
	}
	for {
		select {
		case <-f.done:
			return
		case t := <-f.queue:
			f.fetchOnce(t)
		case <-ticks:
			for _, t := range f.Targets() {
				f.Request(t)
			}
		}
	}
}

func (f *Fetcher) fetchOnce(t Target) {
	req := Request{UserID: t.UserID, CharacterID: t.CharacterID, CharRef: t.CharRef}
	req.Sig = SignRequest(req, f.TicketKey)
	inner, err := json.Marshal(req)
	if err != nil {
		f.failed.Add(1)
		return
	}
	// Nakama's HTTP RPC gateway takes the payload as a JSON string.
	body, err := json.Marshal(string(inner))
	if err != nil {
		f.failed.Add(1)
		return
	}
	status, payload, err := f.postRPC(RPCID, body)
	if err != nil || status != http.StatusOK {
		f.failed.Add(1)
		if f.Log != nil {
			f.Log.Debug("combat snapshot fetch failed", "user", t.UserID, "char", t.CharacterID,
				"status", status, "err", err, "payload", truncate(payload, 160))
		}
		return
	}
	var snap Snapshot
	if err := json.Unmarshal([]byte(payload), &snap); err != nil {
		f.failed.Add(1)
		f.Log.Warn("combat snapshot decode failed", "user", t.UserID, "err", err)
		return
	}
	if snap.Format > Format || snap.UserID != t.UserID || snap.CharacterID != t.CharacterID ||
		(t.CharRef != "" && snap.CharRef != "" && snap.CharRef != t.CharRef) {
		f.failed.Add(1)
		f.Log.Warn("combat snapshot rejected", "user", t.UserID, "char", t.CharacterID,
			"format", snap.Format, "got_user", snap.UserID, "got_char", snap.CharacterID)
		return
	}
	f.applied.Add(1)
	if f.OnSnapshot != nil {
		f.OnSnapshot(t, snap)
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func (f *Fetcher) invalidateToken() {
	f.mu.Lock()
	f.token = ""
	f.mu.Unlock()
}

func (f *Fetcher) ensureToken() (string, error) {
	f.mu.Lock()
	if f.token != "" {
		tok := f.token
		f.mu.Unlock()
		return tok, nil
	}
	f.mu.Unlock()
	body := []byte(`{"id":"zone-combat-stats"}`)
	req, err := http.NewRequest(http.MethodPost,
		strings.TrimRight(f.Addr, "/")+"/v2/account/authenticate/device?create=true",
		bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(f.ServerKey, "")
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("device auth status %d: %s", resp.StatusCode, truncate(string(raw), 120))
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", errors.New("device auth returned no token")
	}
	f.mu.Lock()
	f.token = out.Token
	f.mu.Unlock()
	return out.Token, nil
}

func (f *Fetcher) postRPC(id string, body []byte) (int, string, error) {
	token, err := f.ensureToken()
	if err != nil {
		return 0, "", err
	}
	req, err := http.NewRequest(http.MethodPost,
		strings.TrimRight(f.Addr, "/")+"/v2/rpc/"+id, bytes.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusUnauthorized {
		f.invalidateToken()
	}
	var envelope struct {
		Payload string `json:"payload"`
	}
	inner := string(raw)
	if json.Unmarshal(raw, &envelope) == nil && envelope.Payload != "" {
		inner = envelope.Payload
	}
	return resp.StatusCode, inner, nil
}
