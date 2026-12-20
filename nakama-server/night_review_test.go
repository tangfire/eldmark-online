package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partyapp"
	"testing"
	"time"
)

// Reproduce PartyLink.send_response + _rpc, using the actual invitation ID.
func TestNightReviewPrompt(t *testing.T) {
	for _, accept := range []bool{true, false} {
		t.Run(fmt.Sprint(accept), func(t *testing.T) {
			f := newPartyRPCFixture(t)
			inv := mustRPC(t, f, rpcIDPartyInvite, "u-alice", "sock-alice", fmt.Sprintf(`{"actor_ref":%q,"target_ref":%q,"request_id":"invite"}`, f.alice.CharRef, f.bob.CharRef))
			f.drain(t)
			cards := f.rcv.Invites()
			if len(cards) != 1 || cards[0].InviteID != inv.InviteID {
				t.Fatal("no offer")
			}
			req := fmt.Sprintf(`{"actor_ref":%q,"invite_id":%q,"accept":%t,"request_id":"prompt-1"}`, f.bob.CharRef, cards[0].InviteID, accept)
			_, code, msg := f.call(t, rpcIDPartyRespond, "u-bob", "sock-bob", req)
			snap := f.svc.Manager().Snapshot(party.CharRef(f.bob.CharRef))
			if code != 0 || snap.InParty != accept || len(snap.Invites) != 0 {
				t.Fatalf("client payload => code=%d msg=%s inParty=%v remaining=%d", code, msg, snap.InParty, len(snap.Invites))
			}
		})
	}
}

func TestNightReviewSecondOffline(t *testing.T) {
	f := newShareFixture(t)
	b := party.CharRef(f.bob.CharRef)
	hook := newPresenceExpiryHook(f.svc, f.sessions)
	dropChatPresence(string(b))
	hook([]string{string(b)})
	if f.svc.Manager().Snapshot(b).Party.Members[1].Online {
		t.Fatal("first offline failed")
	}
	f.clk.Advance(5 * time.Second)
	seedChatPresence(t, string(b), "z1")
	gen := f.sessions.Bind("u-bob", b, "sock-bob2")
	res, err := f.svc.Reconnect(partyapp.Actor{User: "u-bob", Ref: b, Gen: gen}, "bind:sock-bob2:2")
	if err != nil || res.Code != party.OK || !f.svc.Manager().Snapshot(b).Party.Members[1].Online {
		t.Fatal("reconnect failed")
	}
	f.clk.Advance(5 * time.Second)
	dropChatPresence(string(b))
	hook([]string{string(b)})
	online := f.svc.Manager().Snapshot(b).Party.Members[1].Online
	f.clk.Advance(party.OfflineGrace + time.Second)
	f.svc.Sweep()
	left := f.svc.Manager().Snapshot(b).InParty
	if online || left {
		t.Fatalf("second expiry: online=%t, still seated after grace=%t", online, left)
	}
}

func TestNightReviewFullRosterDeparture(t *testing.T) {
	f := newShareFixture(t)
	b := party.CharRef(f.bob.CharRef)
	prev := chatPresenceExpiredHook
	SetChatPresenceExpiredHook(newPresenceExpiryHook(f.svc, f.sessions))
	t.Cleanup(func() { SetChatPresenceExpiredHook(prev) })
	if !upsertChatPresence("z1", "127.0.0.1:1", []string{f.alice.CharRef}, time.Now().Unix(), 1, 2) || chatPresenceOf(string(b)) != nil {
		t.Fatal("roster update did not remove Bob")
	}
	f.clk.Advance(party.OfflineGrace + time.Minute)
	f.svc.Sweep()
	if s := f.svc.Manager().Snapshot(b); s.InParty {
		t.Fatalf("ref absent from presence, after advancing party clock 6 min still seated, online=%v", s.Party.Members[1].Online)
	}
}

func TestNightReviewOldZoneAfterSwitch(t *testing.T) {
	f := newShareFixture(t)
	b := f.bob.CharRef
	markChatCharAuth(b, "z2")
	now := f.clk.Now()
	if !upsertChatPresence("z2", "127.0.0.1:2", []string{b}, time.Now().Unix(), 1, 1) || chatPresenceOf(b).ZoneID != "z2" {
		t.Fatal("takeover failed")
	}
	tab := newZoneStatusTable()
	tab.Apply("z2", 1, now.Unix(), []StatusSample{{CharRef: b, HealthQ: 201}}, now)
	tab.Apply("z1", 1, now.Unix()-1, []StatusSample{{CharRef: b, HealthQ: 13}}, now.Add(time.Millisecond))
	pid := f.svc.Manager().Snapshot(party.CharRef(b)).Party.ID
	frame, _, _, ok := buildPartyStatus(f.svc, tab, pid, now.Add(time.Millisecond*2))
	if !ok {
		t.Fatal("no frame")
	}
	for _, m := range frame.Members {
		if m.Ref == b {
			if m.Zone != "z2" || m.HealthQ != 201 {
				t.Fatalf("presence=z2 hp=201, frame=%s hp=%d stale=%t", m.Zone, m.HealthQ, m.Stale)
			}
			return
		}
	}
	t.Fatal("missing Bob")
}

