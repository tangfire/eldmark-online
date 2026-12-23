package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/heroiclabs/nakama-common/runtime"
)

// M6-4 §J: minimal authoritative merchant (original docs/items.md §13,
// PRG-23; only the design rules exist in the original slice, the vendor
// server is not implemented there — the following parameters are this
// round's minimal subset):
//   - buy price = ItemDef.BaseValue (self-defined values for the four
//     tradable slice items: potion_health 6, potion_stamina 6, cloth_vel 10,
//     cloth_helm 7; starter weapons/royal blade stay 0 and cannot be sold);
//   - sell price = floor(0.2 * BaseValue), at least 1 when BaseValue > 0;
//   - buyback = the last 10 sold stacks, at the recorded selling price;
//   - bound items, equipped items and BaseValue == 0 cannot be sold;
//   - bought goods are unbound and can be sold back;
//   - only ingame gold (CharacterState.Gold) is used, no payment rails;
//   - every mutation is idempotent by request_id and OCC-retried, with an
//     audit entry in the bounded EconomyLog.

const (
	rpcIdMerchantBuy     = "merchant_buy"
	rpcIdMerchantSell    = "merchant_sell"
	rpcIdMerchantBuyback = "merchant_buyback"

	merchantRequestsCap = 64
	buybackEntriesCap   = 10
	economyLogCap       = 64

	ReasonVendorBuy     = "vendor_buy"
	ReasonVendorSell    = "vendor_sell"
	ReasonVendorBuyback = "vendor_buyback"
)

// merchantCatalog lists what each slice merchant sells.
var merchantCatalog = map[string][]string{
	"vado_provisioner": {"potion_health", "potion_stamina"},
	"vado_armorer":     {"cloth_helm", "cloth_vest"},
}

var errDuplicateMerchantRequest = errors.New("duplicate merchant request")

// MerchantBuyPrice is base_value (×1).
func MerchantBuyPrice(defID string) (int64, bool) {
	def, ok := itemDefs[defID]
	if !ok || def.BaseValue <= 0 {
		return 0, false
	}
	return int64(def.BaseValue), true
}

// MerchantSellPrice is floor(0.2 * base_value), at least 1 when positive.
func MerchantSellPrice(defID string) (int64, bool) {
	def, ok := itemDefs[defID]
	if !ok || def.BaseValue <= 0 {
		return 0, false
	}
	p := int64(def.BaseValue) / 5
	if p < 1 {
		p = 1
	}
	return p, true
}

func merchantSells(merchantID, defID string) bool {
	for _, id := range merchantCatalog[merchantID] {
		if id == defID {
			return true
		}
	}
	return false
}

func (s *CharacterState) appendMerchantRequest(id string) {
	if id == "" {
		return
	}
	if seen, _ := s.checkRequestKey("mer", id, ""); seen {
		return
	}
	s.recordRequestKey("mer", id, "")
}

func merchantBuyFingerprint(req merchantBuyRequest) string {
	return requestFingerprint("mer", "buy", req.MerchantID, req.ItemDefID, strconv.Itoa(req.Count))
}

func merchantSellFingerprint(req merchantSellRequest) string {
	return requestFingerprint("mer", "sell", req.MerchantID, strconv.FormatInt(req.ItemUID, 10), strconv.Itoa(req.Count))
}

func merchantBuybackFingerprint(req merchantBuybackRequest) string {
	return requestFingerprint("mer", "buyback", req.MerchantID, strconv.FormatInt(req.BuybackID, 10), strconv.Itoa(req.Count))
}

func (s *CharacterState) appendEconomy(reason, defID string, count int, delta int64, requestID string) {
	s.EconomyLog = append(s.EconomyLog, EconomyEntry{
		Reason: reason, DefID: defID, Count: count, GoldDelta: delta, RequestID: requestID,
	})
	if len(s.EconomyLog) > economyLogCap {
		s.EconomyLog = s.EconomyLog[len(s.EconomyLog)-economyLogCap:]
	}
}

