package main

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/heroiclabs/nakama-common/runtime"
)

// The four quest RPCs (QUEST_MIGRATION section2):
//   - get_quests     (client): read active/completed + acceptable quests;
//   - accept_quest   (client intent);
//   - claim_quest    (client intent: server computes the reward);
//   - progress_event (server-to-server, HMAC): authoritative advancement.
//
// The client never sends counters, states or reward values.

const (
	rpcIdGetQuests     = "get_quests"
	rpcIdAcceptQuest   = "accept_quest"
	rpcIdClaimQuest    = "claim_quest"
	rpcIdProgressEvent = "progress_event"
)

// mapQuestErr converts quest errors to Nakama RPC codes.
func mapQuestErr(err error) error {
	switch err {
	case ErrQuestNotFound, ErrQuestNotActive, errCharacterNotFound:
		return runtime.NewError(err.Error(), 5) // NOT_FOUND
	case ErrQuestActive, ErrQuestCompleted:
		return runtime.NewError(err.Error(), 6) // ALREADY_EXISTS
	case ErrQuestPrereq, ErrQuestIncomplete, ErrQuestExpired, ErrStaleState:
		return runtime.NewError(err.Error(), 9) // FAILED_PRECONDITION
	case ErrBadAmount:
		return runtime.NewError(err.Error(), 3) // INVALID_ARGUMENT
	case ErrForbiddenUser:
		return runtime.NewError(err.Error(), 7) // PERMISSION_DENIED
	case ErrVersionConflict:
		return runtime.NewError(err.Error(), 10) // ABORTED: retry
	case ErrBadSignatureQuest, ErrBadSignature:
		return runtime.NewError(err.Error(), 16) // UNAUTHENTICATED
	default:
		return runtime.NewError(err.Error(), 13)
	}
}

type questIDRequest struct {
	CharacterID string `json:"character_id"`
	QuestID     string `json:"quest_id"`
	UserID      string `json:"user_id"`
}

type getQuestsResponse struct {
	Active    []QuestView `json:"active"`
	Completed []QuestView `json:"completed"`
	Available []QuestView `json:"available"`
}

func rpcGetQuests(io storageIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		userID, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		req := questIDRequest{}
		if payload != "" {
			if err := json.Unmarshal([]byte(payload), &req); err != nil {
				return "", errUnmarshal
			}
		}
		if err := checkPayloadUser(userID, req.UserID); err != nil {
			return "", mapQuestErr(err)
		}
		if req.CharacterID == "" {
			return "", mapQuestErr(ErrQuestNotFound)
		}
		// One OCC mutation: the daily roll-over reset persists atomically
		// with the read-modify-write (idempotent).
		st, err := mutateCharacter(ctx, io, userID, req.CharacterID, true,
			func(s *CharacterState) error {
				s.Quests.resetExpiredDaily(nowTick())
				return nil
			})
		if err != nil {
			logger.Error("get_quests: %v", err)
			return "", mapQuestErr(err)
		}
		active, completed, available := st.QuestSnapshot(nowTick())
		out, err := json.Marshal(getQuestsResponse{
			Active: active, Completed: completed, Available: available,
		})
		if err != nil {
			return "", errMarshal
		}
		return string(out), nil
	}
}

func rpcAcceptQuest(io storageIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		userID, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		req := questIDRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		if err := checkPayloadUser(userID, req.UserID); err != nil {
			return "", mapQuestErr(err)
		}
		def, ok := questDef(req.QuestID)
		if !ok || req.CharacterID == "" {
			return "", mapQuestErr(ErrQuestNotFound)
		}
		_, err = mutateCharacter(ctx, io, userID, req.CharacterID, true,
			func(s *CharacterState) error {
				s.Quests.resetExpiredDaily(nowTick())
				return s.Quests.Accept(def, nowTick())
			})
		if err != nil {
			logger.Debug("accept_quest rejected: quest=%s err=%v", req.QuestID, err)
			return "", mapQuestErr(err)
		}
		out, err := json.Marshal(map[string]any{"ok": true, "quest_id": def.ID})
		if err != nil {
			return "", errMarshal
		}
		return string(out), nil
	}
}

