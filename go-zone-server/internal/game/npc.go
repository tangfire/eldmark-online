package game

import (
	"math"
	"math/rand"
)

// NPC AI ports the upstream HfsmBrain (scripts/server/ai/hfsm_brain.gd) for
// the first M5 domain: aggro, attack and leash. Faithful numbers come from
// data/npcs/bandits/bandit_swordsman.tres and scripts/shared/ai/
// npc_definition.gd; slice-specific simplifications are marked "slice:" and
// summarized in architecture/SIMULATION.md (no patrol routes, no line-of-
// sight occluders in the flat arena, light attack only, corpse kept until
// respawn, PostRadius is an approximation).

// NpcState mirrors HfsmBrain.State minus PATROL (no routes in the slice).
type NpcState uint8

const (
	NpcRest NpcState = iota
	NpcAlert
	NpcCombat
	NpcReturn
)

// Think intervals and combat cadence (hfsm_brain.gd constants).
const (
	// NpcThinkIntervalTicks is THINK_INTERVAL_TICKS: engaged NPCs think every
	// 6 ticks, staggered by net id; calm ones every NEAR_THINK_INTERVAL_TICKS.
	NpcThinkIntervalTicks = 6
	NpcCalmThinkInterval  = 30
	NpcLostTargetTicks    = 180 // LOST_TARGET_TICKS
	NpcReturnMaxTicks     = 3600
	NpcTokenTTLTicks      = 60 // attack_tokens.gd TTL_TICKS
	NpcMaxTokensPerTarget = 2  // attack_tokens.gd MAX_PER_TARGET
	NpcTokenRequestMargin = 3.0
	NpcProximityWeight    = 4.0
	NpcTargetStickiness   = 60.0
	NpcAttackerRadiusMar  = 4.0
	NpcAggroWindowTicks   = 60 // "damaged in the last 60 ticks" -> combat now
	NpcPressTicks         = 2  // light attack: press the button for 2 ticks
	// NpcAttackReach is the shared light-attack sector range (2.6 m): the NPC
	// swings when it can actually hit, claiming the token up to +3 m.
	NpcAttackReach = 2.6
)

// NpcDefinition mirrors npc_definition.gd exports for one NPC type.
type NpcDefinition struct {
	ID                  string
	MaxHealth           int
	PerceptionRadius    float64 // vision (m)
	PerceptionConeDeg   float64 // total cone (deg)
	AwarenessRadius     float64 // hearing (m), no cone
	LoseRadius          float64 // give-up distance (m)
	AlertRadius         float64 // group alert (m)
	LeashRadius         float64 // max stray from post (m)
	ReactionMinTicks    int     // reaction_s * 60
	ReactionMaxTicks    int
	AttackGapMinTicks   int // attack_gap_s * 60
	AttackGapMaxTicks   int
	FirstAttackMinTicks int // randi_range(6, 18) after engaging
	FirstAttackMaxTicks int
	CircleDistance      float64 // circle when tokenless (m)
	ChaseSpeedScale     float64 // fraction of run speed
	RespawnTicks        int     // respawn_base_s * 60
	PostRadius          float64 // slice: within this the NPC rests instead of
	// returning after losing its target (upstream routes back to a "post"
	// concept without a published radius; 10 m keeps the behavior testable
	// inside the +/-16 m courtyard).
	// Passive makes the brain a statue: no perception, no damage aggro, no
	// attacks (fortress E2E knob, fortress.go PassiveDefenders).
	Passive bool
	// Level is the NPC level for the reward rules (advancement.md §2.3
	// level difference).0 = unknown, which neutralises the modifier.
	// bandit_swordsman.tres carries level_min4..level_max10; the slice
	// has no camp scaling, so it is pinned at level_min (documented in
	// PARTY_MIGRATION §9).
	Level int
	// Rank is the npcs.md §1.3 rank (contribution threshold, XP/gold
	// multipliers). Zero value = RankMinion, whose10 % threshold equals
	// normal and strong — safe for definitions that do not set it.
	Rank NpcRank
}

