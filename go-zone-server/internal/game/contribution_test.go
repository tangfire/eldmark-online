package game

// M6-2C.1b tests: npcs.md §4.4 contribution and SOC-23 party reward
// eligibility. The original project ships no implementation of this rule,
// so every case here pins the documented formula and the interpretations
// recorded in architecture/PARTY_MIGRATION §9. Heal and block terms have
// no mechanic in the slice yet: those cases feed explicitly SIMULATED
// records and never claim a live wiring.

import (
	"reflect"
	"testing"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/reward"
)

const cZone = "inst-1"

// cKill is a normal1000-HP NPC at level10: the rank threshold is10 % =
// 100 points, kill tick100000, base rewards from the phase-5 table.
func cKill() KillFacts {
	return KillFacts{
		Life:      NpcLifeID{Zone: cZone, NetID: 7, Generation: 0},
		Pos:       Vec3{},
		NpcLevel:  10,
		Rank:      RankNormal,
		MaxHealth: 1000,
		Tick:      100000,
		BaseXP:    40,
		BaseGold:  2,
	}
}

func cLedger() *ContributionLedger {
	return NewContributionLedger(cKill().Life)
}

// cPart builds a healthy, in-world participant of the kill's instance at
// the kill's level (level difference0) unless overridden.
func cPart(ref string) ParticipantState {
	return ParticipantState{
		CharRef: ref, Zone: cZone, Alive: true, InWorld: true, Level: 10,
	}
}

func mustEligible(t *testing.T, got CreditResult, want ...string) {
	t.Helper()
	if len(got.Eligible) != len(want) {
		t.Fatalf("eligible = %v, want %v (direct=%v)", got.Eligible, want, got.Direct)
	}
	for i, w := range want {
		if got.Eligible[i] != w {
			t.Fatalf("eligible = %v, want %v (direct=%v)", got.Eligible, want, got.Direct)
		}
	}
}

// --- thresholds and windows ---------------------------------------------------

// The rank threshold is exact: one point below the10 % of a normal NPC
// earns nothing, the point itself earns the direct credit.
func TestContributionThresholdBoundary(t *testing.T) {
	kill := cKill() //10 % of1000 =100

	l := cLedger()
	l.RecordDamage(kill.Tick, "cr_below", 99)
	mustEligible(t, l.Evaluate(kill, []ParticipantState{
		cPart("cr_below"), cPart("cr_at"),
	}, nil)) // nobody reaches the threshold

	l = cLedger()
	l.RecordDamage(kill.Tick, "cr_at", 100)
	res := l.Evaluate(kill, []ParticipantState{cPart("cr_at")}, nil)
	mustEligible(t, res, "cr_at")
	if !reflect.DeepEqual(res.Direct, []string{"cr_at"}) {
		t.Fatalf("direct = %v, want [cr_at]", res.Direct)
	}
	if res.ThresholdPercent != 10 {
		t.Fatalf("threshold percent = %d, want10", res.ThresholdPercent)
	}
}

// Window endpoint, matching damage_ledger.gd `_first_valid`: an entry
// counts while killTick-entryTick <900, so exactly-900 is OUT and899 is
// IN.
func TestContributionWindowEndpoint(t *testing.T) {
	kill := cKill()

	out := cLedger()
	out.RecordDamage(kill.Tick-900, "cr_old", 1000) // exactly at the edge
	res := out.Evaluate(kill, []ParticipantState{cPart("cr_old")}, nil)
	mustEligible(t, res) // too old to be a contribution

	in := cLedger()
	in.RecordDamage(kill.Tick-899, "cr_fresh", 1000)
	res = in.Evaluate(kill, []ParticipantState{cPart("cr_fresh")}, nil)
	mustEligible(t, res, "cr_fresh")
}

