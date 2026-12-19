package game

// Contribution and party reward eligibility for NPC kills (M6-2C.1b).
//
// The original project DOCUMENTS this rule but ships no implementation:
// NpcContribution exists only in docs/npcs.md §4.4, docs/social.md §3.1
// (SOC-23) and docs/advancement.md §2.3, so this file implements the
// documented formula as written. Every interpretation the docs leave open
// (uniform validation of the direct set, the two-phase healer rule, window
// endpoints, XP rounding, missing levels) is recorded in
// architecture/PARTY_MIGRATION.md §9 alongside the choice of npcs.md §4.4
// over the older progression.md §6.2 "10 % of the damage" phrasing.
//
// Scope: pure computation, no IO. The ledger takes server-generated
// records (damage the zone already resolved, plus heal/block terms the
// slice has no mechanic for yet — those are simulated only in tests and
// labelled as such). Evaluate takes the kill facts, per-character states
// and read-only party snapshots; the caller owns delivery. Nothing here
// grants rewards: the existing single-killer settlement path stays the
// only paymaster until M6-2C.2 wires the recipients.

import (
	"math"
	"sort"
	"strconv"
)

// Contribution and eligibility windows (60 Hz ticks).
const (
	// ContributionWindowTicks is the per-NPC contribution window:900
	// ticks =15 s, the DamageLedger window. Endpoint convention copied
	// from damage_ledger.gd `_first_valid`: an entry counts while
	// killTick-entryTick <900 — the window is (killTick-900, killTick],
	// so an entry exactly900 ticks old is OUT and899 old is IN.
	ContributionWindowTicks uint64 = 900
	// ActionWindowTicks is SOC-23's "an action in the last60 s"
	// (3600 ticks), same endpoint convention: (killTick-3600, killTick].
	ActionWindowTicks uint64 = 3600
	// CreditRadiusM is SOC-23's100 m eligibility radius, inclusive,
	// measured in3D (a member on the floor above does not count).
	CreditRadiusM float64 = 100.0
)

// NpcRank mirrors the Rank enum of npc_definition.gd (docs/npcs.md §1.3).
type NpcRank uint8

const (
	RankMinion NpcRank = iota
	RankNormal
	RankStrong
	RankElite
	RankNamed
	RankBoss
	RankDungeonBoss
	RankWorldBoss
)

// CreditThresholdPercent is the "Credit threshold" column of npcs.md §1.3:
// 10 % for minion/normal/strong,5 % for elite/named,3 % for bosses,
// 1 % for the world/event boss.
func (r NpcRank) CreditThresholdPercent() int {
	switch r {
	case RankElite, RankNamed:
		return 5
	case RankBoss, RankDungeonBoss:
		return 3
	case RankWorldBoss:
		return 1
	default: // minion, normal, strong
		return 10
	}
}

// NpcLifeID identifies ONE life of ONE NPC in ONE zone instance. The same
// net id after a respawn is a DIFFERENT life (Generation bumps), and the
// same net id in another zone instance is a different life too — so a
// late callback or a golden vector can never confuse the two.
type NpcLifeID struct {
	Zone       string // zone instance id ("" = the single implicit instance)
	NetID      uint16
	Generation uint64
}

// String renders the life id for logs, event keys and golden vectors.
func (l NpcLifeID) String() string {
	return l.Zone + "#" + strconv.FormatUint(uint64(l.NetID), 10) + "#" +
		strconv.FormatUint(l.Generation, 10)
}

// KillFacts are the server-generated facts of one NPC death. The zone
// owns every field; nothing here comes from a client.
type KillFacts struct {
	Life      NpcLifeID
	Pos       Vec3 // death position — the100 m radius is measured to it
	NpcLevel  int  // NPC level;0 = unknown (level difference neutralised)
	Rank      NpcRank
	MaxHealth int    // threshold denominator (must be >0 to earn credit)
	Tick      uint64 // kill tick — window reference
	// BaseXP / BaseGold are the FULL rewards of the kill before any
	// sharing (the caller looks them up in reward.ForVictim — this
	// package deliberately does not import the reward table). npcs.md
	// §4.4: every credited member receives the whole XP and the whole
	// gold; nothing is divided (SOC-23).
	BaseXP   int
	BaseGold int
}

