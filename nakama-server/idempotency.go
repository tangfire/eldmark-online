package main

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
)

// M7-01 §C: bounded idempotency fingerprints. The legacy key lists keep the
// original duplicate behavior; the fingerprint map distinguishes "same
// request replayed" from "same request_id reused with different parameters"
// (the latter is rejected instead of silently returning a duplicate success).
const requestFingerprintsCap = 512

func requestFingerprint(scope string, parts ...string) string {
	h := sha256.New()
	h.Write([]byte(scope))
	h.Write([]byte{0})
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s|", len(p), p)
	}
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:16])
}

func idempotencyList(s *CharacterState, scope string) *[]string {
	switch scope {
	case "inv":
		return &s.InventoryRequests
	case "mer":
		return &s.MerchantRequests
	case "consume":
		return &s.ConsumedEvents
	case "grant":
		return &s.SettledGrants
	}
	return nil
}

func idempotencyCap(scope string) int {
	switch scope {
	case "inv":
		return inventoryRequestsCap
	case "mer":
		return merchantRequestsCap
	case "consume":
		return consumedEventsCap
	case "grant":
		return settledCap
	}
	return 0
}

// checkRequestKey returns found=true for a known key; mismatch=true when the
// stored fingerprint differs. Legacy saves with only the list entry remain
// duplicate-only (their original parameters are not recoverable).
func (s *CharacterState) checkRequestKey(scope, id, fp string) (found, mismatch bool) {
	if id == "" {
		return false, false
	}
	if s.RequestFingerprints != nil {
		if prev, ok := s.RequestFingerprints[scope+":"+id]; ok {
			return true, prev != fp
		}
	}
	if list := idempotencyList(s, scope); list != nil && listHas(*list, id) {
		return true, false
	}
	return false, false
}

func (s *CharacterState) recordRequestKey(scope, id, fp string) {
	if id == "" {
		return
	}
	list := idempotencyList(s, scope)
	limit := idempotencyCap(scope)
	if list == nil || limit <= 0 {
		return
	}
	if s.RequestFingerprints == nil {
		s.RequestFingerprints = map[string]string{}
	}
	s.RequestFingerprints[scope+":"+id] = fp
	if !listHas(*list, id) {
		*list = append(*list, id)
	}
	if len(*list) > limit {
		dropped := (*list)[:len(*list)-limit]
		for _, d := range dropped {
			delete(s.RequestFingerprints, scope+":"+d)
		}
		*list = (*list)[len(*list)-limit:]
	}
	if len(s.RequestFingerprints) > requestFingerprintsCap {
		s.pruneRequestKeys()
	}
}

func (s *CharacterState) pruneRequestKeys() {
	for key := range s.RequestFingerprints {
		idx := strings.IndexByte(key, ':')
		if idx < 0 {
			delete(s.RequestFingerprints, key)
			continue
		}
		scope, id := key[:idx], key[idx+1:]
		list := idempotencyList(s, scope)
		if list == nil || !listHas(*list, id) {
			delete(s.RequestFingerprints, key)
		}
	}
}

func (s *CharacterState) requestKeyConflict(scope, id, fp string) error {
	if _, mismatch := s.checkRequestKey(scope, id, fp); mismatch {
		return ErrIdempotencyConflict
	}
	return nil
}