// The60 s action check for the party extension uses the same endpoint
// convention: an action exactly3600 ticks ago is stale,3599 is fresh.
func TestContributionActionWindowEndpoint(t *testing.T) {
	kill := cKill()

	stale := cLedger()
	stale.RecordDamage(kill.Tick-3600, "cr_a", 1) // party: action too old
	stale.RecordDamage(kill.Tick, "cr_mid", 1000) // direct (inside the15 s window)
	res := stale.Evaluate(kill, []ParticipantState{
		cPart("cr_mid"), cPart("cr_a"),
	}, [][]string{{"cr_mid", "cr_a"}})
	mustEligible(t, res, "cr_mid") // the idle partner adds nothing

	fresh := cLedger()
	fresh.RecordDamage(kill.Tick-3599, "cr_a", 1) // just inside the window
	fresh.RecordDamage(kill.Tick, "cr_mid", 1000)
	res = fresh.Evaluate(kill, []ParticipantState{
		cPart("cr_mid"), cPart("cr_a"),
	}, [][]string{{"cr_mid", "cr_a"}})
	mustEligible(t, res, "cr_a", "cr_mid")
}

// --- spatial and identity validation -----------------------------------------

// SOC-23's100 m is inclusive, measured in3D:99.9 and exactly100 count,
// 100.1 and a vertical offset that pushes the straight line over100 do not.
func TestContributionRadiusAndVertical(t *testing.T) {
	kill := cKill()
	l := cLedger()
	l.RecordDamage(kill.Tick, "cr_mid", 1000)
	// every candidate also acted recently, so the ONLY rule that can
	// exclude them is the radius
	for _, ref := range []string{"cr_near", "cr_exact", "cr_far", "cr_vert", "cr_vertfar"} {
		l.RecordDamage(kill.Tick-100, ref, 1)
	}

	near := cPart("cr_near")
	near.Pos = Vec3{X: 99.9}
	exact := cPart("cr_exact")
	exact.Pos = Vec3{X: 100}
	far := cPart("cr_far")
	far.Pos = Vec3{X: 100.1}
	vertical := cPart("cr_vert")
	vertical.Pos = Vec3{X: 80, Y: 60} // straight line exactly100
	verticalFar := cPart("cr_vertfar")
	verticalFar.Pos = Vec3{X: 80, Y: 60.1}

	res := l.Evaluate(kill, []ParticipantState{
		cPart("cr_mid"), near, exact, far, vertical, verticalFar,
	}, [][]string{{"cr_mid", "cr_near", "cr_exact", "cr_far", "cr_vert", "cr_vertfar"}})
	mustEligible(t, res, "cr_exact", "cr_mid", "cr_near", "cr_vert")
}

// The same coordinates in another map instance are NOT the same fight.
func TestContributionCrossInstanceSamePosition(t *testing.T) {
	kill := cKill()
	l := cLedger()
	l.RecordDamage(kill.Tick, "cr_mid", 1000)
	l.RecordDamage(kill.Tick-100, "cr_elsewhere", 1) // acted — only the instance differs

	elsewhere := cPart("cr_elsewhere")
	elsewhere.Zone = "inst-2" // identical position, different instance

	res := l.Evaluate(kill, []ParticipantState{
		cPart("cr_mid"), elsewhere,
	}, [][]string{{"cr_mid", "cr_elsewhere"}})
	mustEligible(t, res, "cr_mid")
}

// A dead direct contributor earns nothing — and because the extension
// grows from the direct set, their whole party earns nothing either
// (social.md §3.1: "alive"). An offline placeholder in the party is
// skipped like any other invalid member.
func TestContributionRequiresAliveInWorld(t *testing.T) {
	kill := cKill()

	dead := cLedger()
	dead.RecordDamage(kill.Tick, "cr_dead", 1000)
	dead.RecordDamage(kill.Tick-100, "cr_mate", 1) // the mate is otherwise valid
	res := dead.Evaluate(kill, []ParticipantState{
		{CharRef: "cr_dead", Zone: cZone, Alive: false, InWorld: true, Level: 10},
		cPart("cr_mate"),
	}, [][]string{{"cr_dead", "cr_mate"}})
	mustEligible(t, res) // no alive direct contributor → nobody at all

	offline := cLedger()
	offline.RecordDamage(kill.Tick, "cr_mid", 1000)
	offline.RecordDamage(kill.Tick-100, "cr_off", 1) // acted — only presence differs
	res = offline.Evaluate(kill, []ParticipantState{
		cPart("cr_mid"),
		{CharRef: "cr_off", Zone: cZone, Alive: true, InWorld: false, Level: 10},
	}, [][]string{{"cr_mid", "cr_off"}})
	mustEligible(t, res, "cr_mid")
}