// ParticipantState is what the caller knows about one candidate at kill
// time. Absent from the participant list = cannot be validated = never
// credited (a member of another zone or an offline placeholder is simply
// not here).
type ParticipantState struct {
	CharRef string
	Zone    string // zone instance the character is currently in
	Alive   bool
	InWorld bool // online and present; an offline placeholder is false
	Pos     Vec3
	// Level is the player level;0 = unknown. The zone slice has no player
	// levels yet, so unknown is neutralised against the NPC's level
	// (difference0, ×1.00) instead of inventing one — M6-2C.2 wires the
	// real level from Nakama.
	Level int
	// Excluded marks identities that never pay a persistent reward
	// (invisible GMs, gm_forced marks, --fake-players, test identities —
	// progression.md §6.2): filtered out even with full contribution.
	Excluded bool
}

// CreditResult is the frozen outcome of one kill. It is computed ONCE at
// death: later joins, leaves, disconnects or grant retries must reuse
// this value and never re-evaluate it (M6-2C.1b; the reward stage keys
// its idempotency by the kill, not by the roster).
type CreditResult struct {
	Life NpcLifeID
	// Eligible are the unique, sorted CharRefs that receive the full XP,
	// the full gold and the kill credit (SOC-23). Gray members are
	// included: their XP is0 but their quest kill progress is not.
	Eligible []string
	// Direct are the subset that reached the contribution threshold
	// itself (before the party extension); sorted, unique, ⊆ Eligible.
	Direct []string
	// XP / Gold per eligible member — full amounts, never divided.
	// XP already carries the level-difference modifier (gray →0).
	XP   map[string]int
	Gold map[string]int
	// Gray lists the eligible members for whom this kill is gray
	// (NPC level − player level ≤ −8):0 XP, no mastery, quest kill
	// progress kept (npcs.md §1.4, advancement.md §2.3).
	Gray []string
	// ThresholdPercent is the rank's contribution threshold (diagnostics).
	ThresholdPercent int
}

// LevelDiffXP is the advancement.md §2.3 XP multiplier for
// (npcLevel − playerLevel). NaN-free by construction; callers pass
// known-positive levels.
func LevelDiffXP(npcLevel, playerLevel int) float64 {
	switch d := npcLevel - playerLevel; {
	case d <= -8:
		return 0 // gray: nothing at all
	case d <= -5:
		return 0.40
	case d <= -3:
		return 0.70
	case d <= -1:
		return 0.90
	case d == 0:
		return 1.00
	case d <= 2:
		return 1.08
	case d <= 4:
		return 1.15
	default:
		return 1.20
	}
}

// GrayNPC reports whether the kill is gray for that level pair: no XP and
// no mastery, but the quest kill progress survives (npcs.md §1.4).
func GrayNPC(npcLevel, playerLevel int) bool {
	return npcLevel-playerLevel <= -8
}

// --- ledger -------------------------------------------------------------------

type contribKind uint8

const (
	contribDamage contribKind = iota
	contribHeal
	contribBlock
)

type contribEntry struct {
	tick   uint64
	kind   contribKind
	actor  string
	target string // heals: the healed character
	amount uint64
}

// ContributionLedger records what ONE life of ONE NPC has taken, in
// chronological order (damage_ledger.gd's per-NPC window, extended with
// the heal and block terms of npcs.md §4.4). Single-world records arrive
// in non-decreasing tick order; Evaluate still re-checks the window so
// correctness never depends on the prune having run.
type ContributionLedger struct {
	life    NpcLifeID
	entries []contribEntry
	// lastAct keeps each actor's latest action tick against this life.
	// It survives the15 s points window (the60 s SOC-23 action check is
	// longer) and dies with Reset/life change, so it stays bounded by the
	// number of actors in one fight.
	lastAct map[string]uint64
}

// NewContributionLedger builds an empty ledger for one NPC life.
func NewContributionLedger(life NpcLifeID) *ContributionLedger {
	return &ContributionLedger{life: life, lastAct: map[string]uint64{}}
}

