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
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

const (
	rpcIdZoneHeartbeat = "zone_heartbeat"
	rpcIdGetZones      = "get_zones"
	rpcIdHandoffSave   = "handoff_save"
)

// RPC error codes (gRPC status):5 NOT_FOUND,6 ALREADY_EXISTS,
//7 PERMISSION_DENIED,8 RESOURCE_EXHAUSTED,9 FAILED_PRECONDITION,
//3 INVALID_ARGUMENT,14 UNAVAILABLE.
var (
	errZoneUnknownRPC     = runtime.NewError(errZoneUnknown.Error(), 5)
	errZoneFullRPC        = runtime.NewError(errZoneFull.Error(), 8)
	errZoneUnavailableRPC = runtime.NewError(errZoneUnavailable.Error(), 14)
	errZoneBadArgRPC      = runtime.NewError(errZoneBadArg.Error(), 3)
	errHandoffBadSaveID   = runtime.NewError("save_id required", 3)
)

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

func rpcZoneHeartbeat(reg *zoneRegistry, ticketKey []byte) nakamaRpcFunc {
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
		return `{"ok":true}`, nil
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
	SaveID           string `json:"save_id"`
	FromZone         string `json:"from_zone"`
	Duplicate        bool   `json:"duplicate"`
	Level            int    `json:"level"`
	XPTotal          int64  `json:"xp_total"`
	Gold             int64  `json:"gold"`
	QuestsActive     int    `json:"quests_active"`
	QuestsCompleted  int    `json:"quests_completed"`
	UpdatedAt        int64  `json:"updated_at"`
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

// applyHandoffSave runs the OCC receipt write: the first occurrence of
// save_id appends to the bounded idempotency list, any replay returns the
// same snapshot flagged duplicate.
func applyHandoffSave(ctx context.Context, io storageIO, userID, characterID, saveID, fromZone string) (handoffSaveResponse, error) {
	if characterID == "" || saveID == "" {
		return handoffSaveResponse{}, errHandoffBadSaveID
	}
	duplicate := false
	st, err := mutateCharacter(ctx, io, userID, characterID, true,
		func(s *CharacterState) error {
			for _, id := range s.HandoffSaves {
				if id == saveID {
					duplicate = true
					return nil
				}
			}
			s.HandoffSaves = append(s.HandoffSaves, saveID)
			if len(s.HandoffSaves) > handoffSaveCap {
				s.HandoffSaves = s.HandoffSaves[len(s.HandoffSaves)-handoffSaveCap:]
			}
			return nil
		})
	if err != nil {
		return handoffSaveResponse{}, err
	}
	return handoffSaveResponse{
		SaveID: saveID, FromZone: fromZone, Duplicate: duplicate,
		Level: st.Level, XPTotal: st.XP, Gold: st.Gold,
		QuestsActive: len(st.Quests.Active), QuestsCompleted: len(st.Quests.Completed),
		UpdatedAt: st.UpdatedAt,
	}, nil
}
