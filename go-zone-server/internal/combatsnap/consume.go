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

// M6-4 §I: signed consumable consumption. When the zone commits a drink it
// queues a consume request; Nakama atomically removes one unit from the
// saved stack (idempotent by event_id). Only a confirmed response lets the
// world apply the potion effect; a definitive rejection rolls the local
// charge/cooldown back.

// ConsumeRequest mirrors nakama-server ConsumeItemRequest. Canonical
// signature: "consume|event_id|user_id|character_id|item_def_id|count".
type ConsumeRequest struct {
	EventID     string `json:"event_id"`
	UserID      string `json:"user_id"`
	CharacterID string `json:"character_id"`
	ItemDefID   string `json:"item_def_id"`
	Count       int    `json:"count"`
	Sig         string `json:"sig"`
}

func consumeSigInput(r ConsumeRequest) string {
	return "consume|" + r.EventID + "|" + r.UserID + "|" + r.CharacterID + "|" +
		r.ItemDefID + "|" + fmt.Sprintf("%d", r.Count)
}

// SignConsumeRequest returns the base64url HMAC-SHA256 of the request.
func SignConsumeRequest(r ConsumeRequest, key []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(consumeSigInput(r)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyConsumeRequest checks a request signature in constant time.
func VerifyConsumeRequest(r ConsumeRequest, key []byte) bool {
	return hmac.Equal([]byte(SignConsumeRequest(r, key)), []byte(r.Sig))
}

// ConsumeResult is delivered once per consumption request.
type ConsumeResult struct {
	EventID   string
	Accepted  bool
	Duplicate bool
	Remaining int
	Revision  int64
	Error     string
}

// ConsumeMaxQueue bounds the pending consumption queue.
const ConsumeMaxQueue = 64

// Consumer posts signed consume requests from a bounded background worker
// (never on the 60 Hz tick). Network/5xx/401 failures retry with a bounded
// backoff; a definitive 4xx rejection is reported as accepted=false so the
// world can roll the local effect back.
type Consumer struct {
	Addr      string
	ServerKey string
	TicketKey []byte
	Log       *slog.Logger
	// RetryBase is the first retry delay (default 200ms; tests shorten it).
	RetryBase time.Duration
	// OnResult is called from the worker goroutine; it must be non-blocking.
	OnResult func(ConsumeResult)

	client *http.Client
	queue  chan ConsumeRequest
	done   chan struct{}
	once   sync.Once

	mu    sync.Mutex
	token string

	requested atomic.Int64
	accepted  atomic.Int64
	duplicate atomic.Int64
	rejected  atomic.Int64
	dropped   atomic.Int64
	failed    atomic.Int64
	retried   atomic.Int64
}

// NewConsumer builds a consumer with a bounded queue and short timeout.
func NewConsumer(addr, serverKey string, ticketKey []byte, log *slog.Logger) *Consumer {
	if log == nil {
		log = slog.Default()
	}
	return &Consumer{
		Addr: addr, ServerKey: serverKey, TicketKey: ticketKey, Log: log,
		RetryBase: 200 * time.Millisecond,
		client:    &http.Client{Timeout: 4 * time.Second},
		queue:     make(chan ConsumeRequest, ConsumeMaxQueue),
		done:      make(chan struct{}),
	}
}

// Start launches the worker.
func (c *Consumer) Start() { go c.worker() }

// Stop asks the worker to exit once the current request returns.
func (c *Consumer) Stop() {
	c.once.Do(func() { close(c.done) })
}

// Request enqueues a consume request without blocking the caller.
func (c *Consumer) Request(r ConsumeRequest) {
	if r.Count == 0 {
		r.Count = 1
	}
	c.requested.Add(1)
	select {
	case c.queue <- r:
	default:
		c.dropped.Add(1)
		c.Log.Warn("consume queue full, dropping", "event", r.EventID)
	}
}

// Stats returns cumulative counters.
func (c *Consumer) Stats() (requested, accepted, duplicate, rejected, dropped, failed, retried int64) {
	return c.requested.Load(), c.accepted.Load(), c.duplicate.Load(), c.rejected.Load(),
		c.dropped.Load(), c.failed.Load(), c.retried.Load()
}

func (c *Consumer) worker() {
	for {
		select {
		case <-c.done:
			return
		case req := <-c.queue:
			c.deliver(req)
		}
	}
}

func (c *Consumer) deliver(r ConsumeRequest) {
	r.Count = 1
	if r.Sig == "" {
		r.Sig = SignConsumeRequest(r, c.TicketKey)
	}
	inner, err := json.Marshal(r)
	if err != nil {
		c.failed.Add(1)
		return
	}
	body, err := json.Marshal(string(inner))
	if err != nil {
		c.failed.Add(1)
		return
	}
	base := c.RetryBase
	if base <= 0 {
		base = 200 * time.Millisecond
	}
	const attempts = 6
	for attempt := 0; attempt < attempts; attempt++ {
		status, payload, err := c.postRPC(ConsumeRPCID, body)
		if err == nil && status == http.StatusOK {
			var out struct {
				Applied   bool  `json:"applied"`
				Duplicate bool  `json:"duplicate"`
				Remaining int   `json:"remaining"`
				Revision  int64 `json:"revision"`
			}
			if jsonErr := json.Unmarshal([]byte(payload), &out); jsonErr == nil &&
				(out.Applied || out.Duplicate) {
				c.accepted.Add(1)
				if out.Duplicate {
					c.duplicate.Add(1)
				}
				if c.OnResult != nil {
					c.OnResult(ConsumeResult{EventID: r.EventID, Accepted: true,
						Duplicate: out.Duplicate, Remaining: out.Remaining, Revision: out.Revision})
				}
				return
			}
			c.failed.Add(1)
			c.Log.Warn("consume response malformed", "event", r.EventID, "payload", truncate(payload, 160))
			if c.OnResult != nil {
				c.OnResult(ConsumeResult{EventID: r.EventID, Accepted: false, Error: "malformed response"})
			}
			return
		}
		retryable := err != nil || status >= 500 || status == http.StatusUnauthorized ||
			status == http.StatusRequestTimeout || status == http.StatusTooManyRequests
		if retryable {
			if attempt+1 < attempts {
				c.retried.Add(1)
				time.Sleep(base << uint(attempt))
				continue
			}
			c.failed.Add(1)
			c.Log.Error("consume failed after retries", "event", r.EventID, "status", status, "err", err)
			// Ambiguous outcome: do not silently swallow the item; the
			// operator log/counter records it and the world keeps its
			// optimistic state pending a later authoritative snapshot.
			return
		}
		// Definitive 4xx rejection (no item, bad request, forbidden): the
		// world rolls back the local charge/cooldown and applies no effect.
		c.rejected.Add(1)
		c.Log.Info("consume rejected by Nakama", "event", r.EventID, "status", status,
			"payload", truncate(payload, 160))
		if c.OnResult != nil {
			c.OnResult(ConsumeResult{EventID: r.EventID, Accepted: false, Error: fmt.Sprintf("status %d", status)})
		}
		return
	}
}

func (c *Consumer) invalidateToken() {
	c.mu.Lock()
	c.token = ""
	c.mu.Unlock()
}

func (c *Consumer) ensureToken() (string, error) {
	c.mu.Lock()
	if c.token != "" {
		tok := c.token
		c.mu.Unlock()
		return tok, nil
	}
	c.mu.Unlock()
	req, err := http.NewRequest(http.MethodPost,
		strings.TrimRight(c.Addr, "/")+"/v2/account/authenticate/device?create=true",
		bytes.NewReader([]byte(`{"id":"zone-combat-stats"}`)))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(c.ServerKey, "")
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("device auth failed")
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Token == "" {
		return "", errors.New("device auth returned no token")
	}
	c.mu.Lock()
	c.token = out.Token
	c.mu.Unlock()
	return out.Token, nil
}

func (c *Consumer) postRPC(id string, body []byte) (int, string, error) {
	token, err := c.ensureToken()
	if err != nil {
		return 0, "", err
	}
	req, err := http.NewRequest(http.MethodPost,
		strings.TrimRight(c.Addr, "/")+"/v2/rpc/"+id, bytes.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusUnauthorized {
		c.invalidateToken()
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
