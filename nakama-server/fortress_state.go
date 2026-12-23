package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// M7-01 §E: versioned Nakama Storage backend for the Go Zone's fortress
// persistence (FortressStore contract). The record lives in collection
// eldmark_fortress, key fortress:<id>, owned by the shared zone service user
// (Nakama runtime Storage uses the RPC caller when UserID is empty; the Go
// NakamaStore authenticates the single service device "zone-fortress"); every write
// is compare-and-swap on the Nakama Storage version, so a stale zone instance
// cannot overwrite a newer record. All RPCs are server-to-server, signed with
// ZONE_TICKET_KEY and a ±300 s timestamp window.
//
// RPCs:
//   - fortress_state_load {zone_id, ts, sig} -> {entries:[{fortress_id,record,version}]}
//   - fortress_state_get  {fortress_id, ts, sig} -> {found, entry}
//   - fortress_state_put  {fortress_id, record, expected_version, ts, sig}
//       -> {ok, conflict, entry}
//
// The Go side lives in go-zone-server/internal/fortressstore; both sides pin
// testdata/fortress_state_v1.json (canonical signature vector).

const (
	rpcIdFortressStateLoad = "fortress_state_load"
	rpcIdFortressStateGet  = "fortress_state_get"
	rpcIdFortressStatePut  = "fortress_state_put"

	collectionFortress   = "eldmark_fortress"
	fortressKeyPrefix    = "fortress:"
	fortressSigWindowSec = 300
)

// fortressNow is injectable in tests (signature freshness).
var fortressNow = time.Now

type fortressEntryWire struct {
	FortressID string          `json:"fortress_id"`
	Record     json.RawMessage `json:"record"`
	Version    int64           `json:"version"`
}

type fortressLoadRequest struct {
	ZoneID string `json:"zone_id"`
	TS     int64  `json:"ts"`
	Sig    string `json:"sig"`
}

type fortressGetRequest struct {
	FortressID string `json:"fortress_id"`
	TS         int64  `json:"ts"`
	Sig        string `json:"sig"`
}

type fortressPutRequest struct {
	FortressID      string          `json:"fortress_id"`
	Record          json.RawMessage `json:"record"`
	ExpectedVersion int64           `json:"expected_version"`
	TS              int64           `json:"ts"`
	Sig             string          `json:"sig"`
}

func fortressRecordHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func fortressLoadSigInput(zoneID string, ts int64) string {
	return "fortress_load|" + zoneID + "|" + strconv.FormatInt(ts, 10)
}

func fortressGetSigInput(fortressID string, ts int64) string {
	return "fortress_get|" + fortressID + "|" + strconv.FormatInt(ts, 10)
}

func fortressPutSigInput(fortressID string, expectedVersion, ts int64, raw []byte) string {
	return "fortress_put|" + fortressID + "|" + strconv.FormatInt(expectedVersion, 10) +
		"|" + strconv.FormatInt(ts, 10) + "|" + fortressRecordHash(raw)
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

func fortressFresh(ts int64) bool {
	d := fortressNow().Unix() - ts
	return d >= -fortressSigWindowSec && d <= fortressSigWindowSec
}

func verifyFortressLoad(r fortressLoadRequest, key []byte) bool {
	if r.ZoneID == "" || !fortressFresh(r.TS) {
		return false
	}
	want := SignFortressLoad(r.ZoneID, r.TS, key)
	return subtle.ConstantTimeCompare([]byte(want), []byte(r.Sig)) == 1
}

func verifyFortressGet(r fortressGetRequest, key []byte) bool {
	if r.FortressID == "" || !fortressFresh(r.TS) {
		return false
	}
	want := SignFortressGet(r.FortressID, r.TS, key)
	return subtle.ConstantTimeCompare([]byte(want), []byte(r.Sig)) == 1
}

func verifyFortressPut(r fortressPutRequest, key []byte) bool {
	if r.FortressID == "" || r.ExpectedVersion < 0 || len(r.Record) == 0 || !fortressFresh(r.TS) {
		return false
	}
	want := SignFortressPut(r.FortressID, r.ExpectedVersion, r.TS, r.Record, key)
	return subtle.ConstantTimeCompare([]byte(want), []byte(r.Sig)) == 1
}

// fortressStorageIO is the versioned backend surface (Nakama Storage in
// production, an in-memory fake in tests).
type fortressStorageIO interface {
	LoadFortresses(ctx context.Context) ([]fortressEntryWire, error)
	GetFortress(ctx context.Context, fortressID string) (fortressEntryWire, bool, error)
	// PutFortress writes when expectedVersion matches; ok=false + current
	// entry on a version conflict (a stale writer never overwrites).
	PutFortress(ctx context.Context, fortressID string, record json.RawMessage, expectedVersion int64) (fortressEntryWire, bool, error)
}

type nkFortressStorage struct {
	nk runtime.NakamaModule
}

func fortressStorageKey(id string) string { return fortressKeyPrefix + id }

func (s *nkFortressStorage) entryFromObject(objKey, value, version string) (fortressEntryWire, error) {
	id := objKey
	if len(id) > len(fortressKeyPrefix) && id[:len(fortressKeyPrefix)] == fortressKeyPrefix {
		id = id[len(fortressKeyPrefix):]
	}
	v, err := strconv.ParseInt(version, 10, 64)
	if err != nil {
		return fortressEntryWire{}, err
	}
	return fortressEntryWire{FortressID: id, Record: json.RawMessage(value), Version: v}, nil
}

func (s *nkFortressStorage) LoadFortresses(ctx context.Context) ([]fortressEntryWire, error) {
	var out []fortressEntryWire
	cursor := ""
	for {
		objs, next, err := s.nk.StorageList(ctx, "", "", collectionFortress, 100, cursor)
		if err != nil {
			return nil, err
		}
		for _, obj := range objs {
			entry, err := s.entryFromObject(obj.GetKey(), obj.GetValue(), obj.GetVersion())
			if err != nil {
				return nil, err
			}
			out = append(out, entry)
		}
		if next == "" {
			break
		}
		cursor = next
	}
	return out, nil
}

func (s *nkFortressStorage) GetFortress(ctx context.Context, fortressID string) (fortressEntryWire, bool, error) {
	objs, err := s.nk.StorageRead(ctx, []*runtime.StorageRead{{
		Collection: collectionFortress,
		Key:        fortressStorageKey(fortressID),
	}})
	if err != nil {
		return fortressEntryWire{}, false, err
	}
	if len(objs) == 0 {
		return fortressEntryWire{}, false, nil
	}
	entry, err := s.entryFromObject(objs[0].GetKey(), objs[0].GetValue(), objs[0].GetVersion())
	if err != nil {
		return fortressEntryWire{}, false, err
	}
	return entry, true, nil
}

func (s *nkFortressStorage) PutFortress(ctx context.Context, fortressID string, record json.RawMessage, expectedVersion int64) (fortressEntryWire, bool, error) {
	cur, found, err := s.GetFortress(ctx, fortressID)
	if err != nil {
		return fortressEntryWire{}, false, err
	}
	if found && cur.Version != expectedVersion {
		return cur, false, nil
	}
	if !found && expectedVersion != 0 {
		return fortressEntryWire{}, false, nil
	}
	version := ""
	if expectedVersion > 0 {
		version = strconv.FormatInt(expectedVersion, 10)
	}
	acks, err := s.nk.StorageWrite(ctx, []*runtime.StorageWrite{{
		Collection:      collectionFortress,
		Key:             fortressStorageKey(fortressID),
		UserID:          "", // system-owned
		Value:           string(record),
		Version:         version,
		PermissionRead:  0,
		PermissionWrite: 0,
	}})
	if err != nil {
		if isVersionConflict(err) {
			latest, latestFound, readErr := s.GetFortress(ctx, fortressID)
			if readErr != nil {
				return fortressEntryWire{}, false, readErr
			}
			if latestFound {
				return latest, false, nil
			}
			return fortressEntryWire{}, false, nil
		}
		return fortressEntryWire{}, false, err
	}
	nextVersion := expectedVersion + 1
	if len(acks) > 0 {
		if v, pErr := strconv.ParseInt(acks[0].GetVersion(), 10, 64); pErr == nil {
			nextVersion = v
		}
	}
	return fortressEntryWire{FortressID: fortressID, Record: record, Version: nextVersion}, true, nil
}

func validFortressRecord(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return false
	}
	return obj != nil
}

