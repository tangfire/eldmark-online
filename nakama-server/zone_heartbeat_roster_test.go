package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"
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
	fn := rpcZoneHeartbeat(reg, key, func(zoneID string) []partyRosterOut {
		if zoneID != "vado_gris_a" {
			return nil
		}
		return []partyRosterOut{
			{PartyID: "3", Leader: "cr_a", Members: []string{"cr_a", "cr_b"}},
		}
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
