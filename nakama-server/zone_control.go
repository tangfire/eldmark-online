package main

// M6-1 control-plane RPCs:
//   - zone_heartbeat (server-to-server, HMAC): zones register/refresh their
//     status, capacity and endpoint; three missed beats mark them lost;
//   - get_zones      (client): read the registry (zone id, endpoint,
//     protocol version, sessions/capacity, status);
//   - handoff_save   (client intent): idempotent pre-switch save barrier —
//     the client submits save_id + from_zone, NEVER state values; the
//     server snapshots its own authoritative state and returns a receipt.
//
// join_zone (zone_rpc.go) allocates from the registry and falls back to
// the static env configuration while the registry is empty.

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"sort"

	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partyapp"
	"github.com/heroiclabs/nakama-project-template/internal/partywire"
)

const (
	rpcIdZoneHeartbeat = "zone_heartbeat"
	rpcIdGetZones      = "get_zones"
	rpcIdHandoffSave   = "handoff_save"
)

// RPC error codes (gRPC status):5 NOT_FOUND,6 ALREADY_EXISTS,
// 7 PERMISSION_DENIED,8 RESOURCE_EXHAUSTED,9 FAILED_PRECONDITION,
// 3 INVALID_ARGUMENT,14 UNAVAILABLE.
var (
	errZoneUnknownRPC     = runtime.NewError(errZoneUnknown.Error(), 5)
	errZoneFullRPC        = runtime.NewError(errZoneFull.Error(), 8)
	errZoneUnavailableRPC = runtime.NewError(errZoneUnavailable.Error(), 14)
	errZoneBadArgRPC      = runtime.NewError(errZoneBadArg.Error(), 3)
	errHandoffBadSaveID   = runtime.NewError("save_id required", 3)
)

// handoff domain errors mapped by mapZoneErr (FAILED_PRECONDITION: the
// request itself is well-formed but conflicts with recorded state).
var (
	// errHandoffZoneConflict: the same save_id replayed with a different
	// source zone — a receipt can only ever describe one origin.
	errHandoffZoneConflict = errors.New("save_id already recorded from another zone")
	// errHandoffNoReceipt: the save_id is known from pre-M6-1A data
	// (handoff_saves without a receipt snapshot); current state must never
	// masquerade as the original receipt.
	errHandoffNoReceipt = errors.New("no receipt snapshot for save_id")
)

// HandoffReceipt is the immutable business snapshot captured the first time
// a save_id is recorded. Replays return it verbatim (duplicate=true) and
// never re-read the character's current values.
type HandoffReceipt struct {
	SaveID          string `json:"save_id"`
	FromZone        string `json:"from_zone"`
	Level           int    `json:"level"`
	XPTotal         int64  `json:"xp_total"`
	Gold            int64  `json:"gold"`
	QuestsActive    int    `json:"quests_active"`
	QuestsCompleted int    `json:"quests_completed"`
	UpdatedAt       int64  `json:"updated_at"`
}

// --- zone_heartbeat --------------------------------------------------------