// BanditSwordsman is data/npcs/bandits/bandit_swordsman.tres with the shared
// npc_definition defaults (alert_radius is overridden to 15 by the .tres).
// weapon npc_guard has no range_m (fallback light reach is used by the slice;
// the swing itself is the shared light attack — see SIMULATION.md).
func BanditSwordsman() NpcDefinition {
	return NpcDefinition{
		ID:                  "bandit_swordsman",
		MaxHealth:           1000,
		PerceptionRadius:    16,
		PerceptionConeDeg:   140,
		AwarenessRadius:     4,
		LoseRadius:          28,
		AlertRadius:         15,
		LeashRadius:         32,
		ReactionMinTicks:    18, // reaction_s 0.3 s
		ReactionMaxTicks:    42, // reaction_s 0.7 s
		AttackGapMinTicks:   30, // attack_gap_s 0.5 s
		AttackGapMaxTicks:   72, // attack_gap_s 1.2 s
		FirstAttackMinTicks: 6,
		FirstAttackMaxTicks: 18,
		CircleDistance:      3.5,
		ChaseSpeedScale:     0.85, // chase_speed_scale
		RespawnTicks:        120 * 60,
		PostRadius:          10,
		Level:               4, // bandit_swordsman.tres level_min (no camp scaling in the slice)
		Rank:                RankNormal,
	}
}

// NpcBrain is one NPC's AI: it plans (move/yaw/buttons) on a staggered think
// cadence and repeats the plan between thoughts, exactly like the upstream
// brain pushing one PlayerInput per tick into the NPC's input queue.
type NpcBrain struct {
	Def   NpcDefinition
	NetID uint16
	State NpcState

	rng *rand.Rand

	targetID        uint16
	targetSinceTick uint32
	reactionUntil   uint32
	returnStartTick uint32
	nextThinkTick   uint32
	nextAttackTick  uint32
	pressUntil      uint32
	tokenTarget     uint16

	// Current plan, repeated every tick until the next think.
	planMoveX   int8
	planMoveY   int8
	planYaw     float64
	planButtons uint16

	// loseRadiusOverride implements "an attacker beyond the lose radius raises
	// it to distance + ATTACKER_RADIUS_MARGIN" when the NPC is hit.
	loseRadiusOverride float64
	// damageLedger is the upstream Combatant ledger: damage received from
	// each attacker, the first term of the target score.
	damageLedger map[uint16]uint32
}

// newNpcBrain seeds the RNG from identity so the same spawn always replays
// the same reaction/attack delays (upstream: "the same seed gives the same
// state sequence").
func newNpcBrain(def NpcDefinition, netID uint16, spawnTick uint32) *NpcBrain {
	seed := int64(netID)<<32 ^ int64(spawnTick) ^ int64(def.MaxHealth)
	return &NpcBrain{
		Def:           def,
		NetID:         netID,
		State:         NpcRest,
		rng:           rand.New(rand.NewSource(seed)),
		nextThinkTick: spawnTick + uint32(int(netID)%NpcThinkIntervalTicks),
		damageLedger:  make(map[uint16]uint32),
	}
}

// ThinkInterval returns the current cadence (calm NPCs think slower).
func (b *NpcBrain) ThinkInterval() uint32 {
	if b.State == NpcRest {
		return NpcCalmThinkInterval
	}
	return NpcThinkIntervalTicks
}

// Update runs the think step if this tick is due (staggered cadence). The
// plan produced here is repeated by InputForTick until the next think.
func (b *NpcBrain) Update(tick uint32, self *Entity, w *World) {
	if tick < b.nextThinkTick {
		return
	}
	b.think(tick, self, w)
	// Schedule from the post-think state: a REST -> ALERT transition must not
	// wait the calm30-tick cadence for its first combat thought.
	b.nextThinkTick = tick + b.ThinkInterval()
}

