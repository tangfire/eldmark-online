package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// --- registry ---------------------------------------------------------------

func liveRecord(zoneID string, sessions, max int) zoneRecord {
	return zoneRecord{
		ZoneID: zoneID, Host: "127.0.0.1", Port: 24700, Protocol: 1,
		MaxPlayers: max, Sessions: sessions, State: "live",
	}
}

func TestRegistryAllocateExplicitAndLeastLoaded(t *testing.T) {
	reg := newZoneRegistry(6 * time.Second)
	// Empty registry: no error, "not found" so join_zone falls back to static.
	if _, found, err := reg.Allocate(""); err != nil || found {
		t.Fatalf("empty registry: found=%v err=%v", found, err)
	}
	reg.Upsert(liveRecord("vado_gris_a", 3, 32))
	reg.Upsert(liveRecord("vado_gris_b", 1, 32))

	// Explicit request wins.
	rec, found, err := reg.Allocate("vado_gris_b")
	if err != nil || !found || rec.ZoneID != "vado_gris_b" {
		t.Fatalf("explicit: %+v found=%v err=%v", rec, found, err)
	}
	// Unknown zone.
	if _, _, err := reg.Allocate("nope"); !errors.Is(err, errZoneUnknown) {
		t.Fatalf("unknown: %v", err)
	}
	// No request: least-loaded.
	rec, _, err = reg.Allocate("")
	if err != nil || rec.ZoneID != "vado_gris_b" {
		t.Fatalf("least-loaded: %+v err=%v", rec, err)
	}
	// Full explicit zone.
	full := liveRecord("vado_gris_full", 4, 4)
	reg.Upsert(full)
	if _, _, err := reg.Allocate("vado_gris_full"); !errors.Is(err, errZoneFull) {
		t.Fatalf("full: %v", err)
	}
	// All full / lost → unavailable (not fallback).
	reg2 := newZoneRegistry(6 * time.Second)
	reg2.Upsert(zoneRecord{ZoneID: "z", MaxPlayers: 1, Sessions: 1, State: "live"})
	if _, _, err := reg2.Allocate(""); !errors.Is(err, errZoneUnavailable) {
		t.Fatalf("all full: %v", err)
	}
}

func TestRegistryLostAfterThreeMissedHeartbeats(t *testing.T) {
	now := time.Unix(1700000000, 0)
	reg := newZoneRegistry(6 * time.Second)
	reg.now = func() time.Time { return now }
	reg.Upsert(liveRecord("vado_gris_a", 0, 32))

	// Just inside the TTL: still live and allocatable.
	now = now.Add(5 * time.Second)
	rec, found, err := reg.Allocate("vado_gris_a")
	if err != nil || !found || rec.ZoneID != "vado_gris_a" {
		t.Fatalf("within ttl: found=%v err=%v", found, err)
	}
	// Past3× heartbeat (6 s): lost and refused.
	now = now.Add(6 * time.Second)
	if _, _, err := reg.Allocate("vado_gris_a"); !errors.Is(err, errZoneUnavailable) {
		t.Fatalf("stale zone must be unavailable, got %v", err)
	}
	list := reg.List()
	if len(list) != 1 || list[0].State != "lost" {
		t.Fatalf("list status: %+v", list)
	}
	// A fresh heartbeat re-registers it.
	reg.Upsert(liveRecord("vado_gris_a", 0, 32))
	if list := reg.List(); list[0].State != "live" {
		t.Fatalf("after re-register: %+v", list[0])
	}
}

func TestRegistryTieBreaksDeterministically(t *testing.T) {
	reg := newZoneRegistry(6 * time.Second)
	reg.Upsert(liveRecord("vado_gris_b", 1, 32))
	reg.Upsert(liveRecord("vado_gris_a", 1, 32))
	rec, _, err := reg.Allocate("")
	if err != nil || rec.ZoneID != "vado_gris_a" {
		t.Fatalf("tie must pick the lexicographically smaller id: %+v err=%v", rec, err)
	}
}

// --- heartbeat signature (cross-repo golden vector) -------------------------

