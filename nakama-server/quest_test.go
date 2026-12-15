package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// goldenGameplay is the cross-repo contract with go-zone-server
// internal/reward: both sides sign the same canonical string.
const goldenGameplay = "qg-2DvTsq9ZZ-VRshDTzznvh1Dhf22YjoGPOFKfU740"

func TestGoldenGameplaySignature(t *testing.T) {
	e := GameplayEvent{
		EventID: "kill:z:1:9", Type: ObjectiveKillNPC, Target: "Bandit Swordsman",
		Participants: []QuestSubject{{UserID: "u1", CharacterID: "c1"}},
	}
	e.Sig = SignGameplay(e, []byte("shared-zone-key-0123456789abcdef"))
	if e.Sig != goldenGameplay {
		t.Fatalf("golden gameplay signature changed: got %s want %s", e.Sig, goldenGameplay)
	}
	if !VerifyGameplay(e, []byte("shared-zone-key-0123456789abcdef")) {
		t.Fatal("golden signature does not verify")
	}
	e.Target = "Ford Captain" // tamper after signing
	if VerifyGameplay(e, []byte("shared-zone-key-0123456789abcdef")) {
		t.Fatal("tampered event accepted")
	}
	e.Target = "Bandit Swordsman"
	e.Sig = "AAAA"
	if VerifyGameplay(e, []byte("shared-zone-key-0123456789abcdef")) {
		t.Fatal("garbage signature accepted")
	}
}

func TestDailyPeriodBoundary(t *testing.T) {
	//04:00 UTC is the roll-over (quests.md §8.2):03:59 and00:30 share a
	// period;04:01 belongs to the next one.
	before := time.Date(2026, 12, 15, 3, 59, 0, 0, time.UTC).Unix()
	early := time.Date(2026, 12, 15, 0, 30, 0, 0, time.UTC).Unix()
	after := time.Date(2026, 12, 15, 4, 1, 0, 0, time.UTC).Unix()
	if dailyPeriodIndex(before) != dailyPeriodIndex(early) {
		t.Fatal("same day before04:00 must share the period")
	}
	if dailyPeriodIndex(after) == dailyPeriodIndex(before) {
		t.Fatal("after04:00 must roll to the next period")
	}
	end := dailyPeriodEnd(before)
	endTime := time.Unix(end, 0).UTC()
	if endTime.Hour() != 4 || endTime.Minute() != 0 {
		t.Fatalf("period end = %s, want next04:00 UTC", endTime)
	}
	if end <= before {
		t.Fatal("period end must be in the future")
	}
}

func TestQuestLifecycleAcceptProgressClaim(t *testing.T) {
	def, ok := questDef("ford_captain_felled")
	if !ok {
		t.Fatal("quest definition missing")
	}
	var q QuestProgress
	if err := q.CanAccept(def, 100); err != nil {
		t.Fatalf("fresh accept: %v", err)
	}
	if err := q.Accept(def, 100); err != nil {
		t.Fatalf("accept: %v", err)
	}
	if err := q.Accept(def, 101); !errors.Is(err, ErrQuestActive) {
		t.Fatalf("double accept: %v", err)
	}
	// Server-side progress from an authoritative event.
	var changes []QuestAdvance
	if applied := q.ApplyEvent("kill:z:1:9", ObjectiveKillNPC, "Ford Captain", 102, &changes); !applied {
		t.Fatal("first event not applied")
	}
	if len(changes) != 1 || changes[0].Progress != 1 || !changes[0].Complete {
		t.Fatalf("changes = %+v", changes)
	}
	// Duplicate event: no second advance (idempotency key).
	changes = nil
	if applied := q.ApplyEvent("kill:z:1:9", ObjectiveKillNPC, "Ford Captain", 103, &changes); applied {
		t.Fatal("duplicate event applied")
	}
	if len(changes) != 0 || q.Active[0].Progress["kill_captain"] != 1 {
		t.Fatalf("duplicate changed state: %+v", changes)
	}
	// Claim pays the SERVER table values and completes atomically.
	xp, gold, err := q.Claim(def, 104)
	if err != nil || xp != 100 || gold != 20 {
		t.Fatalf("claim: xp=%d gold=%d err=%v", xp, gold, err)
	}
	if !q.IsCompleted(def.ID) || q.IsActive(def.ID) {
		t.Fatal("state after claim")
	}
	// Re-claim and re-accept are refused.
	if _, _, err := q.Claim(def, 105); !errors.Is(err, ErrQuestCompleted) {
		t.Fatalf("re-claim: %v", err)
	}
	if err := q.CanAccept(def, 106); !errors.Is(err, ErrQuestCompleted) {
		t.Fatalf("re-accept: %v", err)
	}
	// Claim without progress is refused.
	var fresh QuestProgress
	if err := fresh.Accept(def, 100); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fresh.Claim(def, 101); !errors.Is(err, ErrQuestIncomplete) {
		t.Fatalf("early claim: %v", err)
	}
}