type merchantBuyRequest struct {
	CharacterID string `json:"character_id"`
	UserID      string `json:"user_id"`
	RequestID   string `json:"request_id"`
	MerchantID  string `json:"merchant_id"`
	ItemDefID   string `json:"item_def_id"`
	Count       int    `json:"count"`
	// Price fields are accepted from old/forged clients but never used: the
	// server computes the price from the catalog.
	Price    int64 `json:"price"`
	BuyPrice int64 `json:"buy_price"`
}

type merchantSellRequest struct {
	CharacterID string `json:"character_id"`
	UserID      string `json:"user_id"`
	RequestID   string `json:"request_id"`
	MerchantID  string `json:"merchant_id"`
	ItemUID     int64  `json:"item_uid"`
	Count       int    `json:"count"`
	Price       int64  `json:"price"`
}

type merchantBuybackRequest struct {
	CharacterID string `json:"character_id"`
	UserID      string `json:"user_id"`
	RequestID   string `json:"request_id"`
	MerchantID  string `json:"merchant_id"`
	BuybackID   int64  `json:"buyback_id"`
	Count       int    `json:"count"` // 0 = all remaining units of the entry
	Price       int64  `json:"price"`
}

func merchantResponse(st *CharacterState, action string, duplicate bool, extra map[string]any) (string, error) {
	out := map[string]any{
		"ok": true, "action": action, "duplicate": duplicate,
		"character_id": st.CharacterID, "gold": st.Gold, "level": st.Level,
		"revision": st.Revision, "items": st.Items, "buyback": st.Buyback,
	}
	for k, v := range extra {
		out[k] = v
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return "", errMarshal
	}
	return string(raw), nil
}

func rpcMerchantBuy(io storageIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		userID, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		req := merchantBuyRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		if err := checkPayloadUser(userID, req.UserID); err != nil {
			return "", mapProgressionErr(err)
		}
		if req.CharacterID == "" || req.MerchantID == "" || req.ItemDefID == "" || req.Count < 1 {
			return "", mapProgressionErr(ErrBadRequest)
		}
		if !merchantSells(req.MerchantID, req.ItemDefID) {
			return "", mapProgressionErr(ErrMerchantItem)
		}
		unit, ok := MerchantBuyPrice(req.ItemDefID)
		if !ok {
			return "", mapProgressionErr(ErrMerchantItem)
		}
		total := unit * int64(req.Count)
		fp := merchantBuyFingerprint(req)
		if req.RequestID != "" {
			if cur, found, pErr := peekCharacter(ctx, io, userID, req.CharacterID); pErr == nil && found {
				if seen, mismatch := cur.checkRequestKey("mer", req.RequestID, fp); seen {
					if mismatch {
						return "", mapProgressionErr(ErrIdempotencyConflict)
					}
					return merchantResponse(cur, ReasonVendorBuy, true, map[string]any{"total": total})
				}
			}
		}
		st, err := mutateCharacter(ctx, io, userID, req.CharacterID, false, func(s *CharacterState) error {
			normalizeInventorySlots(s)
			if req.RequestID != "" {
				if seen, mismatch := s.checkRequestKey("mer", req.RequestID, fp); seen {
					if mismatch {
						return ErrIdempotencyConflict
					}
					return errDuplicateMerchantRequest
				}
			}
			if s.Gold < total {
				return ErrInsufficientGold
			}
			if err := s.AddItemsWithBinding(req.ItemDefID, req.Count, false); err != nil {
				return err
			}
			if err := s.AddGold(-total); err != nil {
				return err
			}
			if req.RequestID != "" {
				s.recordRequestKey("mer", req.RequestID, fp)
			}
			s.appendEconomy(ReasonVendorBuy, req.ItemDefID, req.Count, -total, req.RequestID)
			return nil
		})
		if errors.Is(err, ErrIdempotencyConflict) {
			return "", mapProgressionErr(err)
		}
		if errors.Is(err, errDuplicateMerchantRequest) {
			cur, found, pErr := peekCharacter(ctx, io, userID, req.CharacterID)
			if pErr != nil || !found {
				return "", mapProgressionErr(errCharacterNotFound)
			}
			if seen, mismatch := cur.checkRequestKey("mer", req.RequestID, fp); seen && mismatch {
				return "", mapProgressionErr(ErrIdempotencyConflict)
			}
			return merchantResponse(cur, ReasonVendorBuy, true, map[string]any{"total": total})
		}
		if err != nil {
			logger.Debug("merchant_buy rejected: %v", err)
			return "", mapProgressionErr(err)
		}
		logger.Info("merchant_buy char=%s item=%s x%d total=%d gold=%d",
			req.CharacterID, req.ItemDefID, req.Count, total, st.Gold)
		return merchantResponse(st, ReasonVendorBuy, false, map[string]any{
			"item_def_id": req.ItemDefID, "count": req.Count, "unit_price": unit, "total": total,
		})
	}
}