// An identity that never pays a persistent reward (GM, gm_forced,
// --fake-players — progression.md §6.2) is filtered even with full
// contribution, and their party extends nothing.
func TestContributionExcludedIdentity(t *testing.T) {
	kill := cKill()
	l := cLedger()
	l.RecordDamage(kill.Tick, "cr_gm", 1000)
	l.RecordDamage(kill.Tick, "cr_mate", 1)

	gm := cPart("cr_gm")
	gm.Excluded = true

	res := l.Evaluate(kill, []ParticipantState{gm, cPart("cr_mate")},
		[][]string{{"cr_gm", "cr_mate"}})
	mustEligible(t, res) // the GM is not direct → no extension for the mate either
}

// --- level difference and gray -----------------------------------------------

// advancement.md §2.3 bands, with the documented rounding of the
// multiplied XP (the docs ship no implementation to copy).
func TestLevelDiffXPBands(t *testing.T) {
	cases := []struct {
		npc, player int
		wantMod     float64
		wantXP      int
		wantGray    bool
	}{
		{10, 19, 0, 0, true},      // ≤ -8 gray
		{10, 17, 0.40, 16, false}, // -7…-5
		{10, 14, 0.70, 28, false}, // -4…-3
		{10, 12, 0.90, 36, false}, // -2…-1
		{10, 10, 1.00, 40, false}, //0
		{10, 9, 1.08, 43, false},  // +1…+2 (43.2 rounded)
		{10, 7, 1.15, 46, false},  // +3…+4
		{10, 5, 1.20, 48, false},  // ≥ +5
	}
	for _, tc := range cases {
		if got := LevelDiffXP(tc.npc, tc.player); got != tc.wantMod {
			t.Fatalf("LevelDiffXP(%d,%d) = %v, want %v", tc.npc, tc.player, got, tc.wantMod)
		}
		if got := GrayNPC(tc.npc, tc.player); got != tc.wantGray {
			t.Fatalf("GrayNPC(%d,%d) = %v, want %v", tc.npc, tc.player, got, tc.wantGray)
		}
		// the XP the ledger would hand out for the40-XP kill
		kill := cKill()
		kill.NpcLevel = tc.npc
		l := cLedger()
		l.RecordDamage(kill.Tick, "cr_p", 1000)
		p := cPart("cr_p")
		p.Level = tc.player
		res := l.Evaluate(kill, []ParticipantState{p}, nil)
		if res.XP["cr_p"] != tc.wantXP {
			t.Fatalf("XP at npc=%d player=%d = %d, want %d",
				tc.npc, tc.player, res.XP["cr_p"], tc.wantXP)
		}
	}
}

// A gray kill still pays the quest kill progress: the member stays
// Eligible (the kill credit list) with0 XP and appears in Gray.
func TestContributionGrayKeepsQuestCredit(t *testing.T) {
	kill := cKill()
	kill.NpcLevel = 10
	l := cLedger()
	l.RecordDamage(kill.Tick, "cr_vet", 1000)

	vet := cPart("cr_vet")
	vet.Level = 19 //10-19 = -9 → gray

	res := l.Evaluate(kill, []ParticipantState{vet}, nil)
	mustEligible(t, res, "cr_vet")
	if res.XP["cr_vet"] != 0 {
		t.Fatalf("gray XP = %d, want0", res.XP["cr_vet"])
	}
	if !reflect.DeepEqual(res.Gray, []string{"cr_vet"}) {
		t.Fatalf("gray list = %v, want [cr_vet]", res.Gray)
	}
	// quest kill credit == the eligible list: gray members are on it
	if res.Eligible[0] != "cr_vet" {
		t.Fatal("a gray member lost the kill credit")
	}
}

// --- heal and block terms (SIMULATED input — the slice has no mechanic) -------