// heartbeatRequest is the signed payload a zone pushes every beat.
type heartbeatRequest struct {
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

// VerifyHeartbeat checks the HMAC in constant time and a ±60 s clock window
// (heartbeats are frequent, so a captured one is worthless shortly after).
func VerifyHeartbeat(h heartbeatRequest, key []byte) bool {
	if h.ZoneID == "" || h.Host == "" || h.Port <= 0 || h.State == "" {
		return false
	}
	if d := time.Now().Unix() - h.TS; d < -60 || d > 60 {
		return false
	}
	want := SignHeartbeat(h, key)
	return hmac.Equal([]byte(want), []byte(h.Sig))
}

// SignHeartbeat signs the heartbeat (zone side and golden-vector tests use
// the exact same canonical input).
func SignHeartbeat(h heartbeatRequest, key []byte) string {
	return hmacBase64(heartbeatSigInput(h.ZoneID, h.Host, h.Port, int(h.Protocol),
		h.MaxPlayers, h.Sessions, h.Tick, h.State, h.TS), key)
}

// partyRosterOut is one party in the heartbeat RESPONSE: the authoritative
// roster for the zone's characters (M6-2C-NIGHT-02 N — the zone freezes
// this at kill time, so membership/extension checks run against one
// consistent version). Cross-zone members are included in full: the
// extension rule reaches them.
type partyRosterOut struct {
	PartyID string   `json:"party_id"`
	Leader  string   `json:"leader"`
	Members []string `json:"members"`
}

// partyRostersForZone collects the parties of every character currently
// in the given zone (presence table = the zone's live roster). A nil svc
// (party switch off) returns nil: the response keeps its old shape.
func partyRostersForZone(svc *partyapp.Service, zoneID string) []partyRosterOut {
	if svc == nil || zoneID == "" {
		return nil
	}
	refs := zonePresenceRefs(zoneID)
	if len(refs) == 0 {
		return nil
	}
	seen := map[uint64]bool{}
	out := make([]partyRosterOut, 0, 4)
	for _, ref := range refs {
		ps, ok := svc.PartyOf(party.CharRef(ref))
		if !ok || seen[uint64(ps.ID)] {
			continue
		}
		seen[uint64(ps.ID)] = true
		members := make([]string, 0, len(ps.Members))
		for _, m := range ps.Members {
			members = append(members, string(m.CharRef))
		}
		out = append(out, partyRosterOut{
			PartyID: partywire.U64(uint64(ps.ID)),
			Leader:  string(ps.Leader),
			Members: members,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// zonePresenceRefs lists the characters present in one zone (sorted;
// the presence table's own lock only — never held across the party or
// push locks).
func zonePresenceRefs(zoneID string) []string {
	chatPresenceMu.RLock()
	defer chatPresenceMu.RUnlock()
	var out []string
	for ref, rec := range chatPresence {
		if rec.ZoneID == zoneID {
			out = append(out, ref)
		}
	}
	sort.Strings(out)
	return out
}

// rpcZoneHeartbeat: rosters may be nil (party feature off) — the
// response then matches the pre-party shape exactly.
// zoneHeartbeatRosters adapts the LATE-BOUND party service to the
// heartbeat's roster callback: ELDMARK_PARTY_RPC=off leaves the
// service nil → (nil, false) → the pre-party response shape (no
// party_rosters key); on → this zone's rosters, where a nil list means
// "no parties" (the explicit []). Extracted from main.go so the
// assembly itself is testable (M6-2C-05 finding1).
func zoneHeartbeatRosters(svc func() *partyapp.Service) func(string) ([]partyRosterOut, bool) {
	return func(zoneID string) ([]partyRosterOut, bool) {
		s := svc()
		if s == nil {
			return nil, false
		}
		return partyRostersForZone(s, zoneID), true
	}
}

func rpcZoneHeartbeat(reg *zoneRegistry, ticketKey []byte,
	rosters func(zoneID string) ([]partyRosterOut, bool)) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		req := heartbeatRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		// Trust boundary: only a holder of ZONE_TICKET_KEY may register.
		if !VerifyHeartbeat(req, ticketKey) {
			logger.Warn("zone_heartbeat rejected zone=%s", req.ZoneID)
			return "", mapZoneErr(errZoneBadArg)
		}
		reg.Upsert(zoneRecord{
			ZoneID: req.ZoneID, Host: req.Host, Port: req.Port,
			Protocol: req.Protocol, MaxPlayers: req.MaxPlayers,
			Sessions: req.Sessions, Tick: req.Tick, State: req.State,
		})
		logger.Debug("zone_heartbeat zone=%s sessions=%d tick=%d state=%s",
			req.ZoneID, req.Sessions, req.Tick, req.State)
		if rosters == nil {
			return `{"ok":true}`, nil
		}
		out := map[string]any{"ok": true}
		// The field rides EVERY successful beat while the party feature
		// is ON (the callback's second result) — an explicit [] is the
		// authoritative "this zone has no party members right now" the
		// zone reporter replaces its snapshot with (M6-2C-04 D).
		// Omitting it froze the zone on its last non-empty roster
		// forever; the feature-OFF shape (no key at all) is decided by
		// the same callback (M6-2C-05 finding1: main.go's old closure
		// was non-nil even with the service nil, so the key leaked into
		// the pre-party response).
		r, on := rosters(req.ZoneID)
		if on {
			if r == nil {
				r = []partyRosterOut{}
			}
			out["party_rosters"] = r
		}
		body, err := json.Marshal(out)
		if err != nil {
			return "", errMarshal
		}
		return string(body), nil
	}
}

// --- get_zones --------------------------------------------------------------

type zoneInfo struct {
	ZoneID          string `json:"zone_id"`
	Host            string `json:"host"`
	Port            int    `json:"port"`
	ProtocolVersion uint8  `json:"protocol_version"`
	Sessions        int    `json:"sessions"`
	MaxPlayers      int    `json:"max_players"`
	Status          string `json:"status"` // "live" | "draining" | "lost"
}

func rpcGetZones(reg *zoneRegistry) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		if _, err := sessionUser(ctx); err != nil {
			return "", err
		}
		recs := reg.List()
		out := make([]zoneInfo, 0, len(recs))
		for _, rec := range recs {
			out = append(out, zoneInfo{
				ZoneID: rec.ZoneID, Host: rec.Host, Port: rec.Port,
				ProtocolVersion: rec.Protocol, Sessions: rec.Sessions,
				MaxPlayers: rec.MaxPlayers, Status: rec.status(reg.now(), reg.ttl),
			})
		}
		body, err := json.Marshal(map[string]any{"zones": out})
		if err != nil {
			return "", errMarshal
		}
		return string(body), nil
	}
}

// --- handoff_save -----------------------------------------------------------

type handoffSaveRequest struct {
	CharacterID string `json:"character_id"`
	SaveID      string `json:"save_id"`
	FromZone    string `json:"from_zone"`
	UserID      string `json:"user_id"`
}

type handoffSaveResponse struct {
	SaveID          string `json:"save_id"`
	FromZone        string `json:"from_zone"`
	Duplicate       bool   `json:"duplicate"`
	Level           int    `json:"level"`
	XPTotal         int64  `json:"xp_total"`
	Gold            int64  `json:"gold"`
	QuestsActive    int    `json:"quests_active"`
	QuestsCompleted int    `json:"quests_completed"`
	UpdatedAt       int64  `json:"updated_at"`
}

// rpcHandoffSave is the pre-switch save barrier (requirement5): an
// idempotent intent — the same save_id replays the same receipt with
// duplicate=true and writes nothing new. The response is the server's own
// authoritative snapshot so the client can verify the state it reads after
// the switch; no state value ever travels client→server.
func rpcHandoffSave(io storageIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		userID, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		req := handoffSaveRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		if err := checkPayloadUser(userID, req.UserID); err != nil {
			return "", mapZoneErr(err)
		}
		resp, err := applyHandoffSave(ctx, io, userID, req.CharacterID, req.SaveID, req.FromZone)
		if err != nil {
			logger.Debug("handoff_save rejected char=%s err=%v", req.CharacterID, err)
			return "", mapZoneErr(err)
		}
		body, err := json.Marshal(resp)
		if err != nil {
			return "", errMarshal
		}
		logger.Info("handoff_save char=%s save=%s zone=%s dup=%v",
			req.CharacterID, req.SaveID, req.FromZone, resp.Duplicate)
		return string(body), nil
	}
}

