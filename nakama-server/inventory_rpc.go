package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/heroiclabs/nakama-common/runtime"
)

// M6-4 §I inventory RPCs:
//   - inventory_op (client intent): MOVE=1, SPLIT=2, DESTROY=3 with
//     expected_uid and optional request_id idempotency;
//   - unequip_item (client intent): equipment -> first free bag slot;
//   - zone_consume_item (HMAC signed by the Go Zone): consumes one unit of a
//     consumable when the zone commits a drink, idempotent by event_id.

const (
	rpcIdInventoryOp = "inventory_op"
	rpcIdUnequipItem = "unequip_item"
	rpcIdZoneConsume = "zone_consume_item"

	InventoryOpMove    = 1
	InventoryOpSplit   = 2
	InventoryOpDestroy = 3
)

var (
	errDuplicateInventoryRequest = errors.New("duplicate inventory request")
	errConsumeDuplicate          = errors.New("consume event already applied")
)

func listHas(list []string, id string) bool {
	for _, k := range list {
		if k == id {
			return true
		}
	}
	return false
}

type inventoryOpRequest struct {
	CharacterID   string `json:"character_id"`
	UserID        string `json:"user_id"`
	RequestID     string `json:"request_id"`
	Op            int    `json:"op"`
	FromContainer int    `json:"from_container"`
	FromSlot      int    `json:"from_slot"`
	ToContainer   int    `json:"to_container"`
	ToSlot        int    `json:"to_slot"`
	Count         int    `json:"count"`
	ExpectedUID   int64  `json:"expected_uid"`
}

func inventoryOpFingerprint(req inventoryOpRequest) string {
	return requestFingerprint("inv", strconv.Itoa(req.Op),
		strconv.Itoa(req.FromContainer), strconv.Itoa(req.FromSlot),
		strconv.Itoa(req.ToContainer), strconv.Itoa(req.ToSlot),
		strconv.Itoa(req.Count), strconv.FormatInt(req.ExpectedUID, 10))
}

func inventoryDuplicateResponse(st *CharacterState, req inventoryOpRequest) (string, error) {
	out, err := json.Marshal(map[string]any{
		"ok": true, "duplicate": true, "op": req.Op,
		"character_id": st.CharacterID, "level": st.Level,
		"revision": st.Revision, "bag_slots": st.BagSlots, "items": st.Items,
	})
	if err != nil {
		return "", errMarshal
	}
	return string(out), nil
}

