package main

// M6-2A.1 §20 — the read-only audit: reports over-limit, dangling and
// projection drift in EXISTING data without ever repairing it, and
// proves over-limit profiles still read in full and converge only by
// manual removal.

import (
	"context"
	"encoding/json"
	"testing"
)

func TestAuditReportsCleanFixture(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	owner := makeChar(t, ctx, store, "u-a", "char-a", "A", 1)
	fillFriends(t, ctx, store, "u-a", owner.CharRef, 5, "fa")

	report, err := auditCharacterSocial(ctx, store, owner.CharRef)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Clean() {
		t.Fatalf("clean fixture reported findings: %+v", report)
	}
}

func TestAuditReportsOverLimitDanglingAndDriftWithoutRepairing(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	owner := makeChar(t, ctx, store, "u-a", "char-a", "A", 1)
	fillFriends(t, ctx, store, "u-a", owner.CharRef, friendLimit, "fa")

	// --- over-limit: seed a101st accepted friend DIRECTLY (raw writes —
	// the flows correctly refuse to create it; legacy data may hold it).
	extra := makeChar(t, ctx, store, "u-x", "char-x", "Xtra", 1)
	pairRaw, err := jsonBytes(&pairRecord{Req: []string{extra.CharRef}, Accepted: true, Rev: 2})
	if err != nil {
		t.Fatal(err)
	}
	idxRead, _, found, err := store.ReadSocial(ctx, friendIndexKey(owner.CharRef))
	if err != nil || !found {
		t.Fatalf("seed index: found=%v err=%v", found, err)
	}
	idx := &friendIndex{}
	if err := json.Unmarshal([]byte(idxRead), idx); err != nil {
		t.Fatal(err)
	}
	idx.Friends = append(idx.Friends, friendEntry{Ref: extra.CharRef, Name: "Xtra", Realm: 1})
	idxValue, err := jsonBytes(idx)
	if err != nil {
		t.Fatal(err)
	}
	extraIdx := &friendIndex{Friends: []friendEntry{{Ref: owner.CharRef, Name: "A", Realm: 1}}}
	extraIdxValue, err := jsonBytes(extraIdx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteSocialBatch(ctx, []socialWrite{
		{Key: pairKey(owner.CharRef, extra.CharRef), Value: pairRaw, Version: ""},
		{Key: friendIndexKey(owner.CharRef), Value: idxValue, Version: ""},
		{Key: friendIndexKey(extra.CharRef), Value: extraIdxValue, Version: ""},
	}); err != nil {
		t.Fatal(err)
	}

	// --- dangling: an index entry whose pair record never existed.
	ghost := makeChar(t, ctx, store, "u-g", "char-g", "Ghost", 1)
	ghostIdx := &friendIndex{Friends: []friendEntry{{Ref: owner.CharRef, Name: "A", Realm: 1}}}
	ghostValue, err := jsonBytes(ghostIdx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteSocialBatch(ctx, []socialWrite{
		{Key: friendIndexKey(ghost.CharRef), Value: ghostValue, Version: ""},
	}); err != nil {
		t.Fatal(err)
	}
	// (owner's index does NOT list the ghost — the audit walks the ghost's
	// own side below via a second report.)

	// --- drift: a pair both agree on, but one side's back-reference is
	// gone (the classic pre-fix stale projection).
	drift := makeChar(t, ctx, store, "u-d", "char-d", "Drifty", 1)
	driftPair, err := jsonBytes(&pairRecord{Req: []string{owner.CharRef}, Accepted: true, Rev: 2})
	if err != nil {
		t.Fatal(err)
	}
	ownerIdxRead, _, _, err := store.ReadSocial(ctx, friendIndexKey(owner.CharRef))
	if err != nil {
		t.Fatal(err)
	}
	ownerIdx := &friendIndex{}
	if err := json.Unmarshal([]byte(ownerIdxRead), ownerIdx); err != nil {
		t.Fatal(err)
	}
	ownerIdx.Friends = append(ownerIdx.Friends, friendEntry{Ref: drift.CharRef, Name: "Drifty", Realm: 1})
	ownerIdxValue, err := jsonBytes(ownerIdx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteSocialBatch(ctx, []socialWrite{
		{Key: pairKey(owner.CharRef, drift.CharRef), Value: driftPair, Version: ""},
		{Key: friendIndexKey(owner.CharRef), Value: ownerIdxValue, Version: ""},
		// drift's OWN index deliberately never gets the back-reference.
	}); err != nil {
		t.Fatal(err)
	}

	// Snapshot every raw record: the audit must be READ-ONLY.
	keys := []string{
		friendIndexKey(owner.CharRef), friendIndexKey(extra.CharRef),
		friendIndexKey(ghost.CharRef), friendIndexKey(drift.CharRef),
		pairKey(owner.CharRef, extra.CharRef),
		pairKey(owner.CharRef, drift.CharRef),
	}
	before := map[string]string{}
	for _, key := range keys {
		raw, _, _, err := store.ReadSocial(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		before[key] = raw
	}

	report, err := auditCharacterSocial(ctx, store, owner.CharRef)
	if err != nil {
		t.Fatal(err)
	}
	//100 flow-built + the seeded101st + the seeded drift friend =102.
	if report.OverLimitFriends != 2 {
		t.Fatalf("over-limit = %d, want 2 (100 + extra + drift)", report.OverLimitFriends)
	}
	if len(report.DriftedBackrefs) == 0 {
		t.Fatalf("drift not reported: %+v", report)
	}
	driftReport, err := auditCharacterSocial(ctx, store, ghost.CharRef)
	if err != nil {
		t.Fatal(err)
	}
	if len(driftReport.DanglingRelations) == 0 {
		t.Fatalf("dangling not reported: %+v", driftReport)
	}
	if report.Clean() || driftReport.Clean() {
		t.Fatal("dirty reports must not be clean")
	}

	// Nothing was written or repaired.
	for _, key := range keys {
		raw, _, _, err := store.ReadSocial(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if raw != before[key] {
			t.Fatalf("audit mutated %s: %q -> %q", key, before[key], raw)
		}
	}

	// Over-limit profiles READ IN FULL (never truncated to the cap)...
	full, err := socialList(ctx, store, "u-a", owner.CharRef)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Friends) != friendLimit+2 {
		t.Fatalf("list truncated: %d friends, want %d", len(full.Friends), friendLimit+2)
	}
	// ...and converge only by manual removal, ONE step at a time (no
	// auto-pruning anywhere in the write paths).
	if err := socialRemove(ctx, store, "u-a", owner.CharRef, extra.CharRef); err != nil {
		t.Fatalf("remove over-limit friend: %v", err)
	}
	after, err := auditCharacterSocial(ctx, store, owner.CharRef)
	if err != nil {
		t.Fatal(err)
	}
	if after.OverLimitFriends != 1 {
		t.Fatalf("after one removal: over-limit = %d, want 1", after.OverLimitFriends)
	}
	// The drift is still there — the audit never repaired anything.
	if len(after.DriftedBackrefs) == 0 {
		t.Fatalf("drift disappeared without a repair: %+v", after)
	}
	if err := socialRemove(ctx, store, "u-a", owner.CharRef, drift.CharRef); err != nil {
		t.Fatalf("remove drift friend: %v", err)
	}
	final, err := auditCharacterSocial(ctx, store, owner.CharRef)
	if err != nil {
		t.Fatal(err)
	}
	if final.OverLimitFriends != 0 || len(final.DriftedBackrefs) != 0 {
		t.Fatalf("after both removals: %+v", final)
	}
}
