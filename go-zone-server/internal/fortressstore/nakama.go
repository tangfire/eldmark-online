package fortressstore

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
)

// M7-01 §E: HTTP client for Nakama's versioned fortress Storage backend
// (nekama-server/fortress_state.go, shared golden testdata/fortress_state_v1.json).
// It implements game.FortressStore and is used by the bounded async writer
// (World.Step never performs HTTP). Every request is signed with
// ZONE_TICKET_KEY and carries a timestamp; conflict handling stays at the
// FortressPersistence layer so a stale zone instance cannot overwrite a newer
// record.

const (
	RpcIDFortressStateLoad = "fortress_state_load"
	RpcIDFortressStateGet  = "fortress_state_get"
	RpcIDFortressStatePut  = "fortress_state_put"
)

type loadRequest struct {
	ZoneID string `json:"zone_id"`
	TS     int64  `json:"ts"`
	Sig    string `json:"sig"`
}

type getRequest struct {
	FortressID string `json:"fortress_id"`
	TS         int64  `json:"ts"`
	Sig        string `json:"sig"`
}

type putRequest struct {
	FortressID      string          `json:"fortress_id"`
	Record          json.RawMessage `json:"record"`
	ExpectedVersion int64           `json:"expected_version"`
	TS              int64           `json:"ts"`
	Sig             string          `json:"sig"`
}

type entryWire struct {
	FortressID string          `json:"fortress_id"`
	Record     json.RawMessage `json:"record"`
	Version    int64           `json:"version"`
}

func FortressRecordHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func hmacBase64(input string, key []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(input))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func fortressLoadSigInput(zoneID string, ts int64) string {
	return "fortress_load|" + zoneID + "|" + strconv.FormatInt(ts, 10)
}

func fortressGetSigInput(fortressID string, ts int64) string {
	return "fortress_get|" + fortressID + "|" + strconv.FormatInt(ts, 10)
}

func fortressPutSigInput(fortressID string, expectedVersion, ts int64, raw []byte) string {
	return "fortress_put|" + fortressID + "|" + strconv.FormatInt(expectedVersion, 10) +
		"|" + strconv.FormatInt(ts, 10) + "|" + FortressRecordHash(raw)
}

func SignFortressLoad(zoneID string, ts int64, key []byte) string {
	return hmacBase64(fortressLoadSigInput(zoneID, ts), key)
}

func SignFortressGet(fortressID string, ts int64, key []byte) string {
	return hmacBase64(fortressGetSigInput(fortressID, ts), key)
}

func SignFortressPut(fortressID string, expectedVersion, ts int64, raw []byte, key []byte) string {
	return hmacBase64(fortressPutSigInput(fortressID, expectedVersion, ts, raw), key)
}

// NakamaStore is the versioned Nakama Storage FortressStore client.
type NakamaStore struct {
	Addr      string
	ServerKey string
	TicketKey []byte
	ZoneID    string
	Log       *slog.Logger
	// Now is injectable in tests (default time.Now().Unix()).
	Now func() int64

	client *http.Client
	mu     sync.Mutex
	token  string
}

var _ game.FortressStore = (*NakamaStore)(nil)

func NewNakamaStore(addr, serverKey string, ticketKey []byte, zoneID string, log *slog.Logger) *NakamaStore {
	if log == nil {
		log = slog.Default()
	}
	return &NakamaStore{
		Addr: addr, ServerKey: serverKey, TicketKey: ticketKey, ZoneID: zoneID, Log: log,
		client: &http.Client{Timeout: 5 * time.Second},
	}
}

func (s *NakamaStore) nowUnix() int64 {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().Unix()
}

