package main

import (
	"context"
	"encoding/json"
	"fmt"
)

// M6-2A.1 §20 — a READ-ONLY health check for pre-existing data. It
// reports (never repairs): friend lists beyond the cap, indexed
// relations whose pair record is missing or in the wrong state
// (dangling), and one-sided projections where the pair and one index
// agree but the other side lost its back-reference (drift). Over-limit
// data is never auto-pruned — it converges only as the player removes
// friends one step at a time — and every profile keeps reading in full.

// socialAuditReport is what auditCharacterSocial finds for ONE
// character's index-driven view.
type socialAuditReport struct {
	Ref               string   `json:"ref"`
	OverLimitFriends  int      `json:"over_limit_friends"` // how many beyond friendLimit (0 = within cap)
	DanglingRelations []string `json:"dangling,omitempty"` // indexed entries whose pair is missing/wrong-state
	DriftedBackrefs   []string `json:"drift,omitempty"`    // the OTHER side's index lost this relation
}

// Clean reports a healthy index (no findings of any kind).
func (r socialAuditReport) Clean() bool {
	return r.OverLimitFriends == 0 && len(r.DanglingRelations) == 0 &&
		len(r.DriftedBackrefs) == 0
}

// auditCharacterSocial walks one character's friend index and cross-
// checks every entry against its pair record and the other side's
// index. Index-driven by design: a relation missing from BOTH indexes
// is unreachable without a key-space scan and is out of scope (documented
// in SOCIAL_MIGRATION §6.2).
func auditCharacterSocial(ctx context.Context, io socialIO, ref string) (socialAuditReport, error) {
	report := socialAuditReport{Ref: ref}
	idx, err := readFriendIndex(ctx, io, ref)
	if err != nil {
		return report, err
	}
	if len(idx.Friends) > friendLimit {
		report.OverLimitFriends = len(idx.Friends) - friendLimit
	}

	checkPair := func(other string, wantAccepted, wantReferenced bool) (found bool, accepted bool, err error) {
		raw, _, ok, err := io.ReadSocial(ctx, pairKey(ref, other))
		if err != nil {
			return false, false, err
		}
		if !ok {
			return false, false, nil
		}
		rec := &pairRecord{}
		if err := json.Unmarshal([]byte(raw), rec); err != nil {
			return false, false, errUnmarshal
		}
		_ = wantAccepted
		_ = wantReferenced
		return true, rec.Accepted, nil
	}

	// Accepted friends: the pair must exist and be accepted, and the
	// other side's index must carry the back-reference.
	seen := map[string]bool{}
	for _, e := range idx.Friends {
		if seen[e.Ref] {
			report.DanglingRelations = append(report.DanglingRelations,
				fmt.Sprintf("duplicate friend entry %s", e.Ref))
			continue
		}
		seen[e.Ref] = true
		found, accepted, err := checkPair(e.Ref, true, true)
		if err != nil {
			return report, err
		}
		if !found {
			report.DanglingRelations = append(report.DanglingRelations,
				fmt.Sprintf("friend %s has no pair record", e.Ref))
			continue
		}
		if !accepted {
			report.DanglingRelations = append(report.DanglingRelations,
				fmt.Sprintf("friend %s: pair not accepted", e.Ref))
			continue
		}
		other, err := readFriendIndex(ctx, io, e.Ref)
		if err != nil {
			return report, err
		}
		if !entriesContain(other.Friends, ref) {
			report.DriftedBackrefs = append(report.DriftedBackrefs,
				fmt.Sprintf("friend %s does not list back", e.Ref))
		}
	}

	// Pending entries: the pair must exist, reference this side and still
	// be pending — an accepted pair with a stale pending entry is drift.
	checkPending := func(other string, outgoing bool) error {
		found, accepted, err := checkPair(other, false, true)
		if err != nil {
			return err
		}
		kind := "incoming"
		if outgoing {
			kind = "outgoing"
		}
		if !found {
			report.DanglingRelations = append(report.DanglingRelations,
				fmt.Sprintf("%s %s has no pair record", kind, other))
			return nil
		}
		if accepted {
			report.DriftedBackrefs = append(report.DriftedBackrefs,
				fmt.Sprintf("%s %s: pair already accepted (stale pending)", kind, other))
		}
		return nil
	}
	for _, e := range idx.Outgoing {
		if err := checkPending(e.Ref, true); err != nil {
			return report, err
		}
	}
	for _, e := range idx.Incoming {
		if err := checkPending(e.Ref, false); err != nil {
			return report, err
		}
	}
	return report, nil
}