// Healing counts only onto characters that already meet the threshold on
// their own damage: a healer with no damage of their own qualifies by
// healing a real contributor, but healers feeding each other never do
// (npcs.md §4.4's anti-amplification rule).
func TestContributionHealingQualification(t *testing.T) {
	kill := cKill()

	// the tank qualifies on damage; the healer qualifies on heals to them
	both := cLedger()
	both.RecordDamage(kill.Tick, "cr_tank", 100)          // exactly the threshold
	both.RecordHeal(kill.Tick, "cr_heal", "cr_tank", 150) // SIMULATED: must reach the threshold alone
	res := both.Evaluate(kill, []ParticipantState{
		cPart("cr_tank"), cPart("cr_heal"),
	}, nil)
	mustEligible(t, res, "cr_heal", "cr_tank")

	// heals onto someone BELOW the threshold buy nothing
	wasted := cLedger()
	wasted.RecordDamage(kill.Tick, "cr_small", 50)            // half the threshold
	wasted.RecordHeal(kill.Tick, "cr_heal", "cr_small", 5000) // SIMULATED
	res = wasted.Evaluate(kill, []ParticipantState{
		cPart("cr_small"), cPart("cr_heal"),
	}, nil)
	mustEligible(t, res)

	// two healers keeping each other alive: nobody's base qualifies, so
	// nobody's healing counts — the loop cannot manufacture credit
	loop := cLedger()
	loop.RecordHeal(kill.Tick, "cr_h1", "cr_h2", 5000) // SIMULATED
	loop.RecordHeal(kill.Tick, "cr_h2", "cr_h1", 5000) // SIMULATED
	res = loop.Evaluate(kill, []ParticipantState{
		cPart("cr_h1"), cPart("cr_h2"),
	}, nil)
	mustEligible(t, res)
}

// Blocked damage taken while THIS NPC had the character targeted is a
// contribution term (the tank). SIMULATED input: the slice has no block
// mechanic yet.
func TestContributionBlockTerm(t *testing.T) {
	kill := cKill()
	l := cLedger()
	l.RecordBlock(kill.Tick, "cr_tank", 100) // SIMULATED while targeted

	res := l.Evaluate(kill, []ParticipantState{cPart("cr_tank")}, nil)
	mustEligible(t, res, "cr_tank")
}

// One character can arrive at the threshold through several paths; the
// points sum and the character appears exactly once.
func TestContributionMultiPathSumsOnce(t *testing.T) {
	kill := cKill()
	l := cLedger()
	l.RecordDamage(kill.Tick, "cr_hybrid", 80)
	l.RecordBlock(kill.Tick, "cr_hybrid", 30)           // SIMULATED
	l.RecordHeal(kill.Tick, "cr_hybrid", "cr_tank", 40) // SIMULATED
	l.RecordDamage(kill.Tick, "cr_tank", 100)           // makes the heal count

	res := l.Evaluate(kill, []ParticipantState{
		cPart("cr_hybrid"), cPart("cr_tank"),
	}, nil)
	mustEligible(t, res, "cr_hybrid", "cr_tank")
	if got := countStr(res.Direct, "cr_hybrid"); got != 1 {
		t.Fatalf("hybrid appears %d times in direct, want1", got)
	}
	// points were damage80 + block30 + heal40 =150 ≥100 — but the result
	// only exposes membership, so assert membership stayed single-valued
}

func countStr(list []string, s string) int {
	n := 0
	for _, v := range list {
		if v == s {
			n++
		}
	}
	return n
}

// --- party extension ----------------------------------------------------------