func TestGoldenHeartbeat(t *testing.T) {
	key := []byte("shared-zone-key-0123456789abcdef")
	h := heartbeatRequest{
		ZoneID: "vado_gris_a", Host: "127.0.0.1", Port: 24700, Protocol: 1,
		MaxPlayers: 32, Sessions: 3, Tick: 12345, State: "live", TS: 1700000000,
	}
	sig := SignHeartbeat(h, key)
	// Pinned in go-zone-server/internal/control/heartbeat_test.go too:
	// any canonical change must break one of the two suites.
	const want = "v0eiMwgEVBKexL0WP7CuwAghXqxdatPQyhrHIvvOvLg"
	if sig != want {
		t.Fatalf("golden heartbeat changed: got %s want %s", sig, want)
	}

	// Round-trip inside the time window.
	h.TS = time.Now().Unix()
	h.Sig = SignHeartbeat(h, key)
	if !VerifyHeartbeat(h, key) {
		t.Fatal("fresh heartbeat must verify")
	}
	// Tamper: sessions changed after signing.
	h.Sessions = 99
	if VerifyHeartbeat(h, key) {
		t.Fatal("tampered heartbeat accepted")
	}
	// Stale timestamp outside the ±60 s window.
	h.Sessions = 3
	h.Sig = SignHeartbeat(h, key)
	h.TS = time.Now().Unix() - 3600
	if VerifyHeartbeat(h, key) {
		t.Fatal("hour-old heartbeat accepted")
	}
	// Wrong key.
	h.TS = time.Now().Unix()
	if VerifyHeartbeat(h, []byte("wrong-key")) {
		t.Fatal("wrong-key heartbeat accepted")
	}
	// Missing endpoint fields.
	bad := h
	bad.Host = ""
	bad.Sig = SignHeartbeat(bad, key)
	if VerifyHeartbeat(bad, key) {
		t.Fatal("heartbeat without host accepted")
	}
}

// --- handoff_save idempotency ----------------------------------------------

func handoffSaveOn(store *fakeStore, user, char, saveID, fromZone string) (handoffSaveResponse, error) {
	return applyHandoffSave(context.Background(), store, user, char, saveID, fromZone)
}

func TestHandoffSaveIdempotentReceipt(t *testing.T) {
	store := newFakeStore()
	// First save creates the profile (create=true) and records the receipt.
	st, err := handoffSaveOn(store, "u1", "c1", "save-1", "vado_gris_a")
	if err != nil {
		t.Fatal(err)
	}
	if st.Duplicate || st.Level != 1 || st.SaveID != "save-1" {
		t.Fatalf("first save: %+v", st)
	}
	// Replay of the same save_id: duplicate receipt, no new entry.
	st2, err := handoffSaveOn(store, "u1", "c1", "save-1", "vado_gris_a")
	if err != nil {
		t.Fatal(err)
	}
	if !st2.Duplicate || st2.Level != st.Level || st2.XPTotal != st.XPTotal {
		t.Fatalf("replay: %+v vs %+v", st2, st)
	}
	raw, _, found, err := store.ReadCharacter(context.Background(), "u1", "c1")
	if err != nil || !found {
		t.Fatalf("read back: %v found=%v", err, found)
	}
	// The id is recorded exactly once in the legacy list and once in the
	// receipt snapshot (never duplicated within either).
	var persisted CharacterState
	if err := json.Unmarshal([]byte(raw), &persisted); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	listed := 0
	for _, id := range persisted.HandoffSaves {
		if id == "save-1" {
			listed++
		}
	}
	receipts := 0
	for _, r := range persisted.HandoffReceipts {
		if r.SaveID == "save-1" {
			receipts++
		}
	}
	if listed != 1 || receipts != 1 {
		t.Fatalf("save_id must be stored exactly once per field: list=%d receipts=%d", listed, receipts)
	}
	// Distinct save ids accumulate (bounded list keeps the newest).
	for i := 0; i < handoffSaveCap+3; i++ {
		if _, err := handoffSaveOn(store, "u1", "c1", fmt.Sprintf("save-x-%d", i), "vado_gris_a"); err != nil {
			t.Fatal(err)
		}
	}
	st3, err := handoffSaveOn(store, "u1", "c1", "save-final", "vado_gris_a")
	if err != nil {
		t.Fatal(err)
	}
	if st3.Duplicate {
		t.Fatal("fresh save_id flagged duplicate")
	}
	raw, _, _, _ = store.ReadCharacter(context.Background(), "u1", "c1")
	if strings.Count(raw, `"handoff_saves"`) != 1 {
		t.Fatal("handoff_saves field missing")
	}
	// The oldest receipts fell off the bounded list.
	if strings.Contains(raw, "save-x-0\"") && !strings.Contains(raw, "save-final") {
		t.Fatalf("bounded list did not rotate: %s", raw)
	}
}