func (b *NpcBrain) think(tick uint32, self *Entity, w *World) {
	pos := self.Char.Pos
	yaw := self.Char.Yaw
	if b.Def.Passive {
		// Fortress E2E knob: never notices, never engages (the damage
		// aggro window below is unreachable because we return first).
		b.State = NpcRest
		b.planIdle(yaw)
		return
	}
	switch b.State {
	case NpcRest, NpcAlert:
		target := b.scan(self, pos, yaw, w)
		damaged := tick-self.LastDamagedTick <= NpcAggroWindowTicks && self.LastDamagedTick != 0
		if target == nil && !damaged {
			if b.State == NpcAlert {
				// Reaction aborted: nobody to fight anymore.
				b.State = NpcRest
				b.planIdle(yaw)
			}
			return
		}
		if target == nil && damaged {
			// Hit from outside the vision cone: engage anyway; the combat
			// rescore finds the attacker inside the lose radius.
			b.enterCombat(tick, pos, w)
			return
		}
		if b.State == NpcRest {
			b.State = NpcAlert
			b.reactionUntil = tick + uint32(b.randRange(b.Def.ReactionMinTicks, b.Def.ReactionMaxTicks))
			b.planIdle(yawToward(pos, target.Char.Pos))
		}
		if damaged || tick >= b.reactionUntil {
			b.enterCombat(tick, pos, w)
		}
	case NpcCombat:
		b.thinkCombat(tick, self, w)
	case NpcReturn:
		b.thinkReturn(tick, self, w)
	}
}

// enterCombat transitions to COMBAT and wakes the group (group alert).
func (b *NpcBrain) enterCombat(tick uint32, pos Vec3, w *World) {
	b.State = NpcCombat
	b.nextAttackTick = tick + uint32(b.randRange(b.Def.FirstAttackMinTicks, b.Def.FirstAttackMaxTicks))
	w.alertNpcGroup(b.NetID, pos, b.Def.AlertRadius, tick)
}

func (b *NpcBrain) thinkCombat(tick uint32, self *Entity, w *World) {
	pos := self.Char.Pos
	yaw := self.Char.Yaw
	post := self.SpawnPos
	target := b.chooseTarget(self, tick, pos, w)
	if target == nil {
		b.loseTarget(pos, post, w)
		return
	}
	// LOST_TARGET_TICKS: outside perception (but inside the lose radius) the
	// target is tolerated for 180 ticks before the NPC gives up.
	if b.perceives(pos, yaw, target, w) {
		b.targetSinceTick = tick
	} else if tick-b.targetSinceTick > NpcLostTargetTicks {
		b.loseTarget(pos, post, w)
		return
	}
	b.targetID = target.NetID
	// (No unconditional targetSinceTick refresh here: it reset the
	// LOST_TARGET_TICKS countdown every tick, so an NPC chasing a target it
	// can no longer perceive — e.g. through the keep's walls — never gave
	// up and froze against the geometry. The refresh above is the only one,
	// matching the original's _target_lost_since semantics.)

	// Leash: too far from the post -> return (regenerated and immune).
	if horizontalDist(pos, post) > b.Def.LeashRadius {
		b.beginReturn(tick, w)
		return
	}

	dist := horizontalDist(pos, target.Char.Pos)
	b.planYaw = yawToward(pos, target.Char.Pos)

	// Mid-attack (or still inside the press window): only aim and renew the
	// token (hfsm: "it only aims, and renews its token").
	if self.Combat.Action != ActionNone || tick < b.pressUntil {
		b.planMoveX, b.planMoveY = 0, 0
		b.planButtons = 0
		if b.tokenTarget != 0 {
			w.renewNpcToken(b.tokenTarget, b.NetID, tick)
		}
		return
	}

	ready := tick >= b.nextAttackTick
	if ready && dist <= NpcAttackReach+NpcTokenRequestMargin {
		if w.tryClaimNpcToken(target.NetID, b.NetID, tick) {
			b.tokenTarget = target.NetID
		}
	}
	if b.tokenTarget != 0 && ready && dist <= NpcAttackReach {
		// Swing: press the light attack for NpcPressTicks.
		b.pressUntil = tick + NpcPressTicks
		b.nextAttackTick = tick + uint32(b.randRange(b.Def.AttackGapMinTicks, b.Def.AttackGapMaxTicks))
		b.planMoveX, b.planMoveY = 0, 0
		b.planButtons = btnPrimary
		return
	}

	// No token (or out of reach): close in, or circle at circle_distance
	// when already at the circle ring without a token.
	b.planButtons = 0
	if b.tokenTarget == 0 && dist <= b.Def.CircleDistance+0.5 {
		// Circle: strafe right at the circle distance.
		b.planMoveX, b.planMoveY = 127, 0
		return
	}
	// Chase at chase_speed_scale of run speed (0.85 -> 108 of 127).
	b.planMoveX, b.planMoveY = 0, int8(math.Round(b.Def.ChaseSpeedScale*127))
}

