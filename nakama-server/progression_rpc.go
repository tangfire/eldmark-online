package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// The four M5-3 RPCs:
//   - get_profile   (client): read or create the character profile;
//   - equip_item    (client intent: equip the bag item uid);
//   - claim_reward  (client intent: daily commission, server-computed XP);
//   - settle_combat (server-to-server from the Go Zone, HMAC signed):
//     the only path that applies combat XP/gold.
//
// Clients never submit level, XP, gold or item outcomes — those are derived
// or validated here (PROGRESSION_MIGRATION.md).

const (
	rpcIdGetProfile  = "get_profile"
	rpcIdEquipItem   = "equip_item"
	rpcIdClaimReward = "claim_reward"
	rpcIdSettle      = "settle_combat"
)

// errSettleDuplicate is internal: the grant id was already applied.
var errSettleDuplicate = settleDuplicateError{}

type settleDuplicateError struct{}

func (settleDuplicateError) Error() string { return "grant already settled" }

// mapProgressionErr converts domain errors into Nakama RPC errors
// (gRPC codes): clients and tests assert on these.
func mapProgressionErr(err error) error {
	switch err {
	case ErrAlreadyClaimed, ErrAlreadyEquipped:
		return runtime.NewError(err.Error(), 6) // ALREADY_EXISTS
	case errCharacterNotFound, ErrItemNotFound:
		return runtime.NewError(err.Error(), 5) // NOT_FOUND
	case ErrForbiddenUser:
		return runtime.NewError(err.Error(), 7) // PERMISSION_DENIED
	case ErrStaleState:
		return runtime.NewError(err.Error(), 9) // FAILED_PRECONDITION
	case ErrVersionConflict:
		return runtime.NewError(err.Error(), 10) // ABORTED: retry
	case ErrBadSignature:
		return runtime.NewError(err.Error(), 16) // UNAUTHENTICATED
	case errNoUserIdFound, ErrBadAmount, ErrIllegalItem, ErrCannotEquip, ErrClaimNotEarned, ErrBadRequest:
		return runtime.NewError(err.Error(), 3) // INVALID_ARGUMENT
	case ErrNoRoom, ErrLocked, ErrStaleItem, ErrInsufficientGold, ErrNotSellable,
		ErrBoundItem, ErrMerchantItem, ErrBuybackNotFound, ErrIdempotencyConflict:
		return runtime.NewError(err.Error(), 9) // FAILED_PRECONDITION (re-read the profile)
	case ErrRealmConflict, ErrNameConflict, ErrRealmUnset, ErrNameUnset:
		// FAILED_PRECONDITION: identity conflicts are explicit (M6-2A §1.3).
		return runtime.NewError(err.Error(), 9)
	case ErrRealmInvalid:
		return runtime.NewError(err.Error(), 3) // INVALID_ARGUMENT: closed realm
	default:
		return runtime.NewError(err.Error(), 13) // INTERNAL
	}
}

// sessionUser extracts the authenticated user id (never from payloads).
func sessionUser(ctx context.Context) (string, error) {
	userID, ok := ctx.Value(runtime.RUNTIME_CTX_USER_ID).(string)
	if !ok || userID == "" {
		return "", errNoUserIdFound
	}
	return userID, nil
}

// checkPayloadUser rejects an explicit user_id that differs from the
// session (the "stolen user id" attempt).
func checkPayloadUser(userID, payloadUserID string) error {
	if payloadUserID != "" && payloadUserID != userID {
		return ErrForbiddenUser
	}
	return nil
}

type getProfileRequest struct {
	CharacterID   string `json:"character_id"`
	CharacterName string `json:"character_name"`
	Realm         int    `json:"realm"`
	UserID        string `json:"user_id"`
}

type profileResponse struct {
	CharacterID string `json:"character_id"`
	Name        string `json:"name"`
	Realm       int    `json:"realm"`
	CharRef     string `json:"char_ref"`
	Level       int    `json:"level"`
	XPTotal     int64  `json:"xp_total"`
	XPToNext    int    `json:"xp_to_next"`
	Gold        int64  `json:"gold"`
	BagSlots    int    `json:"bag_slots"`
	UpdatedAt   int64  `json:"updated_at"`
	Items       []Item `json:"items"`
}

func profileOf(st *CharacterState) profileResponse {
	return profileResponse{
		CharacterID: st.CharacterID, Name: st.Name, Realm: st.Realm,
		CharRef: st.CharRef,
		Level:   st.Level, XPTotal: st.XP, XPToNext: XPToNext(st.Level),
		Gold: st.Gold, BagSlots: st.BagSlots, UpdatedAt: st.UpdatedAt,
		Items: st.Items,
	}
}

func rpcGetProfile(io storageIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		userID, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		req := getProfileRequest{}
		if payload != "" {
			if err := json.Unmarshal([]byte(payload), &req); err != nil {
				return "", errUnmarshal
			}
		}
		if err := checkPayloadUser(userID, req.UserID); err != nil {
			return "", mapProgressionErr(err)
		}
		if req.CharacterID == "" {
			return "", mapProgressionErr(ErrItemNotFound)
		}
		// One OCC loop covers create + the identity intent (M6-2A §1.3):
		// name and realm fill a legacy blank exactly once, a DIFFERENT
		// persisted value is an explicit conflict (never an overwrite),
		// and the global charref binds inside the same commit. Level/XP/
		// gold are never accepted from a payload.
		st, err := mutateCharacter(ctx, io, userID, req.CharacterID, true,
			func(s *CharacterState) error {
				return applyIdentityIntent(s, req.CharacterName, req.Realm)
			})
		if err != nil {
			logger.Error("get_profile: %v", err)
			return "", mapProgressionErr(err)
		}
		out, err := json.Marshal(profileOf(st))
		if err != nil {
			return "", errMarshal
		}
		return string(out), nil
	}
}