func TestHandoffSaveRejectsMissingIDs(t *testing.T) {
	store := newFakeStore()
	if _, err := handoffSaveOn(store, "u1", "c1", "", "z"); !errors.Is(err, errHandoffBadSaveID) {
		t.Fatalf("missing save_id: %v", err)
	}
	if _, err := handoffSaveOn(store, "u1", "", "s1", "z"); !errors.Is(err, errHandoffBadSaveID) {
		t.Fatalf("missing character: %v", err)
	}
}

// --- M6-1A: immutable receipts ----------------------------------------------

// grantGold applies an async combat reward the way the settle path does —
// outside any handoff call, after the receipt was already captured.
func grantGold(t *testing.T, store *fakeStore, user, char string, amount int64) {
	t.Helper()
	if _, err := mutateCharacter(context.Background(), store, user, char, false,
		func(st *CharacterState) error { return st.AddGold(amount) }); err != nil {
		t.Fatalf("grant gold: %v", err)
	}
}

// readState loads the persisted character without going through a helper
// that might write (the write counter is part of the assertions below).
func readState(t *testing.T, store *fakeStore, user, char string) *CharacterState {
	t.Helper()
	raw, _, found, err := store.ReadCharacter(context.Background(), user, char)
	if err != nil || !found {
		t.Fatalf("read back: err=%v found=%v", err, found)
	}
	st := &CharacterState{}
	if err := json.Unmarshal([]byte(raw), st); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return st
}

// The headline defect: the first save captured gold=0, the character then
// earned 7 gold, and a replay of the same save_id answered gold=7 (current
// state leaking into the "receipt") while writing the character once more.
func TestHandoffSaveReplayReturnsOriginalReceipt(t *testing.T) {
	store := newFakeStore()
	first, err := handoffSaveOn(store, "u1", "c1", "save-A", "vado_gris_a")
	if err != nil {
		t.Fatal(err)
	}
	if first.Duplicate || first.Gold != 0 || first.SaveID != "save-A" {
		t.Fatalf("first receipt: %+v", first)
	}

	// Delayed async reward lands AFTER the save barrier.
	grantGold(t, store, "u1", "c1", 7)
	writesBeforeReplay := store.writes

	rep, err := handoffSaveOn(store, "u1", "c1", "save-A", "vado_gris_a")
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Duplicate {
		t.Fatal("replay must be flagged duplicate")
	}
	// The receipt is immutable: gold stays at the original 0 even though the
	// character now holds 7.
	if rep.Gold != 0 {
		t.Fatalf("replay receipt gold = %d, want the original 0", rep.Gold)
	}
	if rep.Level != first.Level || rep.XPTotal != first.XPTotal ||
		rep.QuestsActive != first.QuestsActive ||
		rep.QuestsCompleted != first.QuestsCompleted ||
		rep.UpdatedAt != first.UpdatedAt || rep.FromZone != first.FromZone {
		t.Fatalf("replay receipt drifted:\nfirst=%+v\nreplay=%+v", first, rep)
	}
	// A replay must not write the character at all.
	if store.writes != writesBeforeReplay {
		t.Fatalf("replay performed an extra write: writes=%d want=%d",
			store.writes, writesBeforeReplay)
	}

	// The current profile is still the latest truth: gold7.
	if st := readState(t, store, "u1", "c1"); st.Gold != 7 {
		t.Fatalf("current profile gold = %d, want 7", st.Gold)
	}

	// A fresh save_id captures the CURRENT state (gold7) and replays it.
	second, err := handoffSaveOn(store, "u1", "c1", "save-B", "vado_gris_a")
	if err != nil || second.Duplicate || second.Gold != 7 {
		t.Fatalf("fresh save: %+v err=%v", second, err)
	}
	repB, err := handoffSaveOn(store, "u1", "c1", "save-B", "vado_gris_a")
	if err != nil || !repB.Duplicate || repB.Gold != 7 ||
		repB.UpdatedAt != second.UpdatedAt {
		t.Fatalf("replay of B: %+v err=%v", repB, err)
	}
	if store.writes != writesBeforeReplay+1 {
		t.Fatalf("replays wrote the character: writes=%d want=%d",
			store.writes, writesBeforeReplay+1)
	}
}