// applyHandoffSave runs the receipt write (M6-1A): the first occurrence of
// save_id captures an immutable receipt — save_id, from_zone, level, xp,
// gold, quest counts, updated_at — committed in the SAME storage version as
// the character. Any replay of the same (user, character, save_id, from_zone)
// is a READ-ONLY return of that stored receipt flagged duplicate: it never
// re-reads current values into the answer and never writes the object. A
// replay with a different from_zone is refused (a receipt can only describe
// one origin), and a save_id known only from pre-receipt data (legacy
// handoff_saves entries) is refused rather than answered with current state.
//
// Retention: the newest handoffSaveCap (8) receipts are kept, lockstep with
// the legacy handoff_saves list; a replay whose save_id fell out of that
// window is indistinguishable from a never-seen id and therefore behaves as
// a fresh save (duplicate=false, receipt captured from current state).
//
// OCC: every attempt re-reads and re-derives everything — no flag from a
// failed attempt survives into the next one; a concurrent first submission
// loses the compare-and-swap, re-reads the winner's receipt and replays it.
func applyHandoffSave(ctx context.Context, io storageIO, userID, characterID, saveID, fromZone string) (handoffSaveResponse, error) {
	if userID == "" {
		return handoffSaveResponse{}, errNoUserIdFound
	}
	if characterID == "" || saveID == "" {
		return handoffSaveResponse{}, errHandoffBadSaveID
	}
	var lastErr error
	for attempt := 0; attempt < occAttempts; attempt++ {
		value, version, found, err := io.ReadCharacter(ctx, userID, characterID)
		if err != nil {
			return handoffSaveResponse{}, err
		}
		var st *CharacterState
		if found {
			st = &CharacterState{}
			if err := json.Unmarshal([]byte(value), st); err != nil {
				return handoffSaveResponse{}, errUnmarshal
			}
			if err := st.CheckLoaded(userID); err != nil {
				return handoffSaveResponse{}, err
			}
		} else {
			st = NewCharacterState(userID, characterID, "", 0)
		}

		// 1) A recorded receipt wins: replay it verbatim, read-only.
		if r, ok := findHandoffReceipt(st, saveID); ok {
			if r.FromZone != fromZone {
				return handoffSaveResponse{}, errHandoffZoneConflict
			}
			return receiptResponse(r, true), nil
		}
		// 2) Known only from legacy data: explicit refusal, never current
		// values dressed up as the original receipt.
		for _, id := range st.HandoffSaves {
			if id == saveID {
				return handoffSaveResponse{}, errHandoffNoReceipt
			}
		}

		// 3) First save: capture the receipt from the normalized state and
		// commit id list + receipt atomically with the character.
		st.Normalize()
		r := HandoffReceipt{
			SaveID: saveID, FromZone: fromZone,
			Level: st.Level, XPTotal: st.XP, Gold: st.Gold,
			QuestsActive:    len(st.Quests.Active),
			QuestsCompleted: len(st.Quests.Completed),
			UpdatedAt:       st.UpdatedAt,
		}
		st.HandoffSaves = append(st.HandoffSaves, saveID)
		if len(st.HandoffSaves) > handoffSaveCap {
			st.HandoffSaves = st.HandoffSaves[len(st.HandoffSaves)-handoffSaveCap:]
		}
		st.HandoffReceipts = append(st.HandoffReceipts, r)
		if len(st.HandoffReceipts) > handoffSaveCap {
			st.HandoffReceipts = st.HandoffReceipts[len(st.HandoffReceipts)-handoffSaveCap:]
		}
		body, err := json.Marshal(st)
		if err != nil {
			return handoffSaveResponse{}, errMarshal
		}
		writeErr := io.WriteCharacter(ctx, userID, characterID, string(body), version)
		if writeErr == nil {
			return receiptResponse(r, false), nil
		}
		if !isVersionConflict(writeErr) {
			return handoffSaveResponse{}, writeErr
		}
		// Another writer won: the next attempt re-reads and re-derives — if
		// it recorded our save_id we replay its receipt, otherwise we
		// re-capture from the fresh state.
		lastErr = ErrVersionConflict
	}
	return handoffSaveResponse{}, lastErr
}

// findHandoffReceipt looks the save_id up in the bounded receipt list.
func findHandoffReceipt(st *CharacterState, saveID string) (HandoffReceipt, bool) {
	for i := len(st.HandoffReceipts) - 1; i >= 0; i-- {
		if st.HandoffReceipts[i].SaveID == saveID {
			return st.HandoffReceipts[i], true
		}
	}
	return HandoffReceipt{}, false
}

// receiptResponse projects a stored receipt into the RPC response; the
// business fields are identical between first save and every replay.
func receiptResponse(r HandoffReceipt, duplicate bool) handoffSaveResponse {
	return handoffSaveResponse{
		SaveID: r.SaveID, FromZone: r.FromZone, Duplicate: duplicate,
		Level: r.Level, XPTotal: r.XPTotal, Gold: r.Gold,
		QuestsActive: r.QuestsActive, QuestsCompleted: r.QuestsCompleted,
		UpdatedAt: r.UpdatedAt,
	}
}