func (b *NpcBrain) thinkReturn(tick uint32, self *Entity, w *World) {
	post := self.SpawnPos
	pos := self.Char.Pos
	b.planYaw = yawToward(pos, post)
	b.planButtons = 0
	if horizontalDist(pos, post) <= 1.5 || tick-b.returnStartTick >= NpcReturnMaxTicks {
		// Arrived (or the upstream teleport after RETURN_MAX_TICKS): home,
		// regenerated, back to rest.
		if tick-b.returnStartTick >= NpcReturnMaxTicks {
			self.Char.Pos = post
			self.Char.Vel = Vec3{}
		}
		self.Health = self.MaxHealth
		b.State = NpcRest
		b.targetID = 0
		b.loseRadiusOverride = 0
		b.planMoveX, b.planMoveY = 0, 0
		b.planYaw = self.SpawnYaw
		b.nextThinkTick = tick + NpcCalmThinkInterval
		return
	}
	b.planMoveX, b.planMoveY = 0, int8(math.Round(b.Def.ChaseSpeedScale*127))
}

// loseTarget: nobody within the lose radius. Near the post it rests, otherwise
// it goes home.
func (b *NpcBrain) loseTarget(pos, post Vec3, w *World) {
	w.releaseNpcTokens(b.NetID)
	b.targetID = 0
	b.tokenTarget = 0
	b.loseRadiusOverride = 0
	if horizontalDist(pos, post) <= b.Def.PostRadius {
		b.State = NpcRest
		b.planMoveX, b.planMoveY = 0, 0
		b.nextThinkTick = w.Tick + NpcCalmThinkInterval
	} else {
		b.State = NpcReturn
		b.returnStartTick = w.Tick
	}
}

func (b *NpcBrain) beginReturn(tick uint32, w *World) {
	w.releaseNpcTokens(b.NetID)
	// The fight is over before the kill (leash or lost target): erase the
	// contribution of this life — npcs.md §4.4 "no farming half a fight".
	w.clearContribution(b.NetID)
	b.targetID = 0
	b.tokenTarget = 0
	b.loseRadiusOverride = 0
	b.State = NpcReturn
	b.returnStartTick = tick
	b.planButtons = 0
}

// OnRespawn resets the brain for a spawner respawn (state back to rest).
func (b *NpcBrain) OnRespawn(tick uint32) {
	b.State = NpcRest
	b.targetID = 0
	b.tokenTarget = 0
	b.loseRadiusOverride = 0
	b.pressUntil = 0
	b.planMoveX, b.planMoveY = 0, 0
	b.planButtons = 0
	b.nextThinkTick = tick + uint32(int(b.NetID)%NpcThinkIntervalTicks)
}

// InputForTick materializes the current plan as this tick's input. The press
// window is evaluated per tick so the 2-tick light press is never skipped by
// the 6-tick think cadence.
func (b *NpcBrain) InputForTick(tick uint32, self *Entity) Input {
	buttons := b.planButtons
	if tick < b.pressUntil {
		buttons |= btnPrimary
	} else if tick >= b.pressUntil && b.planButtons&btnPrimary != 0 {
		// Plan captured a fresh swing: only emit while inside the window.
		buttons = 0
	}
	in := Input{
		Tick:    tick,
		MoveX:   b.planMoveX,
		MoveY:   b.planMoveY,
		Yaw:     quantizeYaw(b.planYaw),
		Buttons: buttons &^ btnSubstituted,
	}
	return in
}

