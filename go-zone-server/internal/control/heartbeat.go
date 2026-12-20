// Package control is the M6-1 zone→Nakama control-plane client: it pushes
// the zone_heartbeat RPC (status, capacity, endpoint) on a fixed interval so
// the Nakama registry can allocate join_zone targets and mark silent zones
// lost. Trust model matches the settle channel: a service device session
// plus an HMAC over the canonical heartbeat with the shared ZONE_TICKET_KEY.
package control

import (
	"bytes"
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
	"time"
)

// Golden heartbeat vector — MUST equal the nakama-server
// zone_registry_test.go TestGoldenHeartbeat value. Any change to the
// canonical input breaks one of the two suites.
const GoldenHeartbeat = "v0eiMwgEVBKexL0WP7CuwAghXqxdatPQyhrHIvvOvLg"

// Heartbeat is the signed payload pushed every interval.
type Heartbeat struct {
	ZoneID     string `json:"zone_id"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Protocol   uint8  `json:"protocol"`
	MaxPlayers int    `json:"max_players"`
	Sessions   int    `json:"sessions"`
	Tick       uint32 `json:"tick"`
	State      string `json:"state"` // "live" | "draining"
	TS         int64  `json:"ts"`
	Sig        string `json:"sig"`
}

// SigInput is the cross-repo canonical string:
//
//	zone|zone_id|host|port|proto|max|sessions|tick|state|ts
func SigInput(h Heartbeat) string {
	return fmt.Sprintf("zone|%s|%s|%d|%d|%d|%d|%d|%s|%d",
		h.ZoneID, h.Host, h.Port, int(h.Protocol), h.MaxPlayers,
		h.Sessions, h.Tick, h.State, h.TS)
}

// Sign returns base64url(HMAC-SHA256(key, SigInput)).
func Sign(h Heartbeat, key []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(SigInput(h)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Status is what the reporter samples from the running actor each beat.
type Status struct {
	Sessions int
	Tick     uint32
	Draining bool
}

// Reporter pushes heartbeats until stopped. The first beat fires immediately
// so a zone is allocatable as soon as Nakama is up; later beats are
// best-effort (a failed POST just means the registry may mark the zone lost
// until the next success — self-healing).
type Reporter struct {
	nakamaHTTP string // host:port
	serverKey  string
	key        []byte
	hb         Heartbeat // template; Sessions/Tick/State filled per beat
	interval   time.Duration
	status     func() Status
	log        *slog.Logger
	client     *http.Client

	mu      sync.Mutex
	token   string
	stop    chan struct{}
	running bool

	// Chat presence (M6-2B §5.1): armed via ConfigurePresence; the wake
	// channel turns READY/LEAVE events into an immediate roster push.
	presenceAddr   string
	presenceRoster func() []string
	wake           chan struct{}
	// M6-2B.1 §2.2: the process instance generation (stamped once in
	// ConfigurePresence) and the monotonic roster sequence — both go
	// into the signed payload so Nakama can order reports without
	// trusting wall-clock seconds.
	presenceGen uint64
	presenceSeq uint64

	// Party rosters (M6-2C-NIGHT-02 N): the authoritative membership as
	// Nakama's heartbeat RESPONSE reports it for this zone's characters.
	// Stored wholesale (a beat replaces the slice, never mutates it), so
	// the kill path's single load is one consistent version.
	rosters []PartyRosterSync
	// lastAbsorb is when party_rosters last SUCCESSFULLY replaced the
	// cache (zero = never). rosterMaxAge bounds how long a cache may
	// survive WITHOUT such a replace: a long Nakama outage degrades the
	// kill path to "no party eligibility" instead of immortal
	// membership (M6-2C-05 finding1).
	lastAbsorb   time.Time
	rosterMaxAge time.Duration
}

// New creates a reporter. interval <=0 defaults to2 s (the registry's
// ZONE_HEARTBEAT_SECONDS default; both sides must agree on the cadence
// for the3× lost rule to hold).
func New(nakamaHTTP, serverKey string, ticketKey []byte, zoneID, host string,
	port int, protocol uint8, maxPlayers int, interval time.Duration,
	status func() Status, log *slog.Logger) *Reporter {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	return &Reporter{
		wake:         make(chan struct{}, 1),
		nakamaHTTP:   nakamaHTTP,
		serverKey:    serverKey,
		key:          ticketKey,
		rosterMaxAge: 15 * interval, //15 beats without a replace = stale
		hb: Heartbeat{
			ZoneID: zoneID, Host: host, Port: port, Protocol: protocol,
			MaxPlayers: maxPlayers, State: "live",
		},
		interval: interval,
		status:   status,
		log:      log,
		client:   &http.Client{Timeout: 5 * time.Second},
		stop:     make(chan struct{}),
	}
}

// Start launches the beat loop (idempotent).
func (r *Reporter) Start() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running {
		return
	}
	r.running = true
	r.stop = make(chan struct{})
	go r.loop(r.stop)
}

// Stop terminates the beat loop (idempotent).
func (r *Reporter) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.running {
		return
	}
	r.running = false
	close(r.stop)
}

func (r *Reporter) loop(stop chan struct{}) {
	r.beat()
	r.beatPresence()
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			r.beat()
			// The roster rides the heartbeat cadence: renewal for free,
			// full state every beat (M6-2B §5.1).
			r.beatPresence()
		case <-r.wake:
			// READY/LEAVE: push the roster NOW (the heartbeat itself
			// can wait for its ticker).
			r.beatPresence()
		}
	}
}

// PartyRosterSync is one party in the heartbeat response (field names
// are the contract with nakama-server's partyRosterOut — both sides
// pin them in their tests).
type PartyRosterSync struct {
	PartyID string   `json:"party_id"`
	Leader  string   `json:"leader"`
	Members []string `json:"members"`
}

// RosterParties converts the sync entries into the [][]string party
// snapshots the kill evaluation takes (every roster, full cross-zone
// membership included).
func RosterParties(rs []PartyRosterSync) [][]string {
	if len(rs) == 0 {
		return nil
	}
	out := make([][]string, 0, len(rs))
	for _, e := range rs {
		out = append(out, append([]string(nil), e.Members...))
	}
	return out
}

// absorbHeartbeatResponse parses a zone_heartbeat response body and
// stores its party rosters (testable without HTTP).
//
// Step 0 (M6-2C-05 finding1): Nakama's default RpcFuncHttp wraps the
// handler's JSON string as {"payload":"<inner>"} — unwrap it FIRST,
// the same way the reward client does (reward.go postRPC), otherwise
// the roster field is never seen and a joined party reads as0 teams.
//
// Then four cases (M6-2C-04 D + finding1):
//
//   - malformed body → keep: a failed beat never clears the roster;
//   - field ABSENT or null (older Nakama without the party wiring) →
//     keep: no information, no destruction;
//   - field PRESENT — even as an explicit [] → REPLACE this zone's
//     snapshot wholesale AND stamp lastAbsorb: the empty list is the
//     authoritative clear (everyone left, the party dissolved), so the
//     kill path can never read an indefinitely stale party eligibility;
//   - a cache whose last replace is older than rosterMaxAge is
//     degraded to empty by expireRosters (long Nakama outage — the
//     roster may not outlive the outage).
//
// The reporter holds ONLY its own zone's rosters (the heartbeat names
// the zone); another zone's reporter is a separate cache and is never
// touched here. Called from the reporter's own loop goroutine — the
// TickFire 60 Hz tick never waits on this RPC.
func (r *Reporter) absorbHeartbeatResponse(raw []byte) {
	// Unwrap {"payload":"..."} when present (Nakama's default RPC
	// envelope); a direct inner body (older tests / unwrap mode) parses
	// as-is because the envelope has no payload string.
	var envelope struct {
		Payload string `json:"payload"`
	}
	inner := raw
	if json.Unmarshal(raw, &envelope) == nil && envelope.Payload != "" {
		inner = []byte(envelope.Payload)
	}
	var resp struct {
		PartyRosters *[]PartyRosterSync `json:"party_rosters"`
	}
	if err := json.Unmarshal(inner, &resp); err != nil || resp.PartyRosters == nil {
		return
	}
	r.mu.Lock()
	r.rosters = *resp.PartyRosters
	r.lastAbsorb = time.Now()
	r.mu.Unlock()
}

// Rosters returns the latest roster snapshot (the backing array is
// immutable after store: a concurrent beat installs a NEW one).
func (r *Reporter) Rosters() []PartyRosterSync {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rosters
}

// expireRosters degrades a cache that has gone stale without a
// successful replace (clears it and stops warning until the next
// absorb). Called from the beat loop only — never from the tick, never
// from the kill path (M6-2C-05 finding1: long-outage policy).
func (r *Reporter) expireRosters(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lastAbsorb.IsZero() || r.rosterMaxAge <= 0 {
		return // never absorbed (cache is empty anyway)
	}
	if now.Sub(r.lastAbsorb) > r.rosterMaxAge {
		r.log.Warn("party roster degraded: heartbeat outage, clearing stale cache",
			"age", now.Sub(r.lastAbsorb).String(), "max", r.rosterMaxAge.String())
		r.rosters = nil
		r.lastAbsorb = time.Time{}
	}
}

func (r *Reporter) beat() {
	// degrade-first: a cache older than rosterMaxAge must not survive
	// into this beat even if the POST below succeeds with no field
	r.expireRosters(time.Now())
	h := r.hb
	if r.status != nil {
		st := r.status()
		h.Sessions = st.Sessions
		h.Tick = st.Tick
		if st.Draining {
			h.State = "draining"
		} else {
			h.State = "live"
		}
	}
	h.TS = time.Now().Unix()
	h.Sig = Sign(h, r.key)
	inner, err := json.Marshal(h)
	if err != nil {
		r.log.Error("zone_heartbeat marshal failed", "err", err)
		return
	}
	// Nakama's HTTP RPC endpoint wants the payload as a JSON *string*.
	body, err := json.Marshal(string(inner))
	if err != nil {
		r.log.Error("zone_heartbeat wrap failed", "err", err)
		return
	}
	status, raw, err := r.post("zone_heartbeat", body)
	if err != nil {
		r.log.Debug("zone_heartbeat failed", "err", err)
		return
	}
	if status == http.StatusUnauthorized {
		// Re-authenticate once and retry (the settle channel's rule).
		r.mu.Lock()
		r.token = ""
		r.mu.Unlock()
		if status, raw, err = r.post("zone_heartbeat", body); err != nil || status != http.StatusOK {
			r.log.Debug("zone_heartbeat retry failed", "status", status, "err", err)
			return
		}
	} else if status != http.StatusOK {
		r.log.Debug("zone_heartbeat rejected", "status", status, "body", truncate(raw, 200))
		return
	}
	r.absorbHeartbeatResponse(raw) // party rosters ride the response (N)
	r.log.Debug("zone_heartbeat ok", "zone", h.ZoneID, "sessions", h.Sessions, "tick", h.Tick)
}

// post calls /v2/rpc/<id> with the service device session (re-authing once
// if there is no token yet).
func (r *Reporter) post(id string, body []byte) (int, []byte, error) {
	r.mu.Lock()
	token := r.token
	r.mu.Unlock()
	if token == "" {
		var err error
		if token, err = r.auth(); err != nil {
			return 0, nil, err
		}
	}
	url := fmt.Sprintf("http://%s/v2/rpc/%s", r.nakamaHTTP, id)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := r.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, raw, nil
}

// auth obtains the service device session (same flow as the settle channel).
func (r *Reporter) auth() (string, error) {
	url := fmt.Sprintf("http://%s/v2/account/authenticate/device?create=true", r.nakamaHTTP)
	payload, err := json.Marshal(map[string]string{"id": "zone-control-" + r.hb.ZoneID})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(r.serverKey, "")
	resp, err := r.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("device auth status %d: %s", resp.StatusCode, truncate(raw, 200))
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", fmt.Errorf("device auth returned no token: %s", truncate(raw, 200))
	}
	r.mu.Lock()
	r.token = out.Token
	r.mu.Unlock()
	return out.Token, nil
}

func truncate(b []byte, n int) string {
	s := string(b)
	if len(s) > n {
		return s[:n] + "…"
	}
	return strings.TrimSpace(s)
}