func TestHandoffSaveSameIDOtherZoneRejected(t *testing.T) {
	store := newFakeStore()
	orig, err := handoffSaveOn(store, "u1", "c1", "save-A", "vado_gris_a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := handoffSaveOn(store, "u1", "c1", "save-A", "vado_gris_b"); !errors.Is(err, errHandoffZoneConflict) {
		t.Fatalf("same save_id from another zone must be refused, got %v", err)
	}
	// The refusal changes nothing: the original receipt still replays.
	rep, err := handoffSaveOn(store, "u1", "c1", "save-A", "vado_gris_a")
	if err != nil || !rep.Duplicate || rep.Gold != orig.Gold ||
		rep.UpdatedAt != orig.UpdatedAt {
		t.Fatalf("receipt after conflict: %+v err=%v", rep, err)
	}
}

func TestHandoffSaveConcurrentFirstSubmission(t *testing.T) {
	store := newFakeStore()
	if _, err := handoffSaveOn(store, "u1", "c1", "seed", "vado_gris_a"); err != nil {
		t.Fatal(err)
	}
	const n = 8
	var wg sync.WaitGroup
	res := make([]handoffSaveResponse, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res[i], errs[i] = handoffSaveOn(store, "u1", "c1", "save-race", "vado_gris_a")
		}(i)
	}
	wg.Wait()

	firsts := 0
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("goroutine %d: %v", i, errs[i])
		}
		if !res[i].Duplicate {
			firsts++
		}
		// Every attempt must see the SAME business fields.
		if res[i].SaveID != "save-race" || res[i].Level != res[0].Level ||
			res[i].XPTotal != res[0].XPTotal || res[i].Gold != res[0].Gold ||
			res[i].UpdatedAt != res[0].UpdatedAt {
			t.Fatalf("receipt divergence at %d: %+v vs %+v", i, res[i], res[0])
		}
	}
	if firsts != 1 {
		t.Fatalf("exactly one first save expected, got %d", firsts)
	}
	// seed write + exactly one receipt commit; conflicted attempts and
	// read-only replays never land a second receipt write.
	if store.committed != 2 {
		t.Fatalf("committed writes=%d, want 2 (seed + one receipt)", store.committed)
	}
	st := readState(t, store, "u1", "c1")
	raced := 0
	for _, r := range st.HandoffReceipts {
		if r.SaveID == "save-race" {
			raced++
		}
	}
	if raced != 1 || len(st.HandoffReceipts) != 2 {
		t.Fatalf("save-race receipts=%d (total %d), want 1 (total 2 with seed)",
			raced, len(st.HandoffReceipts))
	}
}

func TestHandoffSaveOCCConflictRetriesCleanly(t *testing.T) {
	store := newFakeStore()
	store.writeConflicts = 1 // first write loses, the retry must re-read
	resp, err := handoffSaveOn(store, "u1", "c1", "save-occ", "vado_gris_a")
	if err != nil {
		t.Fatal(err)
	}
	if resp.Duplicate {
		t.Fatal("conflicted first attempt must commit as a fresh save after retry")
	}
	st := readState(t, store, "u1", "c1")
	listed := 0
	for _, id := range st.HandoffSaves {
		if id == "save-occ" {
			listed++
		}
	}
	if listed != 1 || len(st.HandoffReceipts) != 1 {
		t.Fatalf("save_id must be recorded exactly once: list=%d receipts=%d", listed, len(st.HandoffReceipts))
	}
	r := st.HandoffReceipts[0]
	if r.SaveID != resp.SaveID || r.FromZone != resp.FromZone || r.Level != resp.Level ||
		r.XPTotal != resp.XPTotal || r.Gold != resp.Gold || r.UpdatedAt != resp.UpdatedAt {
		t.Fatalf("stored receipt != response: %+v vs %+v", r, resp)
	}
}