// scan is the acquisition pass (hfsm _scan): the nearest player it notices by
// hearing (awareness radius, any direction) or by vision (perception radius
// inside the cone). slice: line_of_sight is always true — the flat courtyard
// has no occluders to ray-cast against.
func (b *NpcBrain) scan(self *Entity, pos Vec3, yaw float64, w *World) *Entity {
	radius := b.Def.PerceptionRadius
	if b.Def.AwarenessRadius > radius {
		radius = b.Def.AwarenessRadius
	}
	var best *Entity
	bestDist := math.Inf(1)
	for _, p := range w.playersAlive() {
		// faction_rules.gd: the garrison ignores its own realm, the Hollow
		// (side 0) notices everyone.
		if !CanDamage(self.Side, p.Side) {
			continue
		}
		d := horizontalDist(pos, p.Char.Pos)
		if d >= bestDist {
			continue
		}
		noticed := d <= b.Def.AwarenessRadius
		if !noticed {
			if d > b.Def.PerceptionRadius || !inCone(pos, yaw, p.Char.Pos, b.Def.PerceptionConeDeg) {
				continue
			}
			if !w.lineOfSight(pos, p.Char.Pos) {
				continue // sight cone: static geometry blocks it
			}
		}
		best = p
		bestDist = d
	}
	return best
}

// perceives is the standing-target version of the scan rules (hearing or
// vision cone; slice: no line-of-sight occluders).
func (b *NpcBrain) perceives(pos Vec3, yaw float64, target *Entity, w *World) bool {
	d := horizontalDist(pos, target.Char.Pos)
	if d <= b.Def.AwarenessRadius {
		return true // hearing/awareness: through walls (faction_rules)
	}
	if d > b.Def.PerceptionRadius || !inCone(pos, yaw, target.Char.Pos, b.Def.PerceptionConeDeg) {
		return false
	}
	// Sight: the cone alone would target players through the keep's walls
	// (the bandit pinned on the west door, chasing a target it cannot see
	// and never giving up). Static geometry must not be crossed.
	if w != nil && !w.lineOfSight(pos, target.Char.Pos) {
		return false
	}
	return true
}

// chooseTarget is the combat rescoring pass (hfsm _choose_target): everyone
// within the lose radius, scored by damage received + proximity, with
// stickiness for the current target.
func (b *NpcBrain) chooseTarget(self *Entity, tick uint32, pos Vec3, w *World) *Entity {
	lose := b.Def.LoseRadius
	if b.loseRadiusOverride > lose {
		lose = b.loseRadiusOverride
	}
	var best *Entity
	bestScore := math.Inf(-1)
	for _, p := range w.playersAlive() {
		if !CanDamage(self.Side, p.Side) {
			continue
		}
		d := horizontalDist(pos, p.Char.Pos)
		if d > lose {
			continue
		}
		score := float64(b.damageFrom(p.NetID)) + (b.Def.PerceptionRadius-d)*NpcProximityWeight
		if p.NetID == b.targetID {
			score += NpcTargetStickiness
		}
		if score > bestScore {
			bestScore = score
			best = p
		}
	}
	return best
}

func (b *NpcBrain) damageFrom(id uint16) uint32 { return b.damageLedger[id] }

// damageLedger is filled by World.applyHit through NoteDamage.
func (b *NpcBrain) NoteDamage(from uint16, amount uint32, dist float64) {
	b.damageLedger[from] += amount
	if dist > b.Def.LoseRadius {
		// Attacked from beyond the lose radius: keep it for at least
		// distance + ATTACKER_RADIUS_MARGIN (hfsm L568-576).
		if extra := dist + NpcAttackerRadiusMar; extra > b.loseRadiusOverride {
			b.loseRadiusOverride = extra
		}
	}
}

// ExtendLose is called on every hit so an attacker outside the lose radius is
// not dropped mid-fight.
func (b *NpcBrain) ExtendLose(dist float64) {
	if extra := dist + NpcAttackerRadiusMar; extra > b.loseRadiusOverride {
		b.loseRadiusOverride = extra
	}
}

// noteTargetSeen keeps LOST_TARGET_TICKS semantics: while the target is only
// outside perception (but inside the lose radius) the NPC tolerates it for
// 180 ticks before giving up.
func (b *NpcBrain) markTargetVisible(tick uint32) { b.targetSinceTick = tick }

func (b *NpcBrain) randRange(lo, hi int) int {
	if hi <= lo {
		return lo
	}
	return lo + b.rng.Intn(hi-lo+1)
}