type equipRequest struct {
	CharacterID string `json:"character_id"`
	ItemUID     int64  `json:"item_uid"`
	UserID      string `json:"user_id"`
}

func rpcEquipItem(io storageIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		userID, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		req := equipRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		if err := checkPayloadUser(userID, req.UserID); err != nil {
			return "", mapProgressionErr(err)
		}
		if req.CharacterID == "" || req.ItemUID == 0 {
			return "", mapProgressionErr(ErrBadAmount)
		}
		st, err := mutateCharacter(ctx, io, userID, req.CharacterID, false,
			func(s *CharacterState) error { return s.Equip(req.ItemUID) })
		if err != nil {
			logger.Debug("equip_item rejected: %v", err)
			return "", mapProgressionErr(err)
		}
		out, err := json.Marshal(map[string]any{
			"ok": true, "item_uid": req.ItemUID,
			"container": ContainerEquipment, "level": st.Level,
		})
		if err != nil {
			return "", errMarshal
		}
		return string(out), nil
	}
}

type claimRequest struct {
	CharacterID string `json:"character_id"`
	Kind        string `json:"kind"` // "daily"
	UserID      string `json:"user_id"`
}

func rpcClaimReward(io storageIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		userID, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		req := claimRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		if err := checkPayloadUser(userID, req.UserID); err != nil {
			return "", mapProgressionErr(err)
		}
		if req.CharacterID == "" {
			return "", mapProgressionErr(ErrBadAmount)
		}
		if req.Kind != "daily" {
			return "", mapProgressionErr(ErrClaimNotEarned)
		}
		// The day key is server time (UTC), never client-supplied.
		key := "daily:" + time.Now().UTC().Format("2006-01-02")
		var gained int64
		st, err := mutateCharacter(ctx, io, userID, req.CharacterID, false,
			func(s *CharacterState) error {
				var cErr error
				gained, cErr = s.ClaimReward(key, DailyXP(s.Level))
				return cErr
			})
		if err != nil {
			logger.Debug("claim_reward rejected: %v", err)
			return "", mapProgressionErr(err)
		}
		out, err := json.Marshal(map[string]any{
			"xp_gained": gained, "xp_total": st.XP,
			"level": st.Level, "gold": st.Gold,
		})
		if err != nil {
			return "", errMarshal
		}
		return string(out), nil
	}
}

type settleRequest struct {
	GrantID     string `json:"grant_id"`
	CharacterID string `json:"character_id"`
	UserID      string `json:"user_id"`
	XP          int64  `json:"xp"`
	Gold        int64  `json:"gold"`
	Sig         string `json:"sig"`
}

func rpcSettleCombat(io storageIO, ticketKey []byte) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		req := settleRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		grant := SettleGrant{
			GrantID: req.GrantID, CharacterID: req.CharacterID,
			UserID: req.UserID, XP: req.XP, Gold: req.Gold, Sig: req.Sig,
		}
		if grant.GrantID == "" || grant.CharacterID == "" || grant.UserID == "" {
			logger.Error("settle_combat malformed grant: id=%q char=%q user=%q xp=%d gold=%d",
				grant.GrantID, grant.CharacterID, grant.UserID, grant.XP, grant.Gold)
			return "", mapProgressionErr(ErrBadAmount)
		}
		// Trust boundary: only the zone (shared ZONE_TICKET_KEY) may settle.
		if !VerifySettle(grant, ticketKey) {
			logger.Warn("settle_combat bad signature grant=%s", grant.GrantID)
			return "", mapProgressionErr(ErrBadSignature)
		}
		fp := requestFingerprint("grant", grant.CharacterID, grant.UserID,
			strconv.FormatInt(grant.XP, 10), strconv.FormatInt(grant.Gold, 10))
		st, err := mutateCharacter(ctx, io, grant.UserID, grant.CharacterID, false,
			func(s *CharacterState) error {
				found, mismatch := s.checkRequestKey("grant", grant.GrantID, fp)
				if mismatch {
					return ErrIdempotencyConflict
				}
				if found {
					return errSettleDuplicate
				}
				s.recordRequestKey("grant", grant.GrantID, fp)
				if err := s.AddXP(grant.XP); err != nil {
					return err
				}
				return s.AddGold(grant.Gold)
			})
		if errors.Is(err, ErrIdempotencyConflict) {
			return "", mapProgressionErr(err)
		}
		if err == errSettleDuplicate {
			// Idempotent replay: report the totals without writing (and
			// without bumping Revision — peekCharacter is read-only).
			cur, found, rErr := peekCharacter(ctx, io, grant.UserID, grant.CharacterID)
			if rErr != nil {
				return "", mapProgressionErr(rErr)
			}
			if !found {
				return "", mapProgressionErr(errCharacterNotFound)
			}
			out, mErr := json.Marshal(map[string]any{
				"applied": false, "duplicate": true,
				"level": cur.Level, "xp_total": cur.XP, "gold": cur.Gold,
			})
			if mErr != nil {
				return "", errMarshal
			}
			return string(out), nil
		}
		if err != nil {
			logger.Error("settle_combat: grant=%s err=%v", grant.GrantID, err)
			return "", mapProgressionErr(err)
		}
		out, err := json.Marshal(map[string]any{
			"applied": true, "duplicate": false,
			"level": st.Level, "xp_total": st.XP, "gold": st.Gold,
		})
		if err != nil {
			return "", errMarshal
		}
		logger.Info("settle_combat applied grant=%s char=%s xp=+%d gold=+%d level=%d",
			grant.GrantID, grant.CharacterID, grant.XP, grant.Gold, st.Level)
		return string(out), nil
	}
}
