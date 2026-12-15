package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"time"
)

// nowTick is the server clock behind a var so the expiry/daily tests can
// inject a fixed time.
var nowTick = func() int64 { return time.Now().Unix() }

// Quest slice (M5-4): see architecture/QUEST_MIGRATION.md for the mapping
// from quests.md. Client submits intents only — accept/claim/read; every
// counter, state transition and reward is computed here.

// Quest objective types of the slice (the original catalog has21).
const (
	ObjectiveKillNPC     = "kill_npc"
	ObjectiveFortCapture = "fort_capture"
)

// QuestObjective is one tracked counter.
type QuestObjective struct {
	ID     string `json:"id"`
	Type   string `json:"type"`   // ObjectiveKillNPC / ObjectiveFortCapture
	Target string `json:"target"` // npc display name, fort id, or "*" (any)
	Count  int    `json:"count"`
}

// QuestDefinition is the server-side quest table (the "quest editor" of the
// slice is this Go constant map — no editor, documented as out of scope).
type QuestDefinition struct {
	ID         string           `json:"id"`
	Title      string           `json:"title"`
	Prereqs    []string         `json:"prereqs"`
	Objectives []QuestObjective `json:"objectives"`
	XP         int64            `json:"xp"`
	Gold       int64            `json:"gold"`
	Daily      bool             `json:"daily"`       // resets at the04:00 UTC boundary
	TTLSeconds int64            `json:"ttl_seconds"` // non-daily expiry;0 = never
}

// questDefs is the slice's quest catalog (rewards are server-side values;
// capture uses the original phase5 numbers300/20).
var questDefs = map[string]QuestDefinition{
	"ford_captain_felled": {
		ID: "ford_captain_felled", Title: "The Ford Captain must fall",
		Objectives: []QuestObjective{{ID: "kill_captain", Type: ObjectiveKillNPC,
			Target: "Ford Captain", Count: 1}},
		XP: 100, Gold: 20,
	},
	"fort_conquer": {
		ID: "fort_conquer", Title: "Take the Vado Gris fort",
		Prereqs: []string{"ford_captain_felled"},
		Objectives: []QuestObjective{{ID: "capture_fort", Type: ObjectiveFortCapture,
			Target: "vado_gris_fort", Count: 1}},
		XP: 300, Gold: 20, // original phase5 capture reward
	},
	"daily_patrol": {
		ID: "daily_patrol", Title: "Daily patrol",
		Objectives: []QuestObjective{{ID: "kill_two", Type: ObjectiveKillNPC,
			Target: "*", Count: 2}},
		XP: 60, Gold: 10, Daily: true,
	},
}

func questDef(id string) (QuestDefinition, bool) {
	d, ok := questDefs[id]
	return d, ok
}

// Runtime quest errors (mapped to RPC codes in quest_rpc.go).
var (
	ErrQuestNotFound     = errors.New("quest not found")
	ErrQuestPrereq       = errors.New("prerequisite quest not completed")
	ErrQuestActive       = errors.New("quest already active")
	ErrQuestCompleted    = errors.New("quest already completed")
	ErrQuestNotActive    = errors.New("quest not active")
	ErrQuestIncomplete   = errors.New("objectives not complete")
	ErrQuestExpired      = errors.New("quest expired")
	ErrBadSignatureQuest = errors.New("bad gameplay event signature")
)

// ActiveQuest is one accepted quest's saved state.
type ActiveQuest struct {
	QuestID    string         `json:"quest_id"`
	Progress   map[string]int `json:"progress"`
	AcceptedAt int64          `json:"accepted_at"`
	ExpiresAt  int64          `json:"expires_at"` //0 = never
	Period     string         `json:"period"`     // daily period key, else ""
}

// QuestProgress is the quests section inside the character state (one OCC
// domain with XP/gold: claim is atomic with the reward, the original's
// same-transaction turn-in).
type QuestProgress struct {
	Active        []ActiveQuest `json:"active"`
	Completed     []string      `json:"completed"`
	AppliedEvents []string      `json:"applied_events"` // bounded idempotency
}

// appliedEventsCap bounds the per-character event dedup list.
const appliedEventsCap = 128

// dailyPeriodIndex is the original04:00 UTC day index:
// floor((now - 4*3600) / 86400) (quests.md §8.2).
func dailyPeriodIndex(now int64) int64 {
	return (now - 4*3600) / 86400
}