func mapFortressErr(err error) error {
	switch {
	case errors.Is(err, ErrBadSignature):
		return runtime.NewError(err.Error(), 16) // UNAUTHENTICATED
	case errors.Is(err, ErrBadAmount):
		return runtime.NewError(err.Error(), 3) // INVALID_ARGUMENT
	default:
		return runtime.NewError(err.Error(), 13)
	}
}

func rpcFortressStateLoad(io fortressStorageIO, key []byte) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		req := fortressLoadRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		if !verifyFortressLoad(req, key) {
			logger.Warn("fortress_state_load bad signature zone=%s", req.ZoneID)
			return "", mapFortressErr(ErrBadSignature)
		}
		entries, err := io.LoadFortresses(ctx)
		if err != nil {
			logger.Error("fortress_state_load: %v", err)
			return "", mapFortressErr(err)
		}
		if entries == nil {
			entries = []fortressEntryWire{}
		}
		out, err := json.Marshal(map[string]any{"entries": entries})
		if err != nil {
			return "", errMarshal
		}
		return string(out), nil
	}
}

func rpcFortressStateGet(io fortressStorageIO, key []byte) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		req := fortressGetRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		if !verifyFortressGet(req, key) {
			logger.Warn("fortress_state_get bad signature fortress=%s", req.FortressID)
			return "", mapFortressErr(ErrBadSignature)
		}
		entry, found, err := io.GetFortress(ctx, req.FortressID)
		if err != nil {
			logger.Error("fortress_state_get: %v", err)
			return "", mapFortressErr(err)
		}
		resp := map[string]any{"found": found}
		if found {
			resp["entry"] = entry
		}
		out, err := json.Marshal(resp)
		if err != nil {
			return "", errMarshal
		}
		return string(out), nil
	}
}

func rpcFortressStatePut(io fortressStorageIO, key []byte) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		req := fortressPutRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		if req.FortressID == "" || req.ExpectedVersion < 0 || !validFortressRecord(req.Record) {
			return "", mapFortressErr(ErrBadAmount)
		}
		if !verifyFortressPut(req, key) {
			logger.Warn("fortress_state_put bad signature fortress=%s", req.FortressID)
			return "", mapFortressErr(ErrBadSignature)
		}
		entry, ok, err := io.PutFortress(ctx, req.FortressID, req.Record, req.ExpectedVersion)
		if err != nil {
			logger.Error("fortress_state_put: %v", err)
			return "", mapFortressErr(err)
		}
		resp := map[string]any{"ok": ok, "conflict": !ok}
		if ok || entry.FortressID != "" {
			resp["entry"] = entry
		}
		out, err := json.Marshal(resp)
		if err != nil {
			return "", errMarshal
		}
		if ok {
			logger.Info("fortress_state_put applied fortress=%s version=%d", req.FortressID, entry.Version)
		} else {
			logger.Info("fortress_state_put conflict fortress=%s expected=%d current=%d",
				req.FortressID, req.ExpectedVersion, entry.Version)
		}
		return string(out), nil
	}
}