func (b *NpcBrain) planIdle(yaw float64) {
	b.planMoveX, b.planMoveY = 0, 0
	b.planYaw = yaw
	b.planButtons = 0
}

// --- world helpers -------------------------------------------------------------------

func horizontalDist(a, b Vec3) float64 {
	dx := a.X - b.X
	dz := a.Z - b.Z
	return math.Sqrt(dx*dx + dz*dz)
}

// yawToward returns the look yaw whose forward vector (-sin, -cos) points
// from p to q on the horizontal plane.
func yawToward(p, q Vec3) float64 {
	dx := q.X - p.X
	dz := q.Z - p.Z
	if math.Abs(dx) < 1e-9 && math.Abs(dz) < 1e-9 {
		return 0
	}
	return math.Atan2(-dx, -dz)
}

// inCone mirrors hfsm _in_cone: the forward vector must be within half the
// cone of the direction to the other body.
func inCone(pos Vec3, yaw float64, other Vec3, coneDeg float64) bool {
	if coneDeg >= 359 {
		return true
	}
	dx := other.X - pos.X
	dz := other.Z - pos.Z
	if dx*dx+dz*dz < 1e-4 {
		return true
	}
	fx, fz := -math.Sin(yaw), -math.Cos(yaw)
	// angle between forward and (dx, dz), both normalized by their lengths.
	lenTO := math.Sqrt(dx*dx + dz*dz)
	cos := (fx*dx + fz*dz) / lenTO
	if cos > 1 {
		cos = 1
	}
	if cos < -1 {
		cos = -1
	}
	return math.Acos(cos) <= (coneDeg*math.Pi/180)*0.5
}

// quantizeYaw mirrors PlayerInput._quantize_yaw: [0, TAU) -> 0..65535.
func quantizeYaw(v float64) uint16 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	wrapped := math.Mod(v, 2*math.Pi)
	if wrapped < 0 {
		wrapped += 2 * math.Pi
	}
	q := int(math.Round(wrapped/(2*math.Pi)*65536)) % 65536
	return uint16(q)
}

// --- Fortress defenders (M5 fortress slice) -------------------------------------------------
// The original gives the Hollow, the Ford Captain and the realm garrison
// their own NpcDefinitions (data/npcs/*); this slice reuses the M5 brain
// (docs/fortress.md section 4.2 AI is out of scope here) with the figures
// recorded in architecture/FORTRESS_MIGRATION.md section 3. RespawnTicks is
// MaxInt32: fortress NPCs do not respawn through the spawner path — the
// FortressController replenishes them on its own timers.

// HollowGuard is a Hollow of the neutral fort (data/npcs hollow subset).
func HollowGuard() NpcDefinition {
	def := BanditSwordsman()
	def.ID = "hollow_guard"
	def.MaxHealth = 300
	def.AlertRadius = 25 // group alert at 25 m (MUN-10)
	def.LoseRadius = 24
	def.LeashRadius = 12 // leash to the plateau
	def.PostRadius = 8
	def.RespawnTicks = math.MaxInt32
	return def
}

// FordCaptain is the neutral fort's captain (MUN-11 subset: no special
// attacks, telegraphs or reinforcement adds in this slice).
func FordCaptain() NpcDefinition {
	def := BanditSwordsman()
	def.ID = "ford_captain"
	def.MaxHealth = 500
	def.PerceptionRadius = 18
	def.PerceptionConeDeg = 160
	def.AlertRadius = 25
	def.LoseRadius = 26
	def.LeashRadius = 14
	def.AttackGapMinTicks = 48 // 0.8 s: a wider, readable sweep
	def.AttackGapMaxTicks = 90
	def.CircleDistance = 4
	def.PostRadius = 6
	def.RespawnTicks = math.MaxInt32
	return def
}

// GarrisonGuard is the owning realm's guard (same figures as the Hollow,
// different identity so clients can tell the garrisons apart by name).
func GarrisonGuard() NpcDefinition {
	def := HollowGuard()
	def.ID = "garrison_guard"
	return def
}

// GarrisonCaptain is the owning realm's captain (the Ford Captain's figures
// under the garrison identity).
func GarrisonCaptain() NpcDefinition {
	def := FordCaptain()
	def.ID = "garrison_captain"
	return def
}
