// Copyright 2020 The Nakama Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"strconv"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

const rpcIdJoinZone = "join_zone"

// zoneConfig is the static MVP zone registry (blueprint C3: a static endpoint
// first; dynamic zone registration/heartbeat comes later).
type zoneConfig struct {
	ZoneID    string
	Host      string
	Port      int
	TicketKey []byte
	TTL       time.Duration
	Protocol  uint8
	SimVer    uint32
}

func loadZoneConfig() (zoneConfig, error) {
	cfg := zoneConfig{
		ZoneID:   envOr("ZONE_ID", "vado_gris"),
		Host:     envOr("ZONE_HOST", "127.0.0.1"),
		Port:     envOrInt("ZONE_PORT", 24700),
		Protocol: 2, // ticket claim version: mirrors go-zone auth.ProtocolVersion (v2)
		SimVer:   1,
	}
	key := os.Getenv("ZONE_TICKET_KEY")
	if key == "" {
		return cfg, errZoneKeyMissing
	}
	cfg.TicketKey = []byte(key)
	ttl := envOrInt("ZONE_TICKET_TTL_SECONDS", 30)
	if ttl < 5 {
		ttl = 5
	}
	cfg.TTL = time.Duration(ttl) * time.Second
	return cfg, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envOrInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// ticketClaims mirrors the Go Zone verifier's auth.Claims JSON exactly
// (eldmark-online/go-zone-server/internal/auth). Field order matters for the
// golden-vector compatibility test.
type ticketClaims struct {
	UserID        string `json:"uid"`
	CharacterID   string `json:"cid"`
	CharacterName string `json:"name"`
	ZoneID        string `json:"zone"`
	IssuedAt      int64  `json:"iat"`
	ExpiresAt     int64  `json:"exp"`
	Nonce         string `json:"n"`
	Protocol      uint8  `json:"pv"`
	// M6-2A: server-verified faction and the global character reference
	// — field order must mirror go-zone-server/internal/auth.Claims
	// exactly (the cross-repo golden vector pins it).
	Realm   int    `json:"rl"`
	CharRef string `json:"cr"`
}

// signTicket produces "b64url(claims).b64url(hmac-sha256)" — the exact format
// the Go Zone verifies.
func signTicket(c ticketClaims, key []byte) (string, error) {
	payload, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(body))
	sig := mac.Sum(nil)
	return body + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func randomNonce() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// joinZoneRequest is the RPC payload: the character the player wants to play
// and, for a zone switch, the target zone (empty = let the registry pick the
// least-loaded live zone; with an empty registry the static config wins).
// The user id always comes from the authenticated session, never the payload.
type joinZoneRequest struct {
	CharacterID   string `json:"character_id"`
	CharacterName string `json:"character_name"`
	ZoneID        string `json:"zone_id"`
	// Realm is the creation/completion intent (M6-2A): accepted only
	// when the stored identity is blank; a persisted realm is read,
	// never overwritten.0/absent = no opinion.
	Realm int `json:"realm"`
}

// joinZoneResponse tells the client where and how to join the Go Zone.
type joinZoneResponse struct {
	ZoneID          string `json:"zone_id"`
	Host            string `json:"host"`
	Port            int    `json:"port"`
	Ticket          string `json:"ticket"`
	ProtocolVersion uint8  `json:"protocol_version"`
	SimVersion      uint32 `json:"sim_version"`
	ExpiresAt       int64  `json:"expires_at"`
}

func rpcJoinZone(cfg zoneConfig, reg *zoneRegistry, io storageIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		userID, ok := ctx.Value(runtime.RUNTIME_CTX_USER_ID).(string)
		if !ok || userID == "" {
			return "", errNoUserIdFound
		}

		req := joinZoneRequest{}
		if payload != "" {
			if err := json.Unmarshal([]byte(payload), &req); err != nil {
				return "", errUnmarshal
			}
		}
		if req.ZoneID != "" && !zoneIDPattern.MatchString(req.ZoneID) {
			return "", errZoneBadArgRPC
		}

		// Allocation: the registry wins when it knows usable zones. An empty
		// registry falls back to the static single-zone configuration so
		// single-zone scripts keep working. A non-empty registry with no
		// usable zone (all lost/full) must return UNAVAILABLE instead of
		// signing an empty-zone ticket. An explicit zone_id is strict:
		// unknown/full/unavailable are hard errors.
		zoneID, host, port, protocol := cfg.ZoneID, cfg.Host, cfg.Port, cfg.Protocol
		rec, found, allocErr := reg.Allocate(req.ZoneID)
		if allocErr != nil {
			logger.Debug("join_zone allocation refused zone=%s err=%v", req.ZoneID, allocErr)
			return "", mapZoneErr(allocErr)
		}
		if req.ZoneID != "" && !found && req.ZoneID != cfg.ZoneID {
			// Registry empty: only the statically configured zone can be honoured.
			return "", errZoneUnknownRPC
		}
		if found {
			zoneID, host, port, protocol = rec.ZoneID, rec.Host, rec.Port, rec.Protocol
		} else if req.ZoneID != "" {
			zoneID = req.ZoneID
		}

		// Character identity (M6-2A §1.3): a COMPLETE stored identity is
		// read-only — the ticket signs what the record says, never what the
		// payload claims. Anything missing (first join, legacy blank) goes
		// through the intent path that validates, completes and binds the
		// global charref exactly once; a mismatched payload is an explicit
		// conflict, never an overwrite.
		if req.CharacterID == "" {
			req.CharacterID = "char-1"
		}
		if req.CharacterName == "" {
			req.CharacterName = "Hero"
		}
		st, found, err := peekCharacter(ctx, io, userID, req.CharacterID)
		if err != nil {
			logger.Error("join_zone read: %v", err)
			return "", mapZoneErr(err)
		}
		if found {
			if err := identityConflict(st, req.CharacterName, req.Realm); err != nil {
				logger.Debug("join_zone identity conflict char=%s err=%v", req.CharacterID, err)
				return "", mapZoneErr(err)
			}
			if !identityComplete(st) {
				found = false // fall through to the one-time completion write
			}
		}
		if !found {
			st, err = mutateCharacter(ctx, io, userID, req.CharacterID, true,
				func(s *CharacterState) error {
					return applyIdentityIntent(s, req.CharacterName, req.Realm)
				})
			if err != nil {
				logger.Error("join_zone create: %v", err)
				return "", mapZoneErr(err)
			}
		}
		if st.Realm == 0 {
			return "", mapZoneErr(ErrRealmUnset)
		}
		if st.Name == "" {
			return "", mapZoneErr(ErrNameUnset)
		}

		nonce, err := randomNonce()
		if err != nil {
			logger.Error("join_zone nonce: %v", err)
			return "", errInternalError
		}
		now := time.Now()
		claims := ticketClaims{
			UserID:        userID,
			CharacterID:   req.CharacterID,
			CharacterName: st.Name,
			ZoneID:        zoneID,
			IssuedAt:      now.Unix(),
			ExpiresAt:     now.Add(cfg.TTL).Unix(),
			Nonce:         nonce,
			Protocol:      protocol,
			Realm:         st.Realm,
			CharRef:       st.CharRef,
		}
		ticket, err := signTicket(claims, cfg.TicketKey)
		if err != nil {
			logger.Error("join_zone sign: %v", err)
			return "", errInternalError
		}
		// M6-2B.1 §2.2: the issued ticket RESERVES the character for
		// this zone (the intent). The routing itself only moves when
		// this zone's roster first claims the character — the formal
		// takeover — but the reservation already stops the previous
		// zone's late rosters from stealing the record back.
		markChatCharAuth(st.CharRef, zoneID)

		resp, err := json.Marshal(joinZoneResponse{
			ZoneID:          zoneID,
			Host:            host,
			Port:            port,
			Ticket:          ticket,
			ProtocolVersion: protocol,
			SimVersion:      cfg.SimVer,
			ExpiresAt:       claims.ExpiresAt,
		})
		if err != nil {
			return "", errMarshal
		}
		logger.Info("join_zone issued ticket user=%s char=%s zone=%s:%d exp=%d",
			userID, req.CharacterID, zoneID, port, claims.ExpiresAt)
		return string(resp), nil
	}
}
