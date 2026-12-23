// Copyright 2020 The Nakama Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"context"
	"database/sql"
	"github.com/heroiclabs/nakama-common/runtime"
	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partyapp"
	"github.com/heroiclabs/nakama-project-template/internal/partywire"
	"google.golang.org/protobuf/encoding/protojson"
	"strconv"
	"time"
)

var (
	errInternalError  = runtime.NewError("internal server error", 13)             // INTERNAL
	errMarshal        = runtime.NewError("cannot marshal type", 13)               // INTERNAL
	errNoInputAllowed = runtime.NewError("no input allowed", 3)                   // INVALID_ARGUMENT
	errNoUserIdFound  = runtime.NewError("no user ID in context", 3)              // INVALID_ARGUMENT
	errUnmarshal      = runtime.NewError("cannot unmarshal type", 13)             // INTERNAL
	errZoneKeyMissing = runtime.NewError("ZONE_TICKET_KEY is not configured", 13) // INTERNAL
)

const (
	rpcIdRewards   = "rewards"
	rpcIdFindMatch = "find_match"
)

// noinspection GoUnusedExportedFunction
func InitModule(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, initializer runtime.Initializer) error {
	initStart := time.Now()

	marshaler := &protojson.MarshalOptions{
		UseEnumNumbers: true,
	}
	unmarshaler := &protojson.UnmarshalOptions{
		DiscardUnknown: false,
	}

	if err := initializer.RegisterRpc(rpcIdRewards, rpcRewards); err != nil {
		return err
	}

	// Eldmark Online control plane: issues short-lived HMAC tickets that the
	// Go Dedicated Zone verifies (shared ZONE_TICKET_KEY). M6-1 adds the
	// multi-zone registry: zones heartbeat their status/capacity/endpoint,
	// join_zone allocates from it (static config while the registry is empty).
	zoneCfg, err := loadZoneConfig()
	if err != nil {
		return err
	}
	heartbeatTTL := time.Duration(envOrInt("ZONE_HEARTBEAT_SECONDS", zoneHeartbeatDefaultS)) *
		zoneHeartbeatLost * time.Second
	zoneReg := newZoneRegistry(heartbeatTTL)
	// Character identity reads/writes (M6-2A): join_zone resolves the
	// stored character before signing its ticket.
	progIO := &nkStorage{nk: nk}
	if err := initializer.RegisterRpc(rpcIdJoinZone, rpcJoinZone(zoneCfg, zoneReg, progIO)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdZoneHeartbeat, rpcZoneHeartbeat(zoneReg, zoneCfg.TicketKey,
		// late-bound: by the time a beat arrives the party Service
		// exists; nil (ELDMARK_PARTY_RPC=off) must report the feature
		// OFF so the response keeps the pre-party shape (finding1)
		zoneHeartbeatRosters(func() *partyapp.Service { return partyChatService }))); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdGetZones, rpcGetZones(zoneReg)); err != nil {
		return err
	}

	// M5-3 character progression & persistence: profile/equip/claim are
	// client intents; settle_combat is the zone's HMAC-signed reward path
	// (progIO is created above — join_zone shares it, M6-2A).
	// M6-1 pre-switch save barrier (idempotent intent, same OCC store).
	if err := initializer.RegisterRpc(rpcIdHandoffSave, rpcHandoffSave(progIO)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdGetProfile, rpcGetProfile(progIO)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdEquipItem, rpcEquipItem(progIO)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdClaimReward, rpcClaimReward(progIO)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdSettle, rpcSettleCombat(progIO, zoneCfg.TicketKey)); err != nil {
		return err
	}
	// M6-4 §I: inventory operations, unequip and signed zone consumable use.
	if err := initializer.RegisterRpc(rpcIdInventoryOp, rpcInventoryOp(progIO)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdUnequipItem, rpcUnequipItem(progIO)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdZoneConsume, rpcZoneConsumeItem(progIO, zoneCfg.TicketKey)); err != nil {
		return err
	}
	// M7-01 §E: versioned Nakama Storage backend for the Go Zone fortress
	// persistence (system-owned collection eldmark_fortress, OCC version).
	fortressIO := &nkFortressStorage{nk: nk}
	if err := initializer.RegisterRpc(rpcIdFortressStateLoad, rpcFortressStateLoad(fortressIO, zoneCfg.TicketKey)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdFortressStateGet, rpcFortressStateGet(fortressIO, zoneCfg.TicketKey)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdFortressStatePut, rpcFortressStatePut(fortressIO, zoneCfg.TicketKey)); err != nil {
		return err
	}
	// M6-4 §J: authoritative merchant buy/sell/buyback (ingame gold only).
	if err := initializer.RegisterRpc(rpcIdMerchantBuy, rpcMerchantBuy(progIO)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdMerchantSell, rpcMerchantSell(progIO)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdMerchantBuyback, rpcMerchantBuyback(progIO)); err != nil {
		return err
	}
	// M6-4 §E: signed server-to-server authoritative combat snapshot for the
	// Go Zone (level, equipment and derived combat stats).
	if err := initializer.RegisterRpc(rpcIdCombatSnapshot, rpcCombatSnapshot(progIO, zoneCfg.TicketKey)); err != nil {
		return err
	}

	// M5-4 quests: read/accept/claim are client intents; progress_event is
	// the zone's HMAC-signed authoritative advancement.
	if err := initializer.RegisterRpc(rpcIdGetQuests, rpcGetQuests(progIO)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdAcceptQuest, rpcAcceptQuest(progIO)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdClaimQuest, rpcClaimQuest(progIO)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdProgressEvent, rpcProgressEvent(progIO, zoneCfg.TicketKey)); err != nil {
		return err
	}

	// M6-2A §6 friends & blocks: one server-side truth layer, client →
	// Nakama only (the zone tick loop never touches social storage).
	socialGate := newInviteGate()
	if err := initializer.RegisterRpc(rpcIdSocialFind, rpcSocialFind(progIO)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdSocialRequest, rpcSocialRequest(progIO, socialGate)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdSocialAccept, socialRPC(progIO, socialAccept)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdSocialDecline, socialRPC(progIO, socialDecline)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdSocialRemove, socialRPC(progIO, socialRemove)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdSocialList, rpcSocialList(progIO)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdSocialBlock, socialRPC(progIO, socialBlock)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdSocialUnblock, socialRPC(progIO, socialUnblock)); err != nil {
		return err
	}

	// M6-2B realtime chat: zone presence (HMAC, server-to-server), the
	// socket-only bind and the context probe that pins the socket
	// contract (CHAT_MIGRATION §4.1).
	if err := initializer.RegisterRpc(rpcIdChatPresence, rpcChatPresence(zoneCfg.TicketKey)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdChatBind, rpcChatBind(progIO, nk)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdChatProbe, rpcChatProbe(nk)); err != nil {
		return err
	}
	if err := initializer.RegisterRpc(rpcIdChatSend, rpcChatSend(progIO, nk, zoneCfg.TicketKey)); err != nil {
		return err
	}
	startChatPresenceSweeper(ctx)
	startChatRatePruner(ctx)

	// M6-2C-NIGHT-02 K: the party RPC surface + its single expiry
	// driver. Explicit switch: ELDMARK_PARTY_RPC=off leaves the ids
	// unregistered (old clients never called them either way). The
	// Service shares the process-wide session registry with chat_bind,
	// so a takeover there invalidates stale party Actors here.
	if partyRPCEnabled() {
		push := newStreamPush(nk)
		partySvc := partyapp.NewService(
			party.NewManager(party.RealClock{}),
			newLiveDirectory(partySessions, storeDeps(progIO, progIO)),
			push, party.RealClock{})
		for id, fn := range partyRPCHandlers(&partyRPCDeps{
			svc: partySvc, sessions: partySessions, store: progIO, push: push,
		}) {
			if err := initializer.RegisterRpc(id, fn); err != nil {
				return err
			}
		}
		if _, started := startPartyExpiry(ctx, partySvc, time.Second); !started {
			logger.Warn("party expiry ticker already running")
		}
		// the /g party channel routes through the SAME Service (single
		// delivery path: chat_send sends, the party core only routes)
		partyChatService = partySvc
		// the2 Hz cross-zone status loop: pulls the live zones' published
		// samples, merges latest-wins, pushes the staggered frames
		// (M6-2C-NIGHT-02 M)
		// quest share (M6-2C-NIGHT-02 N): one board, offers expire on
		// the SAME sweep lifecycle (cancellations pushed to recipients),
		// accepts land in one OCC character mutation.
		shareBoard := NewQuestShareBoard()
		shareDeps := &questShareDeps{
			svc: partySvc, sessions: partySessions, store: progIO,
			push: push, board: shareBoard,
		}
		for id, fn := range questShareRPCHandlers(shareDeps) {
			if err := initializer.RegisterRpc(id, fn); err != nil {
				return err
			}
		}
		partySvc.AddSweepHook(shareExpiryHook(push, shareBoard))
		// The two session-lifecycle hooks (M6-2C-NIGHT-02 T): a presence
		// record that ages out offlines the seat, and the chat_bind that
		// follows a reconnect restores it. Both were built and tested in
		// J/K but never registered here — without them a disconnect left
		// the seat Active forever and a reconnect never brought it back.
		SetChatPresenceExpiredHook(newPresenceExpiryHook(partySvc, partySessions))
		// ... and its inverse: a roster that (re-)introduces a
		// character restores a seat the gap offlined (brief report
		// gaps and zone switches converge without a chat_bind).
		SetChatPresenceArrivalHook(newPresenceArrivalHook(partySvc, partySessions))
		partyReconnectHook = func(user, ref, sessionID string, gen uint64) {
			// requestID carries the generation: every bind issues a new
			// one, so the idempotency table can never replay a stale
			// answer across an offline→reconnect cycle.
			_, _ = partySvc.Reconnect(partyapp.Actor{User: user,
				Ref: party.CharRef(ref), Gen: gen},
				"bind:"+sessionID+":"+strconv.FormatUint(gen, 10))
		}
		if _, started := startPartyStatusTicker(ctx, partyStatusDeps{
			svc: partySvc, table: newZoneStatusTable(), push: push,
			key: []byte(zoneCfg.TicketKey), every: partywire.StatusInterval,
		}); !started {
			logger.Warn("party status ticker already running")
		}
	}

	if err := initializer.RegisterRpc(rpcIdFindMatch, rpcFindMatch(marshaler, unmarshaler)); err != nil {
		return err
	}

	if err := initializer.RegisterMatch(moduleName, func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule) (runtime.Match, error) {
		return &MatchHandler{
			marshaler:        marshaler,
			unmarshaler:      unmarshaler,
			tfServingAddress: "http://tf:8501/v1/models/ttt:predict",
		}, nil
	}); err != nil {
		return err
	}

	if err := registerSessionEvents(db, nk, initializer); err != nil {
		return err
	}

	logger.Info("Plugin loaded in '%d' msec.", time.Now().Sub(initStart).Milliseconds())
	return nil
}