// dailyPeriodEnd is the next04:00 UTC after now (quest expiry).
func dailyPeriodEnd(now int64) int64 {
	return (dailyPeriodIndex(now)+1)*86400 + 4*3600
}

// dailyPeriodKey is the stored period of a daily instance.
func dailyPeriodKey(now int64) string {
	return "d" + strconv.FormatInt(dailyPeriodIndex(now), 10)
}

// resetExpiredDaily drops daily actives whose period rolled over (the quest
// becomes acceptable again) and reports whether anything changed.
func (q *QuestProgress) resetExpiredDaily(now int64) bool {
	if len(q.Active) == 0 {
		return false
	}
	cur := dailyPeriodKey(now)
	kept := q.Active[:0]
	changed := false
	for _, a := range q.Active {
		def, ok := questDef(a.QuestID)
		if ok && def.Daily && a.Period != cur {
			changed = true
			continue
		}
		kept = append(kept, a)
	}
	q.Active = kept
	return changed
}

func (q *QuestProgress) activeIndex(questID string) int {
	for i, a := range q.Active {
		if a.QuestID == questID {
			return i
		}
	}
	return -1
}

// IsActive reports whether the quest is accepted and unclaimed.
func (q *QuestProgress) IsActive(questID string) bool { return q.activeIndex(questID) >= 0 }

// IsCompleted reports a claimed quest.
func (q *QuestProgress) IsCompleted(questID string) bool {
	for _, id := range q.Completed {
		if id == questID {
			return true
		}
	}
	return false
}

func (a *ActiveQuest) expired(now int64) bool {
	return a.ExpiresAt > 0 && now > a.ExpiresAt
}

// CanAccept is the slice's QuestRules.can_accept: definition exists, not
// already active/completed, prerequisites completed (quests.md §2.3 subset).
func (q *QuestProgress) CanAccept(def QuestDefinition, now int64) error {
	if q.IsActive(def.ID) {
		return ErrQuestActive
	}
	if q.IsCompleted(def.ID) {
		return ErrQuestCompleted
	}
	for _, pre := range def.Prereqs {
		if !q.IsCompleted(pre) {
			return ErrQuestPrereq
		}
	}
	return nil
}

// Accept records the intent (server-side decision only).
func (q *QuestProgress) Accept(def QuestDefinition, now int64) error {
	if err := q.CanAccept(def, now); err != nil {
		return err
	}
	a := ActiveQuest{
		QuestID: def.ID, Progress: map[string]int{},
		AcceptedAt: now, Period: dailyPeriodKey(now),
	}
	if def.Daily {
		a.ExpiresAt = dailyPeriodEnd(now)
	} else if def.TTLSeconds > 0 {
		a.ExpiresAt = now + def.TTLSeconds
	}
	q.Active = append(q.Active, a)
	return nil
}

// QuestAdvance is one objective counter change (response shaping).
type QuestAdvance struct {
	QuestID     string `json:"quest_id"`
	ObjectiveID string `json:"objective_id"`
	Progress    int    `json:"progress"`
	Count       int    `json:"count"`
	Complete    bool   `json:"complete"`
}

// ApplyEvent advances matching actives once per event id (the equivalent
// idempotency key of the original (user, quest, objective, event): the
// event id is recorded per character, so a redelivery can never advance any
// objective twice). Returns false when the event was already applied.
func (q *QuestProgress) ApplyEvent(eventID, evType, target string, now int64,
	changes *[]QuestAdvance) bool {
	for _, id := range q.AppliedEvents {
		if id == eventID {
			return false
		}
	}
	q.AppliedEvents = append(q.AppliedEvents, eventID)
	if len(q.AppliedEvents) > appliedEventsCap {
		q.AppliedEvents = q.AppliedEvents[len(q.AppliedEvents)-appliedEventsCap:]
	}
	for i := range q.Active {
		a := &q.Active[i]
		if a.expired(now) {
			continue
		}
		def, ok := questDef(a.QuestID)
		if !ok {
			continue
		}
		for _, obj := range def.Objectives {
			if obj.Type != evType || (obj.Target != target && obj.Target != "*") {
				continue
			}
			if a.Progress[obj.ID] >= obj.Count {
				continue
			}
			a.Progress[obj.ID]++
			complete := true
			for _, o2 := range def.Objectives {
				if a.Progress[o2.ID] < o2.Count {
					complete = false
				}
			}
			*changes = append(*changes, QuestAdvance{
				QuestID: def.ID, ObjectiveID: obj.ID,
				Progress: a.Progress[obj.ID], Count: obj.Count, Complete: complete,
			})
		}
	}
	return true
}