// Life returns the life this ledger belongs to.
func (l *ContributionLedger) Life() NpcLifeID { return l.life }

// prune compacts entries the window has left (tick-e.tick ≥900), the
// damage_ledger.gd convention. The e.tick ≤ tick guard keeps the uint64
// subtraction safe when a record arrives out of order (an older tick
// after a newer one): such an entry is never dropped by that call, and
// Evaluate re-checks the window per entry anyway. Memory stays bounded
// by one fight.
func (l *ContributionLedger) prune(tick uint64) {
	i := 0
	for i < len(l.entries) && l.entries[i].tick <= tick &&
		tick-l.entries[i].tick >= ContributionWindowTicks {
		i++
	}
	if i > 0 {
		l.entries = append(l.entries[:0], l.entries[i:]...)
	}
}

func (l *ContributionLedger) append(tick uint64, kind contribKind, actor, target string, amount uint64) {
	if actor == "" || amount == 0 {
		return // unattributable (no CharRef) and nothing-hits never count
	}
	l.entries = append(l.entries, contribEntry{
		tick: tick, kind: kind, actor: actor, target: target, amount: amount,
	})
	if prev, ok := l.lastAct[actor]; !ok || tick > prev {
		l.lastAct[actor] = tick
	}
	l.prune(tick)
}

// RecordDamage adds damage the character dealt to this NPC life.
func (l *ContributionLedger) RecordDamage(tick uint64, by string, amount uint64) {
	l.append(tick, contribDamage, by, "", amount)
}

// RecordHeal adds healing the character landed on another character
// during this fight. Whether it counts is decided at Evaluate time (only
// heals onto qualifying contributors count — the anti-amplification rule).
// The slice has no healing mechanic yet: tests feed this explicitly
// simulated input and never claim a live wiring.
func (l *ContributionLedger) RecordHeal(tick uint64, from, to string, amount uint64) {
	if to == "" {
		return
	}
	l.append(tick, contribHeal, from, to, amount)
}

// RecordBlock adds damage the character actually blocked while THIS NPC
// had them targeted (the tank term). The caller guarantees the "while
// targeted" condition; the slice has no block mechanic yet, so tests
// simulate it and say so.
func (l *ContributionLedger) RecordBlock(tick uint64, by string, amount uint64) {
	l.append(tick, contribBlock, by, "", amount)
}

// Reset erases everything recorded for this life — the leash rule of
// npcs.md §4.4: "when an NPC returns by the leash its contribution is
// erased (no farming half a fight)". The life id is unchanged.
func (l *ContributionLedger) Reset() {
	l.entries = nil
	l.lastAct = map[string]uint64{}
}

// --- eligibility --------------------------------------------------------------