func (s *NakamaStore) LoadFortresses() ([]game.FortressRecordEntry, error) {
	ts := s.nowUnix()
	req := loadRequest{ZoneID: s.ZoneID, TS: ts, Sig: SignFortressLoad(s.ZoneID, ts, s.TicketKey)}
	raw, err := s.postRPC(RpcIDFortressStateLoad, req)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Entries []entryWire `json:"entries"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("fortress load response: %w", err)
	}
	out := make([]game.FortressRecordEntry, 0, len(resp.Entries))
	for _, e := range resp.Entries {
		if e.FortressID == "" || len(e.Record) == 0 || e.Version <= 0 {
			return nil, fmt.Errorf("fortress load: invalid entry %q version=%d", e.FortressID, e.Version)
		}
		out = append(out, game.FortressRecordEntry{
			FortressID: e.FortressID,
			Record:     append(json.RawMessage(nil), e.Record...),
			Version:    e.Version,
		})
	}
	return out, nil
}

func (s *NakamaStore) GetFortress(id string) (game.FortressRecordEntry, bool, error) {
	ts := s.nowUnix()
	req := getRequest{FortressID: id, TS: ts, Sig: SignFortressGet(id, ts, s.TicketKey)}
	raw, err := s.postRPC(RpcIDFortressStateGet, req)
	if err != nil {
		return game.FortressRecordEntry{}, false, err
	}
	var resp struct {
		Found bool       `json:"found"`
		Entry *entryWire `json:"entry"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return game.FortressRecordEntry{}, false, fmt.Errorf("fortress get response: %w", err)
	}
	if !resp.Found {
		return game.FortressRecordEntry{}, false, nil
	}
	if resp.Entry == nil || resp.Entry.Version <= 0 {
		return game.FortressRecordEntry{}, false, errors.New("fortress get: missing entry")
	}
	return game.FortressRecordEntry{
		FortressID: resp.Entry.FortressID,
		Record:     append(json.RawMessage(nil), resp.Entry.Record...),
		Version:    resp.Entry.Version,
	}, true, nil
}

func (s *NakamaStore) PutFortress(id string, record game.FortressRecord, expectedVersion int64) (game.FortressRecordEntry, bool, error) {
	rawRecord, err := json.Marshal(record)
	if err != nil {
		return game.FortressRecordEntry{}, false, err
	}
	ts := s.nowUnix()
	req := putRequest{
		FortressID: id, Record: json.RawMessage(rawRecord),
		ExpectedVersion: expectedVersion, TS: ts,
		Sig: SignFortressPut(id, expectedVersion, ts, rawRecord, s.TicketKey),
	}
	raw, err := s.postRPC(RpcIDFortressStatePut, req)
	if err != nil {
		return game.FortressRecordEntry{}, false, err
	}
	var resp struct {
		OK       bool       `json:"ok"`
		Conflict bool       `json:"conflict"`
		Entry    *entryWire `json:"entry"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return game.FortressRecordEntry{}, false, fmt.Errorf("fortress put response: %w", err)
	}
	entry := game.FortressRecordEntry{}
	if resp.Entry != nil {
		entry = game.FortressRecordEntry{
			FortressID: resp.Entry.FortressID,
			Record:     append(json.RawMessage(nil), resp.Entry.Record...),
			Version:    resp.Entry.Version,
		}
	}
	if resp.OK {
		if entry.Version <= 0 || entry.FortressID == "" {
			return game.FortressRecordEntry{}, false, errors.New("fortress put: ok without entry")
		}
		return entry, true, nil
	}
	if !resp.Conflict {
		return game.FortressRecordEntry{}, false, errors.New("fortress put: response neither ok nor conflict")
	}
	return entry, false, nil
}

func (s *NakamaStore) invalidateToken() {
	s.mu.Lock()
	s.token = ""
	s.mu.Unlock()
}

func (s *NakamaStore) ensureToken() (string, error) {
	s.mu.Lock()
	if s.token != "" {
		tok := s.token
		s.mu.Unlock()
		return tok, nil
	}
	s.mu.Unlock()
	req, err := http.NewRequest(http.MethodPost,
		strings.TrimRight(s.Addr, "/")+"/v2/account/authenticate/device?create=true",
		bytes.NewReader([]byte(`{"id":"zone-fortress"}`)))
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
		return "", fmt.Errorf("fortress store auth status %d", resp.StatusCode)
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Token == "" {
		return "", errors.New("fortress store auth returned no token")
	}
	s.mu.Lock()
	s.token = out.Token
	s.mu.Unlock()
	return out.Token, nil
}

func (s *NakamaStore) postRPC(id string, payload any) ([]byte, error) {
	inner, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(string(inner))
	if err != nil {
		return nil, err
	}
	token, err := s.ensureToken()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost,
		strings.TrimRight(s.Addr, "/")+"/v2/rpc/"+id, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode == http.StatusUnauthorized {
		s.invalidateToken()
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fortress rpc %s status %d: %s", id, resp.StatusCode, truncate(string(raw), 160))
	}
	var envelope struct {
		Payload string `json:"payload"`
	}
	result := string(raw)
	if json.Unmarshal(raw, &envelope) == nil && envelope.Payload != "" {
		result = envelope.Payload
	}
	return []byte(result), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