func rpcMerchantSell(io storageIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		userID, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		req := merchantSellRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		if err := checkPayloadUser(userID, req.UserID); err != nil {
			return "", mapProgressionErr(err)
		}
		if req.CharacterID == "" || req.MerchantID == "" || req.ItemUID == 0 || req.Count < 1 {
			return "", mapProgressionErr(ErrBadRequest)
		}
		if _, ok := merchantCatalog[req.MerchantID]; !ok {
			return "", mapProgressionErr(ErrMerchantItem)
		}
		fp := merchantSellFingerprint(req)
		if req.RequestID != "" {
			if cur, found, pErr := peekCharacter(ctx, io, userID, req.CharacterID); pErr == nil && found {
				if seen, mismatch := cur.checkRequestKey("mer", req.RequestID, fp); seen {
					if mismatch {
						return "", mapProgressionErr(ErrIdempotencyConflict)
					}
					return merchantResponse(cur, ReasonVendorSell, true, nil)
				}
			}
		}
		var sold Item
		var unit, total int64
		var buybackID int64
		st, err := mutateCharacter(ctx, io, userID, req.CharacterID, false, func(s *CharacterState) error {
			normalizeInventorySlots(s)
			if req.RequestID != "" {
				if seen, mismatch := s.checkRequestKey("mer", req.RequestID, fp); seen {
					if mismatch {
						return ErrIdempotencyConflict
					}
					return errDuplicateMerchantRequest
				}
			}
			removed, err := s.RemoveFromBagUID(req.ItemUID, req.Count)
			if err != nil {
				return err
			}
			u, _ := MerchantSellPrice(removed.DefID)
			unit = u
			total = u * int64(removed.Count)
			if err := s.AddGold(total); err != nil {
				return err
			}
			s.BuybackSeq++
			buybackID = s.BuybackSeq
			s.Buyback = append(s.Buyback, BuybackEntry{
				ID: buybackID, DefID: removed.DefID, Count: removed.Count, UnitPrice: u,
			})
			if len(s.Buyback) > buybackEntriesCap {
				s.Buyback = s.Buyback[len(s.Buyback)-buybackEntriesCap:]
			}
			if req.RequestID != "" {
				s.recordRequestKey("mer", req.RequestID, fp)
			}
			s.appendEconomy(ReasonVendorSell, removed.DefID, removed.Count, total, req.RequestID)
			sold = removed
			return nil
		})
		if errors.Is(err, ErrIdempotencyConflict) {
			return "", mapProgressionErr(err)
		}
		if errors.Is(err, errDuplicateMerchantRequest) {
			cur, found, pErr := peekCharacter(ctx, io, userID, req.CharacterID)
			if pErr != nil || !found {
				return "", mapProgressionErr(errCharacterNotFound)
			}
			if seen, mismatch := cur.checkRequestKey("mer", req.RequestID, fp); seen && mismatch {
				return "", mapProgressionErr(ErrIdempotencyConflict)
			}
			return merchantResponse(cur, ReasonVendorSell, true, nil)
		}
		if err != nil {
			logger.Debug("merchant_sell rejected: %v", err)
			return "", mapProgressionErr(err)
		}
		logger.Info("merchant_sell char=%s item=%s x%d total=%d gold=%d buyback=%d",
			req.CharacterID, sold.DefID, sold.Count, total, st.Gold, buybackID)
		return merchantResponse(st, ReasonVendorSell, false, map[string]any{
			"item_def_id": sold.DefID, "count": sold.Count, "unit_price": unit,
			"total": total, "buyback_id": buybackID,
		})
	}
}