func TestQuestPrerequisiteNotMet(t *testing.T) {
	fort, _ := questDef("fort_conquer")
	var q QuestProgress
	if err := q.CanAccept(fort, 100); !errors.Is(err, ErrQuestPrereq) {
		t.Fatalf("prereq not met: %v", err)
	}
	// Complete the prerequisite first.
	first, _ := questDef("ford_captain_felled")
	if err := q.Accept(first, 100); err != nil {
		t.Fatal(err)
	}
	var changes []QuestAdvance
	q.ApplyEvent("e1", ObjectiveKillNPC, "Ford Captain", 101, &changes)
	if _, _, err := q.Claim(first, 102); err != nil {
		t.Fatal(err)
	}
	if err := q.CanAccept(fort, 103); err != nil {
		t.Fatalf("after prereq: %v", err)
	}
	if err := q.Accept(fort, 103); err != nil {
		t.Fatalf("accept after prereq: %v", err)
	}
	// Completing a non-matching objective does not touch the fort quest.
	changes = nil
	q.ApplyEvent("e2", ObjectiveKillNPC, "Bandit Swordsman", 104, &changes)
	if len(changes) != 0 || q.Active[0].Progress["capture_fort"] != 0 {
		t.Fatalf("wrong objective advanced: %+v", changes)
	}
	// The "*" target matches any NPC (daily patrol).
	daily, _ := questDef("daily_patrol")
	var q2 QuestProgress
	q2.Accept(daily, 100)
	q2.ApplyEvent("e3", ObjectiveKillNPC, "Ford Captain", 101, &changes)
	if len(changes) != 1 || changes[0].Progress != 1 {
		t.Fatalf("wildcard target: %+v", changes)
	}
}

func TestQuestExpiredClaim(t *testing.T) {
	def, _ := questDef("ford_captain_felled")
	def.TTLSeconds = 60 // test copy with a short TTL
	var q QuestProgress
	if err := q.Accept(def, 1000); err != nil {
		t.Fatal(err)
	}
	if q.Active[0].ExpiresAt != 1060 {
		t.Fatalf("expires_at = %d, want1060", q.Active[0].ExpiresAt)
	}
	var changes []QuestAdvance
	q.ApplyEvent("e1", ObjectiveKillNPC, "Ford Captain", 1001, &changes)
	if _, _, err := q.Claim(def, 1059); err != nil {
		t.Fatalf("before expiry: %v", err)
	}
	// Expiry path: a still-active expired quest refuses the claim.
	var q2 QuestProgress
	q2.Accept(def, 1000)
	q2.ApplyEvent("e1", ObjectiveKillNPC, "Ford Captain", 1001, &changes)
	if _, _, err := q2.Claim(def, 1061); !errors.Is(err, ErrQuestExpired) {
		t.Fatalf("expired claim: %v", err)
	}
}