// The extension rules of SOC-23: from every direct contributor's roster,
// members within100 m, alive, in the same instance and with an action in
// the last60 s join the credit; rosters without a direct contributor
// extend nothing; the output is deduplicated and sorted.
func TestContributionPartyExtensionRules(t *testing.T) {
	kill := cKill()
	l := cLedger()
	// the partner acted once long enough ago to leave the15 s points
	// window but inside the60 s action window
	l.RecordDamage(kill.Tick-3599, "cr_zulu", 1)
	// alpha and solo acted recently but stayed under the threshold:
	// neither is direct, both are valid partners
	l.RecordDamage(kill.Tick-100, "cr_alpha", 1)
	l.RecordDamage(kill.Tick-100, "cr_solo", 1)
	l.RecordDamage(kill.Tick-100, "cr_far", 1)   // acted — only the radius differs
	l.RecordDamage(kill.Tick-100, "cr_other", 1) // acted — only the instance differs
	l.RecordDamage(kill.Tick, "cr_mid", 1000)    // direct

	mid := cPart("cr_mid")
	alpha := cPart("cr_alpha") // valid partner
	zulu := cPart("cr_zulu")   // valid, late action
	far := cPart("cr_far")     // beyond100 m
	far.Pos = Vec3{X: 150}
	other := cPart("cr_other") // another instance
	other.Zone = "inst-2"
	idle := cPart("cr_idle") // never acted
	solo := cPart("cr_solo") // valid, but only in a roster
	// without any direct contributor

	res := l.Evaluate(kill,
		[]ParticipantState{mid, alpha, zulu, far, other, idle, solo},
		[][]string{
			{"cr_idle", "cr_mid", "cr_far", "cr_other", "cr_zulu", "cr_alpha", "cr_ghost"},
			{"cr_solo"},
		})
	if !reflect.DeepEqual(res.Direct, []string{"cr_mid"}) {
		t.Fatalf("direct = %v, want [cr_mid]", res.Direct)
	}
	// sorted: alpha < mid < zulu (input order was shuffled)
	mustEligible(t, res, "cr_alpha", "cr_mid", "cr_zulu")
}

// The frozen result must not depend on the order of participants, party
// rosters or recorded entries.
func TestContributionShuffledInputsSameResult(t *testing.T) {
	kill := cKill()

	build := func(order int) CreditResult {
		l := cLedger()
		// records in different orders (still inside the window)
		type rec struct {
			tick   uint64
			kind   int
			actor  string
			target string
			amt    uint64
		}
		recs := []rec{
			{kill.Tick, 0, "cr_mid", "", 1000},
			{kill.Tick - 10, 0, "cr_alpha", "", 500},
			{kill.Tick - 20, 1, "cr_zulu", "cr_mid", 200}, // heal onto the direct
			{kill.Tick - 30, 2, "cr_far_block", "", 50},   // SIMULATED block
		}
		if order == 1 {
			for i, j := 0, len(recs)-1; i < j; i, j = i+1, j-1 {
				recs[i], recs[j] = recs[j], recs[i]
			}
		}
		for _, r := range recs {
			switch r.kind {
			case 0:
				l.RecordDamage(r.tick, r.actor, r.amt)
			case 1:
				l.RecordHeal(r.tick, r.actor, r.target, r.amt)
			case 2:
				l.RecordBlock(r.tick, r.actor, r.amt)
			}
		}
		parts := []ParticipantState{
			cPart("cr_mid"), cPart("cr_alpha"), cPart("cr_zulu"), cPart("cr_far_block"),
		}
		rosters := [][]string{{"cr_mid", "cr_alpha", "cr_zulu"}}
		if order == 1 {
			for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
				parts[i], parts[j] = parts[j], parts[i]
			}
			for i, j := 0, len(rosters[0])-1; i < j; i, j = i+1, j-1 {
				rosters[0][i], rosters[0][j] = rosters[0][j], rosters[0][i]
			}
		}
		return l.Evaluate(kill, parts, rosters)
	}

	a, b := build(0), build(1)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("shuffled inputs changed the result:\n%+v\n%+v", a, b)
	}
	if len(a.Eligible) == 0 {
		t.Fatal("setup error: nobody credited")
	}
}

// --- lifecycle ----------------------------------------------------------------

// The leash rule: an NPC that returns by the leash leaves no farmable
// contribution behind (npcs.md §4.4).
func TestContributionLeashReset(t *testing.T) {
	kill := cKill()
	l := cLedger()
	l.RecordDamage(kill.Tick, "cr_farmer", 1000)

	res := l.Evaluate(kill, []ParticipantState{cPart("cr_farmer")}, nil)
	mustEligible(t, res, "cr_farmer") // before the leash…

	l.Reset()
	res = l.Evaluate(kill, []ParticipantState{cPart("cr_farmer")}, nil)
	mustEligible(t, res) // …and nothing after it
}

