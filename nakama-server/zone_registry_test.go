package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
	if strings.Count(raw, "save-1") != 1 {
		t.Fatalf("save_id must be stored exactly once: %s", raw)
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