func rpcInventoryOp(io storageIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		userID, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		req := inventoryOpRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		if err := checkPayloadUser(userID, req.UserID); err != nil {
			return "", mapProgressionErr(err)
		}
		if req.CharacterID == "" || req.Op < InventoryOpMove || req.Op > InventoryOpDestroy {
			return "", mapProgressionErr(ErrBadRequest)
		}
		fp := inventoryOpFingerprint(req)
		// Idempotent duplicate fast path (no write / no revision bump); a
		// reused request_id with different parameters is a conflict.
		if req.RequestID != "" {
			if cur, found, pErr := peekCharacter(ctx, io, userID, req.CharacterID); pErr == nil && found {
				if seen, mismatch := cur.checkRequestKey("inv", req.RequestID, fp); seen {
					if mismatch {
						return "", mapProgressionErr(ErrIdempotencyConflict)
					}
					return inventoryDuplicateResponse(cur, req)
				}
			}
		}
		var newUID int64
		var destroyed int
		st, err := mutateCharacter(ctx, io, userID, req.CharacterID, false, func(s *CharacterState) error {
			normalizeInventorySlots(s)
			if req.RequestID != "" {
				if seen, mismatch := s.checkRequestKey("inv", req.RequestID, fp); seen {
					if mismatch {
						return ErrIdempotencyConflict
					}
					return errDuplicateInventoryRequest
				}
			}
			switch req.Op {
			case InventoryOpMove:
				if req.Count != 0 {
					return ErrBadRequest
				}
				if err := s.MoveItem(req.FromContainer, req.FromSlot, req.ToContainer, req.ToSlot, req.ExpectedUID); err != nil {
					return err
				}
			case InventoryOpSplit:
				uid, err := s.SplitItem(req.FromContainer, req.FromSlot, req.ToContainer, req.ToSlot, req.Count, req.ExpectedUID)
				if err != nil {
					return err
				}
				newUID = uid
			case InventoryOpDestroy:
				n, err := s.DestroyItem(req.FromContainer, req.FromSlot, req.Count, req.ExpectedUID)
				if err != nil {
					return err
				}
				destroyed = n
			default:
				return ErrBadRequest
			}
			if req.RequestID != "" {
				s.recordRequestKey("inv", req.RequestID, fp)
			}
			return nil
		})
		if errors.Is(err, ErrIdempotencyConflict) {
			return "", mapProgressionErr(err)
		}
		if errors.Is(err, errDuplicateInventoryRequest) {
			cur, found, pErr := peekCharacter(ctx, io, userID, req.CharacterID)
			if pErr != nil || !found {
				return "", mapProgressionErr(errCharacterNotFound)
			}
			if seen, mismatch := cur.checkRequestKey("inv", req.RequestID, fp); seen && mismatch {
				return "", mapProgressionErr(ErrIdempotencyConflict)
			}
			return inventoryDuplicateResponse(cur, req)
		}
		if err != nil {
			logger.Debug("inventory_op rejected op=%d: %v", req.Op, err)
			return "", mapProgressionErr(err)
		}
		out, err := json.Marshal(map[string]any{
			"ok": true, "duplicate": false, "op": req.Op,
			"character_id": st.CharacterID, "level": st.Level,
			"revision": st.Revision, "new_uid": newUID, "destroyed": destroyed,
			"bag_slots": st.BagSlots, "items": st.Items,
		})
		if err != nil {
			return "", errMarshal
		}
		return string(out), nil
	}
}

type unequipRequest struct {
	CharacterID string `json:"character_id"`
	ItemUID     int64  `json:"item_uid"`
	UserID      string `json:"user_id"`
}

func rpcUnequipItem(io storageIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		userID, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		req := unequipRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		if err := checkPayloadUser(userID, req.UserID); err != nil {
			return "", mapProgressionErr(err)
		}
		if req.CharacterID == "" || req.ItemUID == 0 {
			return "", mapProgressionErr(ErrBadAmount)
		}
		var bagSlot int
		st, err := mutateCharacter(ctx, io, userID, req.CharacterID, false, func(s *CharacterState) error {
			normalizeInventorySlots(s)
			slot, err := s.Unequip(req.ItemUID)
			if err != nil {
				return err
			}
			bagSlot = slot
			return nil
		})
		if err != nil {
			logger.Debug("unequip_item rejected: %v", err)
			return "", mapProgressionErr(err)
		}
		out, err := json.Marshal(map[string]any{
			"ok": true, "item_uid": req.ItemUID, "container": ContainerBag,
			"slot": bagSlot, "level": st.Level, "revision": st.Revision,
		})
		if err != nil {
			return "", errMarshal
		}
		return string(out), nil
	}
}

// ConsumeItemRequest is the signed server-to-server consumption of one
// consumable unit when the Go Zone commits a drink. Canonical signature:
// "consume|event_id|user_id|character_id|item_def_id|count".
type ConsumeItemRequest struct {
	EventID     string `json:"event_id"`
	UserID      string `json:"user_id"`
	CharacterID string `json:"character_id"`
	ItemDefID   string `json:"item_def_id"`
	Count       int    `json:"count"`
	Sig         string `json:"sig"`
}

func consumeSigInput(r ConsumeItemRequest) string {
	return "consume|" + r.EventID + "|" + r.UserID + "|" + r.CharacterID + "|" +
		r.ItemDefID + "|" + strconv.Itoa(r.Count)
}

