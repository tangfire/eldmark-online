package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-project-template/internal/partyapp"
)

// The heartbeat RESPONSE carries the zone's authoritative party rosters
// (M6-2C-NIGHT-02 N): with the party feature on, the zone receives the
// membership it freezes at kill time; with it off (nil), the response
// keeps the pre-party shape byte for byte.
func TestZoneHeartbeatCarriesPartyRosters(t *testing.T) {
	key := []byte("shared-zone-key-0123456789abcdef")
	reg := newZoneRegistry(time.Minute)
	h := heartbeatRequest{
		ZoneID: "vado_gris_a", Host: "127.0.0.1", Port: 24700, Protocol: 1,
		MaxPlayers: 32, Sessions: 1, Tick: 7, State: "live", TS: time.Now().Unix(),
	}
	h.Sig = SignHeartbeat(h, key)
	body, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}

	// party feature on: the rosters func contributes this zone's parties
	fn := rpcZoneHeartbeat(reg, key, func(zoneID string) ([]partyRosterOut, bool) {
		if zoneID != "vado_gris_a" {
			return nil, true
		}
		return []partyRosterOut{
			{PartyID: "3", Leader: "cr_a", Members: []string{"cr_a", "cr_b"}},
		}, true
	})
	out, err := fn(context.Background(), silentLogger{}, nil, nil, string(body))
	if err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	var resp struct {
		OK           bool             `json:"ok"`
		PartyRosters []partyRosterOut `json:"party_rosters"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("response %q: %v", out, err)
	}
	if !resp.OK || len(resp.PartyRosters) != 1 ||
		resp.PartyRosters[0].PartyID != "3" || len(resp.PartyRosters[0].Members) != 2 {
		t.Fatalf("response = %s", out)
	}

	// party feature off (nil): the OLD shape, no rosters key at all
	fn2 := rpcZoneHeartbeat(reg, key, nil)
	out2, err := fn2(context.Background(), silentLogger{}, nil, nil, string(body))
	if err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out2), &raw); err != nil {
		t.Fatal(err)
	}
	if _, present := raw["party_rosters"]; present {
		t.Fatalf("nil rosters func leaked the key: %s", out2)
	}
	if string(raw["ok"]) != "true" {
		t.Fatalf("old shape broken: %s", out2)
	}
}

// M6-2C-04 D: a successful heartbeat with the party feature ON carries
// the party_rosters field on EVERY beat — an explicit [] when the zone
// currently has no party members. Omitting the field (the old shape)
// leaves the zone reporter frozen on its last non-empty roster forever,
// so dissolved parties stay kill-eligible indefinitely.
func TestZoneHeartbeatAlwaysCarriesRostersField(t *testing.T) {
	key := []byte("shared-zone-key-0123456789abcdef")
	reg := newZoneRegistry(time.Minute)
	h := heartbeatRequest{
		ZoneID: "vado_gris_a", Host: "127.0.0.1", Port: 24700, Protocol: 1,
		MaxPlayers: 32, Sessions: 0, Tick: 8, State: "live", TS: time.Now().Unix(),
	}
	h.Sig = SignHeartbeat(h, key)
	body, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}

	// feature ON, zone currently has NO parties → the key must be there
	// as an explicit empty list (the authoritative clear)
	fn := rpcZoneHeartbeat(reg, key, func(zoneID string) ([]partyRosterOut, bool) {
		return nil, true
	})
	out, err := fn(context.Background(), silentLogger{}, nil, nil, string(body))
	if err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	val, ok := raw["party_rosters"]
	if !ok {
		t.Fatalf("feature-on success must include party_rosters (got %s)", out)
	}
	if string(val) != "[]" {
		t.Fatalf("empty rosters = %s, want the explicit []", val)
	}

	// feature OFF (nil rosters func): the pre-party shape keeps no key
	fn2 := rpcZoneHeartbeat(reg, key, nil)
	out2, err := fn2(context.Background(), silentLogger{}, nil, nil, string(body))
	if err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	var raw2 map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out2), &raw2); err != nil {
		t.Fatal(err)
	}
	if _, present := raw2["party_rosters"]; present {
		t.Fatalf("feature-off response must keep the old shape (got %s)", out2)
	}
}

// M6-2C-05 finding1 (the main.go assembly): the heartbeat's roster
// callback must report the party feature OFF when the service is nil —
// the old closure was non-nil even with ELDMARK_PARTY_RPC=off, so the
// party_rosters key leaked into the pre-party response — and ON (with
// an explicit [] for a zone without parties) once the service exists.
func TestZoneHeartbeatRostersWiring(t *testing.T) {
	resetChatPresence(t)
	key := []byte("shared-zone-key-0123456789abcdef")
	reg := newZoneRegistry(time.Minute)
	h := heartbeatRequest{
		ZoneID: "z1", Host: "127.0.0.1", Port: 24700, Protocol: 1,
		MaxPlayers: 32, Sessions: 0, Tick: 1, State: "live", TS: time.Now().Unix(),
	}
	h.Sig = SignHeartbeat(h, key)
	body, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// feature OFF (nil service): the key must be ABSENT (old shape)
	off := rpcZoneHeartbeat(reg, key, zoneHeartbeatRosters(
		func() *partyapp.Service { return nil }))
	out, err := off(ctx, silentLogger{}, nil, nil, string(body))
	if err != nil {
		t.Fatalf("off heartbeat: %v", err)
	}
	var rawOff map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &rawOff); err != nil {
		t.Fatal(err)
	}
	if _, present := rawOff["party_rosters"]; present {
		t.Fatalf("feature off must keep the pre-party shape (got %s)", out)
	}

	// feature ON, zone has no parties: explicit []
	on := rpcZoneHeartbeat(reg, key, zoneHeartbeatRosters(
		func() *partyapp.Service { return &partyapp.Service{} }))
	out2, err := on(ctx, silentLogger{}, nil, nil, string(body))
	if err != nil {
		t.Fatalf("on heartbeat: %v", err)
	}
	var rawOn map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out2), &rawOn); err != nil {
		t.Fatal(err)
	}
	val, present := rawOn["party_rosters"]
	if !present || string(val) != "[]" {
		t.Fatalf("feature on with no parties = %s, want the explicit []", out2)
	}
}