func rpcClaimQuest(io storageIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		userID, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		req := questIDRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		if err := checkPayloadUser(userID, req.UserID); err != nil {
			return "", mapQuestErr(err)
		}
		def, ok := questDef(req.QuestID)
		if !ok || req.CharacterID == "" {
			return "", mapQuestErr(ErrQuestNotFound)
		}
		var gainedXP, gainedGold int64
		// ONE mutation: state transition + reward + level recompute are
		// atomic inside the character object (the original's same-
		// transaction turn-in with reward_op).
		st, err := mutateCharacter(ctx, io, userID, req.CharacterID, false,
			func(s *CharacterState) error {
				var cErr error
				gainedXP, gainedGold, cErr = s.Quests.Claim(def, nowTick())
				if cErr != nil {
					return cErr
				}
				if err := s.AddXP(gainedXP); err != nil {
					return err
				}
				return s.AddGold(gainedGold)
			})
		if err != nil {
			logger.Debug("claim_quest rejected: quest=%s err=%v", req.QuestID, err)
			return "", mapQuestErr(err)
		}
		logger.Info("claim_quest quest=%s char=%s xp=+%d gold=+%d",
			def.ID, req.CharacterID, gainedXP, gainedGold)
		out, err := json.Marshal(map[string]any{
			"quest_id": def.ID, "xp_gained": gainedXP, "gold_gained": gainedGold,
			"level": st.Level, "xp_total": st.XP, "gold": st.Gold,
		})
		if err != nil {
			return "", errMarshal
		}
		return string(out), nil
	}
}

type progressEventRequest struct {
	EventID      string         `json:"event_id"`
	Type         string         `json:"type"`
	Target       string         `json:"target"`
	Participants []QuestSubject `json:"participants"`
	Sig          string         `json:"sig"`
}

func rpcProgressEvent(io storageIO, ticketKey []byte) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		req := progressEventRequest{}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
		event := GameplayEvent{
			EventID: req.EventID, Type: req.Type, Target: req.Target,
			Participants: req.Participants, Sig: req.Sig,
		}
		if event.EventID == "" || event.Type == "" || len(event.Participants) == 0 {
			return "", mapQuestErr(ErrBadAmount)
		}
		// Trust boundary: only the zone (shared ZONE_TICKET_KEY) may advance
		// quests; the client has no path to this RPC's intent at all.
		if !VerifyGameplay(event, ticketKey) {
			logger.Warn("progress_event bad signature event=%s", event.EventID)
			return "", mapQuestErr(ErrBadSignatureQuest)
		}
		applied := 0
		duplicates := 0
		var advanced []QuestAdvance
		for _, subject := range event.Participants {
			if subject.UserID == "" || subject.CharacterID == "" {
				return "", mapQuestErr(ErrBadAmount)
			}
			_, err := mutateCharacter(ctx, io, subject.UserID, subject.CharacterID, false,
				func(s *CharacterState) error {
					s.Quests.resetExpiredDaily(nowTick())
					var changes []QuestAdvance
					if !s.Quests.ApplyEvent(event.EventID, event.Type, event.Target,
						nowTick(), &changes) {
						return errSettleDuplicate
					}
					advanced = append(advanced, changes...)
					return nil
				})
			if err == errSettleDuplicate {
				duplicates++
				continue
			}
			if err != nil {
				logger.Error("progress_event: event=%s char=%s err=%v",
					event.EventID, subject.CharacterID, err)
				return "", mapQuestErr(err)
			}
			applied++
		}
		out, err := json.Marshal(map[string]any{
			"applied": applied, "duplicates": duplicates, "advanced": advanced,
		})
		if err != nil {
			return "", errMarshal
		}
		logger.Debug("progress_event %s type=%s applied=%d dup=%d advanced=%d",
			event.EventID, event.Type, applied, duplicates, len(advanced))
		return string(out), nil
	}
}