// Claim pays out a finished quest in one call: state transition and reward
// happen inside the caller's single OCC mutation (atomic turn-in).
func (q *QuestProgress) Claim(def QuestDefinition, now int64) (xp, gold int64, err error) {
	idx := q.activeIndex(def.ID)
	if idx < 0 {
		if q.IsCompleted(def.ID) {
			return 0, 0, ErrQuestCompleted
		}
		return 0, 0, ErrQuestNotActive
	}
	a := &q.Active[idx]
	if a.expired(now) {
		return 0, 0, ErrQuestExpired
	}
	for _, obj := range def.Objectives {
		if a.Progress[obj.ID] < obj.Count {
			return 0, 0, ErrQuestIncomplete
		}
	}
	q.Active = append(q.Active[:idx], q.Active[idx+1:]...)
	q.Completed = append(q.Completed, def.ID)
	return def.XP, def.Gold, nil
}

// QuestView is one quest's read-model for the client.
type QuestView struct {
	QuestID  string         `json:"quest_id"`
	Title    string         `json:"title"`
	State    string         `json:"state"` // "active" | "completed"
	Progress map[string]int `json:"progress,omitempty"`
	Complete bool           `json:"complete"`
	XP       int64          `json:"xp"`
	Gold     int64          `json:"gold"`
}

// QuestSnapshot builds the get_quests response: active states, completed
// entries and every acceptable (available) definition. Daily quests are
// reset first (04:00 UTC roll-over).
func (s *CharacterState) QuestSnapshot(now int64) (active, completed, available []QuestView) {
	s.Quests.resetExpiredDaily(now)
	for _, a := range s.Quests.Active {
		def, ok := questDef(a.QuestID)
		if !ok {
			continue
		}
		done := true
		for _, obj := range def.Objectives {
			if a.Progress[obj.ID] < obj.Count {
				done = false
			}
		}
		active = append(active, QuestView{
			QuestID: def.ID, Title: def.Title, State: "active",
			Progress: a.Progress, Complete: done, XP: def.XP, Gold: def.Gold,
		})
	}
	for _, id := range s.Quests.Completed {
		def, ok := questDef(id)
		if !ok {
			continue
		}
		completed = append(completed, QuestView{
			QuestID: def.ID, Title: def.Title, State: "completed",
			Complete: true, XP: def.XP, Gold: def.Gold,
		})
	}
	for _, def := range questDefs {
		if s.Quests.CanAccept(def, now) == nil {
			available = append(available, QuestView{
				QuestID: def.ID, Title: def.Title, State: "available",
				XP: def.XP, Gold: def.Gold,
			})
		}
	}
	return active, completed, available
}

// GameplayEvent is the zone -> Nakama authoritative event (the zone knows
// nothing about quests; Nakama maps type/target to objectives — QUEST_MIGRATION
// section2). Sig is HMAC over the canonical string with the shared key.
type GameplayEvent struct {
	EventID      string         `json:"event_id"`
	Type         string         `json:"type"`
	Target       string         `json:"target"`
	Participants []QuestSubject `json:"participants"`
	Sig          string         `json:"sig"`
}

// QuestSubject is one affected character of an event.
type QuestSubject struct {
	UserID      string `json:"user_id"`
	CharacterID string `json:"character_id"`
}

// gameplaySigInput is the canonical signed string (field order fixed; the
// zone's copy must match — golden tests on both sides pin it).
func gameplaySigInput(e GameplayEvent) string {
	out := "evt|" + e.EventID + "|" + e.Type + "|" + e.Target + "|"
	for i, p := range e.Participants {
		if i > 0 {
			out += ","
		}
		out += p.UserID + ":" + p.CharacterID
	}
	return out
}

// SignGameplay is the base64url HMAC-SHA256 of the canonical event string.
func SignGameplay(e GameplayEvent, key []byte) string {
	return hmacBase64(gameplaySigInput(e), key)
}

// VerifyGameplay checks the signature in constant time.
func VerifyGameplay(e GameplayEvent, key []byte) bool {
	return hmac.Equal([]byte(SignGameplay(e, key)), []byte(e.Sig))
}

func hmacBase64(input string, key []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(input))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