func rpcMerchantBuyback(io storageIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		userID, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		req := merchantBuybackRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		if err := checkPayloadUser(userID, req.UserID); err != nil {
			return "", mapProgressionErr(err)
		}
		if req.CharacterID == "" || req.MerchantID == "" || req.BuybackID <= 0 || req.Count < 0 {
			return "", mapProgressionErr(ErrBadRequest)
		}
		if _, ok := merchantCatalog[req.MerchantID]; !ok {
			return "", mapProgressionErr(ErrMerchantItem)
		}
		fp := merchantBuybackFingerprint(req)
		if req.RequestID != "" {
			if cur, found, pErr := peekCharacter(ctx, io, userID, req.CharacterID); pErr == nil && found {
				if seen, mismatch := cur.checkRequestKey("mer", req.RequestID, fp); seen {
					if mismatch {
						return "", mapProgressionErr(ErrIdempotencyConflict)
					}
					return merchantResponse(cur, ReasonVendorBuyback, true, nil)
				}
			}
		}
		var bought DefBuyback
		var total int64
		st, err := mutateCharacter(ctx, io, userID, req.CharacterID, false, func(s *CharacterState) error {
			normalizeInventorySlots(s)
			if req.RequestID != "" {
				if seen, mismatch := s.checkRequestKey("mer", req.RequestID, fp); seen {
					if mismatch {
						return ErrIdempotencyConflict
					}
					return errDuplicateMerchantRequest
				}
			}
			idx := -1
			for i := range s.Buyback {
				if s.Buyback[i].ID == req.BuybackID {
					idx = i
					break
				}
			}
			if idx < 0 {
				return ErrBuybackNotFound
			}
			entry := s.Buyback[idx]
			count := req.Count
			if count == 0 {
				count = entry.Count
			}
			if count < 1 || count > entry.Count {
				return ErrBadRequest
			}
			total = entry.UnitPrice * int64(count)
			if s.Gold < total {
				return ErrInsufficientGold
			}
			if err := s.AddItemsWithBinding(entry.DefID, count, false); err != nil {
				return err
			}
			if err := s.AddGold(-total); err != nil {
				return err
			}
			if count >= entry.Count {
				s.Buyback = append(s.Buyback[:idx], s.Buyback[idx+1:]...)
			} else {
				s.Buyback[idx].Count -= count
			}
			if req.RequestID != "" {
				s.recordRequestKey("mer", req.RequestID, fp)
			}
			s.appendEconomy(ReasonVendorBuyback, entry.DefID, count, -total, req.RequestID)
			bought = DefBuyback{DefID: entry.DefID, Count: count, UnitPrice: entry.UnitPrice}
			return nil
		})
		if errors.Is(err, ErrIdempotencyConflict) {
			return "", mapProgressionErr(err)
		}
		if errors.Is(err, errDuplicateMerchantRequest) {
			cur, found, pErr := peekCharacter(ctx, io, userID, req.CharacterID)
			if pErr != nil || !found {
				return "", mapProgressionErr(errCharacterNotFound)
			}
			if seen, mismatch := cur.checkRequestKey("mer", req.RequestID, fp); seen && mismatch {
				return "", mapProgressionErr(ErrIdempotencyConflict)
			}
			return merchantResponse(cur, ReasonVendorBuyback, true, nil)
		}
		if err != nil {
			logger.Debug("merchant_buyback rejected: %v", err)
			return "", mapProgressionErr(err)
		}
		logger.Info("merchant_buyback char=%s item=%s x%d total=%d gold=%d",
			req.CharacterID, bought.DefID, bought.Count, total, st.Gold)
		return merchantResponse(st, ReasonVendorBuyback, false, map[string]any{
			"item_def_id": bought.DefID, "count": bought.Count,
			"unit_price": bought.UnitPrice, "total": total,
		})
	}
}

// DefBuyback is the internal bought-back description.
type DefBuyback struct {
	DefID     string
	Count     int
	UnitPrice int64
}