func TestNightReviewShareOCC(t *testing.T) {
	f := newShareFixture(t)
	const quest = "ford_captain_felled"
	f.holdQuest(t, "u-alice", "char-alice", quest)
	out, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice", fmt.Sprintf(`{"actor_ref":%q,"quest_id":%q}`, f.alice.CharRef, quest))
	var offer questShareResp
	if code != 0 || json.Unmarshal([]byte(out), &offer) != nil || offer.OfferID == "" {
		t.Fatal("offer failed")
	}
	f.store.writeConflicts = 1
	req := fmt.Sprintf(`{"actor_ref":%q,"offer_id":%q,"accept":true}`, f.bob.CharRef, offer.OfferID)
	_, code = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob", req)
	state, ok, err := peekCharacter(context.Background(), f.store, "u-bob", "char-bob")
	if !ok || err != nil {
		t.Fatal("cannot load character")
	}
	record, _ := f.board.Live(offer.OfferID)
	if code != 0 || !state.Quests.IsActive(quest) || len(record.Responded) != 1 {
		_, retry := f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob", req)
		t.Fatalf("one write conflict: code=%d questActive=%v answered=%d retryCode=%d", code, state.Quests.IsActive(quest), len(record.Responded), retry)
	}
}

// Control for both buttons. Pass the inviter's ref from the received card.
func TestNightControlWithInviter(t *testing.T) {
	for _, accept := range []bool{true, false} {
		t.Run(fmt.Sprint(accept), func(t *testing.T) {
			f := newPartyRPCFixture(t)
			inv := mustRPC(t, f, rpcIDPartyInvite, "u-alice", "sock-alice", fmt.Sprintf(`{"actor_ref":%q,"target_ref":%q,"request_id":"invite"}`, f.alice.CharRef, f.bob.CharRef))
			f.drain(t)
			cards := f.rcv.Invites()
			if len(cards) != 1 || cards[0].InviteID != inv.InviteID {
				t.Fatal("no offer")
			}
			req := fmt.Sprintf(`{"actor_ref":%q,"target_ref":%q,"invite_id":%q,"accept":%t,"request_id":"prompt-1"}`, f.bob.CharRef, cards[0].From, cards[0].InviteID, accept)
			_, code, msg := f.call(t, rpcIDPartyRespond, "u-bob", "sock-bob", req)
			snap := f.svc.Manager().Snapshot(party.CharRef(f.bob.CharRef))
			if code != 0 || snap.InParty != accept || len(snap.Invites) != 0 {
				t.Fatalf("client payload => code=%d msg=%s inParty=%v remaining=%d", code, msg, snap.InParty, len(snap.Invites))
			}
		})
	}
}

func TestNightControlNewZoneOnly(t *testing.T) {
	f := newShareFixture(t)
	b := f.bob.CharRef
	markChatCharAuth(b, "z2")
	now := f.clk.Now()
	if !upsertChatPresence("z2", "127.0.0.1:2", []string{b}, time.Now().Unix(), 1, 1) || chatPresenceOf(b).ZoneID != "z2" {
		t.Fatal("takeover failed")
	}
	tab := newZoneStatusTable()
	tab.Apply("z2", 1, now.Unix(), []StatusSample{{CharRef: b, HealthQ: 201}}, now)
	pid := f.svc.Manager().Snapshot(party.CharRef(b)).Party.ID
	frame, _, _, ok := buildPartyStatus(f.svc, tab, pid, now.Add(time.Millisecond*2))
	if !ok {
		t.Fatal("no frame")
	}
	for _, m := range frame.Members {
		if m.Ref == b {
			if m.Zone != "z2" || m.HealthQ != 201 {
				t.Fatalf("presence=z2 hp=201, frame=%s hp=%d stale=%t", m.Zone, m.HealthQ, m.Stale)
			}
			return
		}
	}
	t.Fatal("missing Bob")
}

func TestNightControlShareNoConflict(t *testing.T) {
	f := newShareFixture(t)
	const quest = "ford_captain_felled"
	f.holdQuest(t, "u-alice", "char-alice", quest)
	out, code := f.callShare(t, rpcIDQuestShareOffer, "u-alice", "sock-alice", fmt.Sprintf(`{"actor_ref":%q,"quest_id":%q}`, f.alice.CharRef, quest))
	var offer questShareResp
	if code != 0 || json.Unmarshal([]byte(out), &offer) != nil || offer.OfferID == "" {
		t.Fatal("offer failed")
	}
	f.store.writeConflicts = 0
	req := fmt.Sprintf(`{"actor_ref":%q,"offer_id":%q,"accept":true}`, f.bob.CharRef, offer.OfferID)
	_, code = f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob", req)
	state, ok, err := peekCharacter(context.Background(), f.store, "u-bob", "char-bob")
	if !ok || err != nil {
		t.Fatal("cannot load character")
	}
	record, _ := f.board.Live(offer.OfferID)
	if code != 0 || !state.Quests.IsActive(quest) || len(record.Responded) != 1 {
		_, retry := f.callShare(t, rpcIDQuestShareRespond, "u-bob", "sock-bob", req)
		t.Fatalf("no write conflict: code=%d questActive=%v answered=%d retryCode=%d", code, state.Quests.IsActive(quest), len(record.Responded), retry)
	}
}