func TestQuestDailyResetAndSnapshot(t *testing.T) {
	daily, _ := questDef("daily_patrol")
	var q QuestProgress
	q.Accept(daily, time.Date(2026, 12, 15, 5, 0, 0, 0, time.UTC).Unix())
	if !q.IsActive(daily.ID) {
		t.Fatal("daily not active")
	}
	// Next day (after the04:00 roll-over): the active entry is dropped and
	// the quest becomes acceptable again.
	nextDay := time.Date(2026, 12, 16, 5, 0, 0, 0, time.UTC).Unix()
	if !q.resetExpiredDaily(nextDay) {
		t.Fatal("roll-over must rewrite the section")
	}
	if q.IsActive(daily.ID) {
		t.Fatal("stale daily still active")
	}
	if err := q.CanAccept(daily, nextDay); err != nil {
		t.Fatalf("re-accept after reset: %v", err)
	}
	// A non-daily active quest survives the roll-over.
	main, _ := questDef("ford_captain_felled")
	q.Accept(main, nextDay)
	q.resetExpiredDaily(nextDay + 86400)
	if !q.IsActive(main.ID) {
		t.Fatal("main quest dropped by the daily reset")
	}

	// Read model: active + completed + acceptable with server-side rewards.
	st := NewCharacterState("u", "c", "N", 1)
	if err := st.Quests.Accept(main, nextDay); err != nil {
		t.Fatal(err)
	}
	active, completed, available := st.QuestSnapshot(nextDay)
	if len(active) != 1 || active[0].State != "active" || active[0].XP != 100 {
		t.Fatalf("active view = %+v", active)
	}
	if len(completed) != 0 {
		t.Fatalf("completed view = %+v, want empty", completed)
	}
	// The daily is acceptable again; fort_conquer is NOT (prereq missing).
	var seenDaily, seenFort bool
	for _, v := range available {
		if v.QuestID == "daily_patrol" {
			seenDaily = true
			if v.XP != 60 || v.Gold != 10 {
				t.Fatalf("daily rewards from server table: %+v", v)
			}
		}
		if v.QuestID == "fort_conquer" {
			seenFort = true
		}
	}
	if !seenDaily {
		t.Fatal("daily not in the available list")
	}
	if seenFort {
		t.Fatal("fort_conquer must be hidden while its prereq is missing")
	}
}

// TestQuestClaimAtomicWithRewards is the RPC's mutation shape: state
// transition + XP/gold + level recompute inside ONE character write.
func TestQuestClaimAtomicWithRewards(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	const user, char = "u1", "c-quest"
	if _, err := readCharacter(ctx, store, user, char, true); err != nil {
		t.Fatal(err)
	}
	def, _ := questDef("ford_captain_felled")
	// Accept + progress through the same OCC path the RPCs use.
	if _, err := mutateCharacter(ctx, store, user, char, true, func(s *CharacterState) error {
		return s.Quests.Accept(def, nowTick())
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mutateCharacter(ctx, store, user, char, false, func(s *CharacterState) error {
		var changes []QuestAdvance
		s.Quests.ApplyEvent("kill:x:1:2", ObjectiveKillNPC, "Ford Captain", nowTick(), &changes)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Concurrent duplicate claims: exactly one wins and pays the reward
	// once (the full RPC mutation inside each attempt).
	claim := func(s *CharacterState) error {
		xp, gold, cErr := s.Quests.Claim(def, nowTick())
		if cErr != nil {
			return cErr
		}
		if err := s.AddXP(xp); err != nil {
			return err
		}
		return s.AddGold(gold)
	}
	var wg sync.WaitGroup
	results := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := mutateCharacter(ctx, store, user, char, false, claim)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	wins := 0
	for err := range results {
		if err == nil {
			wins++
		} else if !errors.Is(err, ErrQuestCompleted) {
			t.Fatalf("unexpected claim error: %v", err)
		}
	}
	if wins != 1 {
		t.Fatalf("claim wins = %d, want1", wins)
	}
	// A later claim is refused even with an injected OCC conflict.
	store.writeConflicts = 1
	if _, err := mutateCharacter(ctx, store, user, char, false, claim); !errors.Is(err, ErrQuestCompleted) {
		t.Fatalf("post-win claim: %v", err)
	}
	final, err := readCharacter(ctx, store, user, char, false)
	if err != nil {
		t.Fatal(err)
	}
	if final.XP != 100 || final.Gold != 20 || len(final.Quests.Completed) != 1 {
		t.Fatalf("after races: xp=%d gold=%d completed=%v", final.XP, final.Gold, final.Quests.Completed)
	}
}

// TestQuestUnauthorizedCharacter: a foreign user's session cannot read or
// touch another user's character (the owner-scoped read returns not-found).
func TestQuestUnauthorizedCharacter(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	if _, err := readCharacter(ctx, store, "owner", "c1", true); err != nil {
		t.Fatal(err)
	}
	if _, err := readCharacter(ctx, store, "intruder", "c1", false); !errors.Is(err, errCharacterNotFound) {
		t.Fatalf("foreign read: %v", err)
	}
	def, _ := questDef("ford_captain_felled")
	_, err := mutateCharacter(ctx, store, "intruder", "c1", false, func(s *CharacterState) error {
		return s.Quests.Accept(def, nowTick())
	})
	if !errors.Is(err, errCharacterNotFound) {
		t.Fatalf("foreign accept: %v", err)
	}
}