// Evaluate applies npcs.md §4.4 to the recorded entries and the kill-time
// snapshots:
//
//	points(p) = damage(p→NPC) + blocked(p)
//	         + healing(p→q) for each q whose OWN base already meets the
//	           threshold            ← the two-phase anti-amplification rule
//	direct    = { p : points(p) ≥ threshold·max_health } validated
//	eligible  = direct ∪ (party members of any direct member, validated)
//	validated = in the participant list, not excluded, alive, in world,
//	            same zone instance,3D distance ≤100 m, and an action
//	            against this NPC in the last60 s
//
// The direct set is validated under the SAME rules as the extension:
// social.md §3.1's eligibility table ("who is eligible") reads "every
// party member alive, in the same zone, within100 m, with an action in
// the last60 s" and its "far or idle members get nothing" row does not
// carve out an exception for damage dealers. Output is sorted and unique,
// and independent of the order of participants, parties and records.
func (l *ContributionLedger) Evaluate(kill KillFacts, participants []ParticipantState, parties [][]string) CreditResult {
	byRef := make(map[string]ParticipantState, len(participants))
	for _, p := range participants {
		if p.CharRef == "" {
			continue
		}
		if _, dup := byRef[p.CharRef]; !dup {
			byRef[p.CharRef] = p
		}
	}

	//1. base points from the contribution window (killTick-900, killTick].
	base := map[string]uint64{}
	heals := map[string]map[string]uint64{} // healer → target → amount
	for _, e := range l.entries {
		if e.tick > kill.Tick || kill.Tick-e.tick >= ContributionWindowTicks {
			continue
		}
		switch e.kind {
		case contribDamage, contribBlock:
			base[e.actor] += e.amount
		case contribHeal:
			if heals[e.actor] == nil {
				heals[e.actor] = map[string]uint64{}
			}
			heals[e.actor][e.target] += e.amount
		}
	}

	thresholdPct := kill.Rank.CreditThresholdPercent()
	thresholdMet := func(points uint64) bool {
		if kill.MaxHealth <= 0 {
			return false
		}
		return points*100 >= uint64(thresholdPct)*uint64(kill.MaxHealth)
	}

	//2. only heals onto characters that already qualify on their OWN
	// base count: two healers keeping each other alive with no damage
	// never manufacture credit (npcs.md §4.4's "whose own points ≥
	// threshold").
	qualifying := map[string]bool{}
	for ref, pts := range base {
		if thresholdMet(pts) {
			qualifying[ref] = true
		}
	}

	//3. full points.
	points := make(map[string]uint64, len(base))
	for ref, pts := range base {
		points[ref] = pts
	}
	for healer, byTarget := range heals {
		for target, amount := range byTarget {
			if qualifying[target] {
				points[healer] += amount
			}
		}
	}

	//4. validation shared by direct and extended candidates.
	valid := func(ref string) bool {
		p, ok := byRef[ref]
		if !ok || p.Excluded || !p.Alive || !p.InWorld {
			return false
		}
		if p.Zone != kill.Life.Zone {
			return false // another map instance, even at the same coordinates
		}
		if d := sub3(p.Pos, kill.Pos); d > CreditRadiusM {
			return false
		}
		last, acted := l.lastAct[ref]
		if !acted || kill.Tick-last >= ActionWindowTicks {
			return false // no action against this NPC in the last60 s
		}
		return true
	}

	//5. direct contributors.
	direct := map[string]bool{}
	for ref, pts := range points {
		if thresholdMet(pts) && valid(ref) {
			direct[ref] = true
		}
	}

	//6. party extension from every direct member's roster.
	eligible := make(map[string]bool, len(direct))
	for ref := range direct {
		eligible[ref] = true
	}
	for _, roster := range parties {
		hasDirect := false
		for _, ref := range roster {
			if direct[ref] {
				hasDirect = true
				break
			}
		}
		if !hasDirect {
			continue
		}
		for _, ref := range roster {
			if !eligible[ref] && valid(ref) {
				eligible[ref] = true
			}
		}
	}

	//7. frozen, deterministic outputs.
	eligibleList := sortedRefs(eligible)
	res := CreditResult{
		Life:             kill.Life,
		Eligible:         eligibleList,
		Direct:           sortedRefs(direct),
		XP:               make(map[string]int, len(eligibleList)),
		Gold:             make(map[string]int, len(eligibleList)),
		ThresholdPercent: thresholdPct,
	}
	for _, ref := range eligibleList {
		p := byRef[ref]
		npcLevel, playerLevel := kill.NpcLevel, p.Level
		mod, gray := 1.0, false
		if npcLevel > 0 && playerLevel > 0 {
			mod = LevelDiffXP(npcLevel, playerLevel)
			gray = GrayNPC(npcLevel, playerLevel)
		} // an unknown level on either side neutralises the modifier
		res.XP[ref] = int(math.Round(float64(kill.BaseXP) * mod))
		res.Gold[ref] = kill.BaseGold
		if gray {
			res.Gray = append(res.Gray, ref)
		}
	}
	return res
}

func sortedRefs(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for ref := range set {
		out = append(out, ref)
	}
	sort.Strings(out)
	return out
}

// sub3 is the3D distance between two points (vertical counts: SOC-23's
// 100 m is a straight-line distance, not a floor-plan circle).
func sub3(a, b Vec3) float64 {
	dx, dy, dz := a.X-b.X, a.Y-b.Y, a.Z-b.Z
	return math.Sqrt(dx*dx + dy*dy + dz*dz)
}