// SignConsumeItem returns the base64url HMAC-SHA256 of the request.
func SignConsumeItem(r ConsumeItemRequest, key []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(consumeSigInput(r)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyConsumeItem checks the signature in constant time.
func VerifyConsumeItem(r ConsumeItemRequest, key []byte) bool {
	return hmac.Equal([]byte(SignConsumeItem(r, key)), []byte(r.Sig))
}

func consumeItemFingerprint(req ConsumeItemRequest) string {
	return requestFingerprint("consume", req.UserID, req.CharacterID, req.ItemDefID, strconv.Itoa(req.Count))
}

func rpcZoneConsumeItem(io storageIO, ticketKey []byte) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		req := ConsumeItemRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		if req.EventID == "" || req.UserID == "" || req.CharacterID == "" || req.ItemDefID == "" {
			return "", mapProgressionErr(ErrBadAmount)
		}
		if req.Count == 0 {
			req.Count = 1
		}
		if req.Count != 1 {
			return "", mapProgressionErr(ErrBadRequest)
		}
		if !VerifyConsumeItem(req, ticketKey) {
			logger.Warn("zone_consume_item bad signature event=%s", req.EventID)
			return "", mapProgressionErr(ErrBadSignature)
		}
		def, ok := itemDefs[req.ItemDefID]
		if !ok || def.Category != ItemCategoryConsumable {
			return "", mapProgressionErr(ErrIllegalItem)
		}
		fp := consumeItemFingerprint(req)
		if cur, found, pErr := peekCharacter(ctx, io, req.UserID, req.CharacterID); pErr == nil && found {
			if seen, mismatch := cur.checkRequestKey("consume", req.EventID, fp); seen {
				if mismatch {
					return "", mapProgressionErr(ErrIdempotencyConflict)
				}
				return consumeResponse(cur, req, false, true)
			}
		}
		st, err := mutateCharacter(ctx, io, req.UserID, req.CharacterID, false, func(s *CharacterState) error {
			normalizeInventorySlots(s)
			if seen, mismatch := s.checkRequestKey("consume", req.EventID, fp); seen {
				if mismatch {
					return ErrIdempotencyConflict
				}
				return errConsumeDuplicate
			}
			if _, err := s.RemoveItems(req.ItemDefID, 1, 0); err != nil {
				return err
			}
			s.recordRequestKey("consume", req.EventID, fp)
			return nil
		})
		if errors.Is(err, ErrIdempotencyConflict) {
			return "", mapProgressionErr(err)
		}
		if errors.Is(err, errConsumeDuplicate) {
			cur, found, pErr := peekCharacter(ctx, io, req.UserID, req.CharacterID)
			if pErr != nil || !found {
				return "", mapProgressionErr(errCharacterNotFound)
			}
			if seen, mismatch := cur.checkRequestKey("consume", req.EventID, fp); seen && mismatch {
				return "", mapProgressionErr(ErrIdempotencyConflict)
			}
			return consumeResponse(cur, req, false, true)
		}
		if err != nil {
			logger.Debug("zone_consume_item rejected event=%s: %v", req.EventID, err)
			return "", mapProgressionErr(err)
		}
		logger.Info("zone_consume_item applied event=%s char=%s item=%s remaining=%d",
			req.EventID, req.CharacterID, req.ItemDefID, st.CountItem(req.ItemDefID))
		return consumeResponse(st, req, true, false)
	}
}

func consumeResponse(st *CharacterState, req ConsumeItemRequest, applied, duplicate bool) (string, error) {
	out, err := json.Marshal(map[string]any{
		"applied": applied, "duplicate": duplicate, "event_id": req.EventID,
		"item_def_id": req.ItemDefID, "remaining": st.CountItem(req.ItemDefID),
		"revision": st.Revision, "level": st.Level,
	})
	if err != nil {
		return "", errMarshal
	}
	return string(out), nil
}