func TestHandoffSaveReceiptSurvivesRestart(t *testing.T) {
	store := newFakeStore()
	first, err := handoffSaveOn(store, "u1", "c1", "save-R", "vado_gris_a")
	if err != nil {
		t.Fatal(err)
	}
	grantGold(t, store, "u1", "c1", 7)
	raw, _, found, err := store.ReadCharacter(context.Background(), "u1", "c1")
	if err != nil || !found {
		t.Fatalf("persist: %v found=%v", err, found)
	}

	// Simulated server restart against the same storage volume: a fresh
	// process only sees the persisted bytes.
	restarted := newFakeStore()
	restarted.chars[recordKey("u1", "c1")] = &fakeRecord{value: raw, version: "999", owner: "u1"}
	rep, err := handoffSaveOn(restarted, "u1", "c1", "save-R", "vado_gris_a")
	if err != nil || !rep.Duplicate {
		t.Fatalf("restart replay: %+v err=%v", rep, err)
	}
	if rep.Gold != first.Gold || rep.Level != first.Level ||
		rep.XPTotal != first.XPTotal || rep.UpdatedAt != first.UpdatedAt {
		t.Fatalf("receipt changed across restart:\nbefore=%+v\nafter=%+v", first, rep)
	}
	if restarted.writes != 0 {
		t.Fatalf("restart replay wrote: %d", restarted.writes)
	}
	// The current profile after restart is still the latest truth (gold7).
	if st := readState(t, restarted, "u1", "c1"); st.Gold != 7 {
		t.Fatalf("post-restart profile gold = %d, want 7", st.Gold)
	}
}

func TestHandoffSaveWindowAndLegacyIDs(t *testing.T) {
	// Legacy character data: handoff_saves entries without receipt snapshots.
	// A replay must fail explicitly — never answer with current state.
	legacy := NewCharacterState("u1", "c1", "", 0)
	legacy.HandoffSaves = []string{"legacy-1"}
	body, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	store := newFakeStore()
	store.chars[recordKey("u1", "c1")] = &fakeRecord{value: string(body), version: "1", owner: "u1"}
	if _, err := handoffSaveOn(store, "u1", "c1", "legacy-1", "vado_gris_a"); !errors.Is(err, errHandoffNoReceipt) {
		t.Fatalf("legacy save_id must be an explicit error, got %v", err)
	}

	// Retention window: handoffSaveCap receipts are kept; an evicted save_id
	// behaves as a fresh save (documented window-out semantics).
	store2 := newFakeStore()
	if _, err := handoffSaveOn(store2, "u1", "c1", "save-old", "vado_gris_a"); err != nil {
		t.Fatal(err)
	}
	grantGold(t, store2, "u1", "c1", 7)
	for i := 0; i < handoffSaveCap; i++ {
		if _, err := handoffSaveOn(store2, "u1", "c1", fmt.Sprintf("save-w-%d", i), "vado_gris_a"); err != nil {
			t.Fatal(err)
		}
	}
	kept, err := handoffSaveOn(store2, "u1", "c1", "save-w-7", "vado_gris_a")
	if err != nil || !kept.Duplicate || kept.Gold != 7 {
		t.Fatalf("in-window replay: %+v err=%v", kept, err)
	}
	evicted, err := handoffSaveOn(store2, "u1", "c1", "save-old", "vado_gris_a")
	if err != nil {
		t.Fatal(err)
	}
	if evicted.Duplicate {
		t.Fatal("evicted save_id must be treated as a fresh save (window-out semantics)")
	}
	if evicted.Gold != 7 {
		t.Fatalf("window-out receipt gold = %d, want current 7", evicted.Gold)
	}
	st := readState(t, store2, "u1", "c1")
	if len(st.HandoffReceipts) != handoffSaveCap {
		t.Fatalf("receipts kept = %d, want the %d-entry window",
			len(st.HandoffReceipts), handoffSaveCap)
	}
}