// The reward table stays the single source of the base amounts: the
// ledger never invents XP or gold, it scales what reward.ForVictim says,
// and every credited member receives the WHOLE amount (never divided).
func TestContributionForVictimCompatibility(t *testing.T) {
	xp, gold, ok := reward.ForVictim("Hollow Guard")
	if !ok || xp != 40 || gold != 2 {
		t.Fatalf("ForVictim(Hollow Guard) = %d/%d/%v, want40/2/true", xp, gold, ok)
	}

	kill := cKill()
	kill.BaseXP, kill.BaseGold = xp, gold
	l := cLedger()
	l.RecordDamage(kill.Tick, "cr_a", 1000)
	l.RecordDamage(kill.Tick, "cr_b", 1000)

	res := l.Evaluate(kill, []ParticipantState{cPart("cr_a"), cPart("cr_b")},
		[][]string{{"cr_a", "cr_b"}})
	mustEligible(t, res, "cr_a", "cr_b")
	for _, ref := range res.Eligible {
		if res.XP[ref] != 40 || res.Gold[ref] != 2 {
			t.Fatalf("%s got %d XP / %d gold, want the full40/2", ref, res.XP[ref], res.Gold[ref])
		}
	}
}

// --- minimal-world replay (real Go damage chain) ------------------------------

// newCreditWorld builds a tiny world with one bandit and two players.
func newCreditWorld(t *testing.T) (w *World, alice, bob, npc *Entity) {
	t.Helper()
	w = NewWorld(DefaultArena())
	w.InstanceID = cZone
	alice = w.SpawnPlayer("alice", 1, Vec3{X: 1}, 0, 1)
	alice.CharRef = "cr_alice"
	bob = w.SpawnPlayer("bob", 1, Vec3{X: 2}, 0, 1)
	bob.CharRef = "cr_bob"
	npc = w.SpawnNpc("Bandit Swordsman", BanditSwordsman(), Vec3{X: 5}, 0, 1)
	return w, alice, bob, npc
}

// driveKill replays the real applyHit chain until the NPC dies and
// returns the kill tick.
func driveKill(t *testing.T, w *World, attacker, npc *Entity, from uint32) uint32 {
	t.Helper()
	atk := &AttackDef{Name: "light", BaseDamage: 90}
	tick := from
	for !npc.Dead {
		w.applyHit(attacker, npc, atk, tick)
		if npc.Dead {
			return tick
		}
		tick += 30
		if tick > from+10000 {
			t.Fatal("the NPC never died")
		}
	}
	return tick
}

// A full real damage chain produces the candidate data: the killer is
// direct, a party partner whose only hit left the15 s window but is
// inside the60 s action window joins through the party snapshot, the
// existing single-killer settlement still fires EXACTLY once (no double
// payment), and the frozen result is identical with or without the party
// snapshots (solo = killer only).
func TestWorldKillCreditReplay(t *testing.T) {
	w, alice, bob, npc := newCreditWorld(t)
	sinkCalls := 0
	w.SetNPCKillSink(func(killer, victim *Entity, tick uint32) { sinkCalls++ })

	// bob's one hit is far outside the15 s points window at kill time
	w.applyHit(bob, npc, &AttackDef{Name: "light", BaseDamage: 90}, 100)
	killTick := driveKill(t, w, alice, npc, 1100)
	if sinkCalls != 1 {
		t.Fatalf("settlement sink fired %d times, want exactly1 (single-killer path)", sinkCalls)
	}
	if killTick <= 100 {
		t.Fatal("setup error")
	}

	res, ok := w.NPCKillCredit(npc, killTick, CreditRequest{
		BaseXP: 40, BaseGold: 2,
		Parties: [][]string{{"cr_alice", "cr_bob"}},
	})
	if !ok {
		t.Fatal("credit query refused a dead NPC")
	}
	mustEligible(t, res, "cr_alice", "cr_bob")
	if !reflect.DeepEqual(res.Direct, []string{"cr_alice"}) {
		t.Fatalf("direct = %v, want only the killer", res.Direct)
	}
	if res.XP["cr_alice"] != 40 || res.Gold["cr_bob"] != 2 {
		t.Fatalf("rewards = %+v, want the full table amounts", res.XP)
	}

	// without party snapshots the frozen result is the solo killer
	solo, _ := w.NPCKillCredit(npc, killTick, CreditRequest{BaseXP: 40, BaseGold: 2})
	mustEligible(t, solo, "cr_alice")

	// the frozen value is independent of the caller: mutating one result
	// never reaches the ledger or a later query
	solo.Eligible = append(solo.Eligible, "cr_intruder")
	again, _ := w.NPCKillCredit(npc, killTick, CreditRequest{
		BaseXP: 40, BaseGold: 2,
		Parties: [][]string{{"cr_alice", "cr_bob"}},
	})
	mustEligible(t, again, "cr_alice", "cr_bob")
}

// LastRealInputTick and mere presence are NOT combat actions: a partner
// who never touched this NPC gets nothing from the party snapshot.
func TestWorldInputIsNotAnAction(t *testing.T) {
	w, alice, bob, npc := newCreditWorld(t)
	w.SetNPCKillSink(func(killer, victim *Entity, tick uint32) {})

	bob.LastRealInputTick = 500 // fresh input, no combat action
	killTick := driveKill(t, w, alice, npc, 100)

	res, _ := w.NPCKillCredit(npc, killTick, CreditRequest{
		BaseXP: 40, BaseGold: 2,
		Parties: [][]string{{"cr_alice", "cr_bob"}},
	})
	mustEligible(t, res, "cr_alice")
}

// The ledger's life cycles: the leash erases, a respawn opens a NEW life
// for the same net id, and damage from an unattributable attacker (no
// CharRef) never enters the ledger at all.
func TestWorldContributionLifeCycles(t *testing.T) {
	w, alice, _, npc := newCreditWorld(t)
	w.SetNPCKillSink(func(killer, victim *Entity, tick uint32) {})

	w.applyHit(alice, npc, &AttackDef{Name: "light", BaseDamage: 90}, 10)
	if got := len(w.contributionLedger(npc.NetID).entries); got == 0 {
		t.Fatal("the real damage chain recorded nothing")
	}

	// leash return erases this life's contribution
	npc.Npc.beginReturn(20, w)
	if got := len(w.contributionLedger(npc.NetID).entries); got != 0 {
		t.Fatalf("leash left %d entries behind, want0", got)
	}

	// respawn opens a new life for the SAME net id: generation bumps and
	// the ledger starts empty
	w.respawnContribution(npc.NetID)
	led := w.contributionLedger(npc.NetID)
	if led.Life().Generation != 1 {
		t.Fatalf("life generation = %d, want1 after the respawn", led.Life().Generation)
	}
	if led.Life().NetID != npc.NetID || led.Life().Zone != cZone {
		t.Fatalf("life = %+v, want this net id in this instance", led.Life())
	}
	if len(led.entries) != 0 {
		t.Fatalf("the new life inherited %d entries", len(led.entries))
	}

	// an attacker without a CharRef is unattributable: no ledger entry,
	// no credit path
	other := w.SpawnNpc("Bandit Swordsman", BanditSwordsman(), Vec3{X: 9}, 0, 2)
	ghost := w.SpawnPlayer("ghost", 1, Vec3{X: 8}, 0, 2) // CharRef stays ""
	w.applyHit(ghost, other, &AttackDef{Name: "light", BaseDamage: 90}, 30)
	if _, tracked := w.contributions[other.NetID]; tracked {
		t.Fatal("unattributable damage created a ledger")
	}
	other.Dead = true
	res, ok := w.NPCKillCredit(other, 31, CreditRequest{
		BaseXP: 40, BaseGold: 2,
		Parties: [][]string{{"ghost"}, {"cr_alice"}},
	})
	if !ok {
		t.Fatal("credit query refused")
	}
	mustEligible(t, res)
}
