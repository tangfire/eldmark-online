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

// NpcState mirrors HfsmBrain.State: REPOSO → PATRULLA → ALERTA → COMBATE
// → REGRESO (M6-3A added the PATROL state; NPCs without a route stay at
// their post).
type NpcState uint8

const (
	NpcRest NpcState = iota
	NpcPatrol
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

	// M6-3C §C combat decision constants (hfsm_brain.gd).
	NpcShoutRadius = 60.0 // SHOUT_RADIUS
	// NpcApproachMargin: how much closer than the reach it stops when
	// approaching with a token (APPROACH_MARGIN).
	NpcApproachMargin = 0.5
	// NpcCircleInnerMargin / NpcCircleOuterMargin: dead band around the
	// circling distance (CIRCLE_INNER_MARGIN / CIRCLE_OUTER_MARGIN).
	NpcCircleInnerMargin = 0.4
	NpcCircleOuterMargin = 0.5
	// NpcStrafeFlipMin/MaxTicks: interval at which a circling NPC may flip
	// its strafe direction (STRAFE_FLIP_TICKS).
	NpcStrafeFlipMinTicks = 120
	NpcStrafeFlipMaxTicks = 300
	// NpcAttackStartSlack: with a token it starts the attack within
	// reach - 0.1 m (hfsm _think_combat).
	NpcAttackStartSlack = 0.1

	// Patrol constants (hfsm_brain.gd, M6-3A).
	// NpcArriveDistance is ARRIVE_DISTANCE: horizontal distance at which a
	// patrol point or the post is considered reached.
	NpcArriveDistance = 1.2
	// NpcPatrolRestMin/Max are PATROL_REST_TICKS: the pause at each patrol
	// point (3..7 s at 60 Hz).
	NpcPatrolRestMin = 180
	NpcPatrolRestMax = 420
	// NpcPatrolDepartDistance is the slice's replacement for the upstream
	// navigation mesh on the route polyline: the original steers through
	// navmesh waypoints (hfsm _steer) so a guard that rested up to
	// ARRIVE_DISTANCE short of a point never walks off the 2 m walkway edge
	// toward the next one. Without a navmesh the guard first finishes the
	// route point it is leaving (within this distance) before heading on.
	NpcPatrolDepartDistance = 0.35
	// NpcPatrolHighY separates the yard floor from the ramp/walkway surface
	// of the VadoArena fort (yard ~10.2, walkway top 13.55).
	NpcPatrolHighY = 12.5
	// Stuck detection (STUCK_CHECK_TICKS / STUCK_MIN_MOVE / MAX_STUCK):
	// within 90 ticks it must have moved 0.5 m while its plan asked to move;
	// MAX_STUCK consecutive checks give up (COMBAT -> return; RETURN ->
	// teleport home; PATROL -> skip the unreachable point, M6-3A bounded
	// recovery).
	NpcStuckCheckTicks = 90
	NpcStuckMinMove    = 0.5
	NpcMaxStuck        = 3
)

// The attack decided for the next turn (hfsm_brain.gd enum Attack; -1 =
// none decided yet).
const (
	npcPlanNone      = -1
	npcAttackLight   = 0
	npcAttackHeavy   = 1
	npcAttackSpecial = 2
	npcAttackBlock   = 3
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
	// PatrolSpeedScale is the fraction of run speed while walking a patrol
	// route (npc_definition.gd default 0.45).
	PatrolSpeedScale float64
	// Route is the patrol route bound to this spawn (world points, scene
	// order; nil or < 2 points = a fixed post). Set per spawn from the
	// scene's GuardPost, never shared mutable state.
	Route        []Vec3
	RespawnTicks int     // respawn_base_s * 60
	PostRadius   float64 // slice: within this the NPC rests instead of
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
	// --- M6-3C §B combat data (original npc_definition.gd + data/combat/npc) ---
	// WeaponID is the original weapon_id (npc_guard / npc_hollow /
	// npc_captain); Weapon is the resolved table (npc_combat.go).
	WeaponID string
	Weapon   *WeaponDef
	// HeavyChance / BlockChance are the AI's roll probabilities between
	// attacks (heavy_chance 0.2, block_chance 0.12 defaults).
	HeavyChance float64
	BlockChance float64
	// BlockTicksMin/Max is block_s (0.6..1.1 s = 36..66 ticks).
	BlockTicksMin int
	BlockTicksMax int
	// SpecialEvery: every Nth attack is the weapon's heavy special
	// (captains: 3; 0 = never).
	SpecialEvery int
	// Shouts: on entering combat the boss shouts and alerts its group.
	Shouts bool
	// ReinforcementID/Count/Fraction: the boss calls this many
	// reinforcements once per life when health drops to the fraction
	// (neutral Ford Captain: hollow x2 at 0.5; realm captain: none).
	ReinforcementID             string
	ReinforcementCount          int
	ReinforcementHealthFraction float64
	// GarrisonID is the definition that replaces it when the fort is owned.
	GarrisonID string
	IsBoss     bool
	Family     string
	// CanSprint mirrors npc_definition.gd can_sprint: sprints (7.5 m/s) while
	// closing in when the target is farther than 8 m.
	CanSprint bool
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
		PatrolSpeedScale:    0.45, // patrol_speed_scale (npc_definition.gd default)
		RespawnTicks:        120 * 60,
		PostRadius:          10,
		Level:               4, // bandit_swordsman.tres level_min (no camp scaling in the slice)
		Rank:                RankNormal,
		// M6-3C §B: bandit_swordsman.tres weapon npc_guard, block_chance
		// 0.15, heavy_chance 0.2 (default), attack_gap 0.5..1.2 s.
		WeaponID:                    "npc_guard",
		Weapon:                      weaponNpcGuard,
		HeavyChance:                 0.2,
		BlockChance:                 0.15,
		BlockTicksMin:               ticksOf(0.6),
		BlockTicksMax:               ticksOf(1.1),
		SpecialEvery:                0,
		Shouts:                      false,
		ReinforcementHealthFraction: 0.5,
		Family:                      "bandits",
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
	// Combat decision state (hfsm_brain.gd _planned/_attacks_done/
	// _was_attacking/_strafe_sign/_strafe_flip_tick/_shouted/_reinforced).
	planned        int
	attacksDone    int
	wasAttacking   bool
	strafeSign     float64
	strafeFlipTick uint32
	shouted        bool
	reinforced     bool

	// Current plan, repeated every tick until the next think.
	planMoveX    int8
	planMoveY    int8
	planYaw      float64
	planSprint   bool
	pressButtons uint16

	// loseRadiusOverride implements "an attacker beyond the lose radius raises
	// it to distance + ATTACKER_RADIUS_MARGIN" when the NPC is hit.
	loseRadiusOverride float64
	// damageLedger is the upstream Combatant ledger: damage received from
	// each attacker, the first term of the target score.
	damageLedger map[uint16]uint32

	// Patrol state (M6-3A; hfsm_brain.gd _route/_route_index/_route_direction/
	// _rest_until/_rest_yaw): the route is static scene data; the current
	// point, direction, rest deadline and rest facing belong to THIS NPC.
	route      []Vec3
	routeIndex int
	routeDir   int
	restUntil  uint32
	restYaw    float64
	// routeVia: intermediate route point the guard finishes before heading
	// to route[routeIndex] (-1 = straight to the goal); see patrolVia. Only
	// used without navigation (flat model); with geometry the steering
	// follows the navigation path (M6-3B).
	routeVia int
	// Navigation (M6-3B; hfsm _path/_path_tick/_path_goal/_path_index): the
	// walk path, the waypoint being followed, the tick and goal it was
	// computed for, and the gate state it was computed under (a change
	// forces a repath).
	path        []Vec3
	pathIndex   int
	pathTick    uint32
	pathGoal    Vec3
	pathGate    GateBlocker
	pathHasGate bool
	// Stuck detection (hfsm _stuck_reference/_stuck_tick/_stuck_count/
	// _wants_to_move).
	stuckRef   Vec3
	stuckTick  uint32
	stuckCount int
	wantsMove  bool
	// Navigation progress detection (M6-3B.2): best distance to the current
	// path waypoint since it became current, when that best last improved
	// by NpcNavProgressMin, and the consecutive no-progress stalls for the
	// current goal (reset by waypoint progress, a new goal or a state
	// change; kept across replans of the same goal).
	navBestDist   float64
	navBestTick   uint32
	navStallCount int
	// navFollowing is true when this think's plan steers along the path
	// (steer returned a path waypoint). Circling in combat or swinging in
	// place does not follow the path and must not be judged as a navigation
	// stall (M6-3B.2).
	navFollowing bool
	// Bounded retry backoff after a failed navigation search (M7-04): the
	// failed goal/gate is remembered with a retry tick so an unchanged
	// unreachable or airborne target is not re-searched on every think.
	// Target movement, landing/floor change and gate changes retry at once.
	navFailActive bool
	navFailGoal   Vec3
	navFailGate   GateBlocker
	navFailReason NavFailReason
	navFailUntil  uint32
}

// newNpcBrain seeds the RNG from identity so the same spawn always replays
// the same reaction/attack delays (upstream: "the same seed gives the same
// state sequence").
func newNpcBrain(def NpcDefinition, netID uint16, spawnTick uint32) *NpcBrain {
	seed := int64(netID)<<32 ^ int64(spawnTick) ^ int64(def.MaxHealth)
	return newNpcBrainSeeded(def, netID, spawnTick, seed)
}

// newNpcBrainSeeded builds a brain with an explicit RNG seed: the spawner's
// deterministic seed for reinforcements (900001 + total*7919 in the original).
func newNpcBrainSeeded(def NpcDefinition, netID uint16, spawnTick uint32, seed int64) *NpcBrain {
	b := &NpcBrain{
		Def:           def,
		NetID:         netID,
		State:         NpcRest,
		rng:           rand.New(rand.NewSource(seed)),
		nextThinkTick: spawnTick + uint32(int(netID)%NpcThinkIntervalTicks),
		damageLedger:  make(map[uint16]uint32),
		route:         def.Route,
		routeDir:      1,
		routeVia:      -1,
		stuckTick:     spawnTick,
		planned:       npcPlanNone,
		strafeSign:    1,
	}
	// hfsm bind: _strafe_sign = 1 if rng.randi() % 2 == 0 else -1.
	if b.rng.Intn(2) != 0 {
		b.strafeSign = -1
	}
	return b
}

// ThinkInterval returns the current cadence: resting NPCs think slower
// (NpcCalmThinkInterval, the slice's calm LOD); patrolling, alert, combat
// and returning NPCs think every NpcThinkIntervalTicks (upstream
// calm_interval default = THINK_INTERVAL_TICKS; patrol needs the 6-tick
// cadence to catch the 1.2 m arrival radius at walking speed).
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
	// hfsm _think: _track_attack runs before the state dispatch. It sees the
	// action machine state left by the previous tick: when an attack ends it
	// releases the token and schedules the pause before the next attack.
	b.trackAttack(tick, self, w)
	// The plan produced by this think replaces the previous one: wantsMove
	// reflects THIS plan (walkTo / chase / circle set it), so standing still
	// to swing is not mistaken for a blocked mover by checkStuck or the
	// navigation progress detector.
	b.wantsMove = false
	b.navFollowing = false
	b.planSprint = false
	switch b.State {
	case NpcRest:
		// _think_rest: stay at the post facing the rest heading, react to
		// a threat, and start the route when the rest expires (routes of
		// 2+ points; a fixed post or a single point never patrols).
		b.planIdle(b.restYaw)
		if b.reactToThreat(tick, self, w) {
			break
		}
		if len(b.route) >= 2 && tick >= b.restUntil {
			b.enterState(NpcPatrol, tick, pos)
			b.routeVia = b.patrolVia(pos)
		}
	case NpcPatrol:
		// _think_patrol: threat first; arriving at the current point
		// advances the route, rests 180..420 ticks facing the arrival yaw
		// and enters REST; otherwise walk toward the point at
		// patrol_speed_scale.
		if b.reactToThreat(tick, self, w) {
			break
		}
		goal := b.route[b.routeIndex]
		// M6-3B.1: arrive only on the goal's floor — the horizontal radius
		// alone matched a guard on the yard directly below the walkway route
		// point (same projection, 3.3 m lower).
		if horizontalDist(pos, goal) <= NpcArriveDistance &&
			math.Abs(pos.Y-goal.Y) <= NpcSameFloorTol {
			b.advanceRoute()
			b.restUntil = tick + uint32(b.randRange(NpcPatrolRestMin, NpcPatrolRestMax))
			b.restYaw = yaw
			b.enterState(NpcRest, tick, pos)
			b.planIdle(b.restYaw)
			break
		}
		waypoint := goal
		if w != nil && w.Arena.Geometry != nil {
			// M6-3B: real navigation (path along the walkable cells; the
			// ramp/walkway are reached through their foot, never cut).
			waypoint = b.steer(goal, pos, tick, self, w)
		} else if b.routeVia >= 0 {
			// Flat model (no navigation): finish the intermediate point
			// first (see patrolVia).
			if horizontalDist(pos, b.route[b.routeVia]) <= NpcPatrolDepartDistance {
				b.routeVia += b.routeDir
				if b.routeVia < 0 || b.routeVia >= len(b.route) || b.routeVia == b.routeIndex {
					b.routeVia = -1
				}
			}
			if b.routeVia >= 0 {
				waypoint = b.route[b.routeVia]
			}
		}
		b.walkTo(waypoint, pos, b.Def.PatrolSpeedScale)
	case NpcAlert:
		// _think_alert: the known target (or a fresh sight) within the lose
		// radius keeps the reaction running; a group-alerted NPC knows where
		// the enemy is even outside its perception (receive_alert).
		target := b.alertTarget(self, pos, w)
		damaged := tick-self.LastDamagedTick <= NpcAggroWindowTicks && self.LastDamagedTick != 0
		if target == nil && !damaged {
			// Reaction aborted: nobody to fight anymore.
			b.State = NpcRest
			b.planIdle(b.restYaw)
			break
		}
		if target == nil && damaged {
			// Hit from outside the vision cone: engage anyway; the combat
			// rescore finds the attacker inside the lose radius.
			b.enterCombat(tick, pos, w)
			break
		}
		if target != nil {
			b.planYaw = yawToward(pos, target.Char.Pos)
			b.targetID = target.NetID
		}
		if damaged || tick >= b.reactionUntil {
			b.enterCombat(tick, pos, w)
		}
	case NpcCombat:
		b.thinkCombat(tick, self, w)
	case NpcReturn:
		b.thinkReturn(tick, self, w)
	}
	b.checkStuck(tick, pos, w)
	b.checkNavProgress(tick, pos, w)
}

// reactToThreat is the threat half of _think_rest / _think_patrol: an
// enemy in sight (or hearing) moves the NPC to ALERT (reaction delay) and
// to COMBAT at once when it has been damaged in the last second. Returns
// true when the calm state was left.
func (b *NpcBrain) reactToThreat(tick uint32, self *Entity, w *World) bool {
	pos := self.Char.Pos
	yaw := self.Char.Yaw
	target := b.scan(self, pos, yaw, w)
	damaged := tick-self.LastDamagedTick <= NpcAggroWindowTicks && self.LastDamagedTick != 0
	if target == nil && !damaged {
		return false
	}
	if target == nil {
		// Hit from outside the vision cone: engage anyway.
		b.enterCombat(tick, pos, w)
		return true
	}
	b.targetID = target.NetID
	if b.State != NpcAlert {
		b.resetNavProgress()
	}
	b.State = NpcAlert
	b.reactionUntil = tick + uint32(b.randRange(b.Def.ReactionMinTicks, b.Def.ReactionMaxTicks))
	b.planIdle(yawToward(pos, target.Char.Pos))
	if damaged {
		b.enterCombat(tick, pos, w)
	}
	return true
}

// enterState is the clean transition of _enter: the new state starts with
// an idle plan, no stuck history, and the think cadence rescheduled from
// the new state.
func (b *NpcBrain) enterState(state NpcState, tick uint32, pos Vec3) {
	b.State = state
	b.planMoveX, b.planMoveY = 0, 0
	b.pressButtons = 0
	b.pressUntil = 0
	b.stuckCount = 0
	b.stuckTick = tick
	b.stuckRef = pos
	b.wantsMove = false
	b.routeVia = -1
	b.clearPath()
	b.resetNavProgress()
}

// patrolVia picks the intermediate route point a patrolling guard finishes
// before heading to route[routeIndex] (the slice's replacement for the
// upstream navmesh steering, hfsm _steer):
//   - on the ramp/walkway (above the yard): the point it rested at
//     (routeIndex - routeDir after advanceRoute, at both ends of the
//     bounce) when it is still short of it — a guard that arrived up to
//     ARRIVE_DISTANCE early otherwise cuts the corner off the 2 m walkway;
//   - on the yard toward an elevated point: the first route point (the
//     ramp foot), so the ascent starts at the ramp base instead of
//     slipping under the elevated walkway slab;
//   - on the yard toward a yard point: direct.
func (b *NpcBrain) patrolVia(pos Vec3) int {
	if len(b.route) < 2 {
		return -1
	}
	if pos.Y > NpcPatrolHighY {
		if prev := b.routeIndex - b.routeDir; prev >= 0 && prev < len(b.route) &&
			horizontalDist(pos, b.route[prev]) > NpcPatrolDepartDistance {
			return prev
		}
		return -1
	}
	if b.route[b.routeIndex].Y > NpcPatrolHighY {
		return 0
	}
	return -1
}

// clearPath drops the current navigation path (the next steer recomputes
// it): state changes, stuck repaths, death/respawn and re-role.
func (b *NpcBrain) clearPath() {
	b.path = nil
	b.pathIndex = 0
	b.pathTick = 0
	// pathGoal is kept: a dropped path for the SAME goal (stuck check,
	// navigation stall) must not look like a new goal to the progress
	// detector's stall streak (M6-3C §A). enterState/beginReturn/OnRespawn
	// reset the streak explicitly.
	b.pathHasGate = false
	b.navBestDist = 0
	b.navBestTick = 0
	b.clearNavFailure()
}

func (b *NpcBrain) clearNavFailure() {
	b.navFailActive = false
	b.navFailReason = NavFailNone
	b.navFailUntil = 0
}

// navFailureBackoffActive reports whether a failed search for the same goal
// and gate state is still inside its bounded retry wait. A goal move beyond
// NpcRepathGoalDistance, a vertical change beyond NpcSameFloorTol (target
// landing or changing floor) or a gate state change returns false so the
// next steer searches again immediately.
func (b *NpcBrain) navFailureBackoffActive(tick uint32, goal Vec3, gate GateBlocker) bool {
	if !b.navFailActive || tick >= b.navFailUntil || gate != b.navFailGate {
		return false
	}
	if distance3(b.navFailGoal, goal) > NpcRepathGoalDistance {
		return false
	}
	if math.Abs(b.navFailGoal.Y-goal.Y) > NpcSameFloorTol {
		return false
	}
	return true
}

// resetNavProgress clears the navigation progress/stall state (state change
// or lifecycle reset). The stall streak belongs to one goal within one
// behaviour; a new state or life starts fresh.
func (b *NpcBrain) resetNavProgress() {
	b.navBestDist = 0
	b.navBestTick = 0
	b.navStallCount = 0
	b.clearNavFailure()
}

// steer returns the point to walk toward for `goal` from `pos` (hfsm
// _steer): direct when the goal is close and the straight line is walkable,
// otherwise through the navigation path (M6-3B). Without geometry (flat
// model) it returns the goal itself, like has_navigation() false upstream.
func (b *NpcBrain) steer(goal, pos Vec3, tick uint32, self *Entity, w *World) Vec3 {
	if w == nil || w.Arena.Geometry == nil {
		return goal
	}
	realm := 0
	if self != nil {
		realm = self.Side
	}
	gate := GateBlocker{}
	if gb := w.gateBlocker(); gb != nil {
		gate = *gb
	}
	if horizontalDist(pos, goal) < NpcDirectDistance && math.Abs(goal.Y-pos.Y) < NpcDirectMaxHeight &&
		w.navDirectOK(pos, goal, realm) {
		b.clearPath()
		b.navFollowing = false
		return goal
	}
	// Recompute when there is no path, the goal moved, the gate state
	// changed, or the path ended short of the goal. No periodic repath
	// while the goal is unchanged: a smoothed path is not prefix-stable,
	// so re-smoothing from between two waypoints sent a guard that had
	// just switched waypoints back to an earlier shortcut node (M6-3B.1
	// stacked-floor oscillation).
	goalMoved := distance3(b.pathGoal, goal) > NpcRepathGoalDistance
	need := len(b.path) == 0 || goalMoved || !b.pathHasGate || b.pathGate != gate
	if !need && b.pathIndex >= len(b.path)-1 &&
		distance3(b.path[len(b.path)-1], goal) > NpcRepathGoalDistance {
		need = true
	}
	skippedBackoff := false
	if need {
		if b.navFailureBackoffActive(tick, goal, gate) {
			w.navFailBackoffs.Add(1)
			skippedBackoff = true
		} else {
			if len(b.path) > 0 {
				w.navReplans.Add(1)
			}
			if goalMoved {
				// A new goal starts a fresh progress streak; a replan for the
				// same goal keeps the stall count so repeated failing routes
				// escalate (M6-3B.2).
				b.navStallCount = 0
			}
			path, reason := w.navPathFromNPC(self, pos, goal, realm)
			if reason != NavFailNone && reason != NavFailNoGeometry {
				delay := uint32(NpcNavFailBackoffTicks)
				if self != nil && NpcNavFailBackoffJitterTicks > 0 {
					delay += uint32(self.NetID) % uint32(NpcNavFailBackoffJitterTicks)
				}
				b.navFailActive = true
				b.navFailGoal = goal
				b.navFailGate = gate
				b.navFailReason = reason
				b.navFailUntil = tick + delay
			} else {
				b.clearNavFailure()
			}
			b.path = path
			b.pathTick = tick
			b.pathGoal = goal
			b.pathGate = gate
			b.pathHasGate = true
			// Follow the path from its snapped start node: the smoothing
			// validated node-to-node segments from that node, not lines from
			// the guard's actual position to a later shortcut node.
			b.pathIndex = 0
			b.navBestDist = 0
			b.navBestTick = tick
		}
	}
	recomputed := need && !skippedBackoff
	if len(b.path) == 0 {
		b.navFollowing = false
		return goal
	}
	// Advance to the next path node only when the straight line from the
	// CURRENT position to that node is walkable (the same walkCheck the
	// smoothing uses). A smoothed path validates node-to-node segments, not
	// segments starting anywhere inside the 0.8 m waypoint radius; switching
	// early from an offset position cut onto the ramp side and the guard
	// circled at the ramp foot forever (M6-3B.2). The guard therefore keeps
	// the ramp-foot / turn nodes until the next segment is really walkable
	// from where it stands. The node-arrival fallback (half the distance
	// travelled between two thinks at the fastest walking speed) guarantees
	// progress for a node whose outgoing grid edge is stricter under
	// walkCheck than the real floor snap.
	nodeEps := b.nodeArrivalEps()
	for b.pathIndex < len(b.path)-1 && horizontalDist(pos, b.path[b.pathIndex]) < NpcWaypointDistance &&
		math.Abs(pos.Y-b.path[b.pathIndex].Y) <= NpcSameFloorTol {
		next := b.path[b.pathIndex+1]
		if !w.navDirectOK(pos, next, realm) && horizontalDist(pos, b.path[b.pathIndex]) > nodeEps {
			break
		}
		b.pathIndex++
		b.navBestDist = 0
		b.navBestTick = tick
		if !recomputed {
			// Advancing from the snapped start node right after a recompute
			// is not real progress: the same-goal stall streak must survive
			// the replan (M6-3C §A). Real movement resets it in
			// checkNavProgress when the waypoint distance improves.
			b.navStallCount = 0
		}
	}
	if b.pathIndex >= len(b.path) {
		b.pathIndex = len(b.path) - 1
	}
	b.navFollowing = true
	return b.path[b.pathIndex]
}

// nodeArrivalEps is half the distance an NPC can travel between two think
// ticks at its fastest walking speed: a guard that walks through a node
// between two thinks is sampled within this radius of it, so an advance
// that only needs the node itself triggers reliably.
func (b *NpcBrain) nodeArrivalEps() float64 {
	eps := 0.5 * RunSpeed * b.Def.ChaseSpeedScale * float64(NpcThinkIntervalTicks) / 60.0
	if eps < 0.05 {
		eps = 0.05
	}
	return eps
}

// checkNavProgress is the lightweight navigation progress detector
// (M6-3B.2). checkStuck only sees net displacement over 90 ticks, so a
// guard that keeps moving while never approaching its current path waypoint
// (circling at a ramp side) was invisible. While a path exists and the plan
// asks to move, the distance to the current waypoint must improve by at
// least NpcNavProgressMin within NpcNavNoProgressTicks; otherwise the path
// is dropped (one bounded replan on the next steer, never an A* per tick)
// and a stall counted. NpcNavStallMax consecutive stalls without any
// waypoint advance fall back to the same bounded recovery as MAX_STUCK
// (COMBAT -> RETURN, PATROL -> skip the point, RETURN -> the existing
// RETURN teleport). Distances are measured to the current waypoint, so a
// legitimate detour that temporarily moves away from the goal is not a
// stall as long as it approaches the waypoint.
func (b *NpcBrain) checkNavProgress(tick uint32, pos Vec3, w *World) {
	if len(b.path) == 0 || b.pathIndex < 0 || b.pathIndex >= len(b.path) || !b.wantsMove || !b.navFollowing {
		b.navBestDist = 0
		return
	}
	wp := b.path[b.pathIndex]
	d := distance3(pos, wp)
	// navBestDist is the distance at the last meaningful progress (not the
	// running minimum: refining it on every small step would chase the
	// distance and never register progress).
	if b.navBestDist == 0 || d < b.navBestDist-NpcNavProgressMin {
		if b.navBestDist != 0 {
			b.navStallCount = 0 // real progress resets the stall streak
		}
		b.navBestDist = d
		b.navBestTick = tick
		return
	}
	if tick-b.navBestTick < NpcNavNoProgressTicks {
		return
	}
	b.navStallCount++
	if w != nil {
		w.navStalls.Add(1)
	}
	b.clearPath() // keeps pathGoal so the same-goal replan keeps the streak
	if b.navStallCount >= NpcNavStallMax {
		b.navStallCount = 0
		switch b.State {
		case NpcCombat:
			b.beginReturn(tick, w)
		case NpcPatrol:
			if w != nil {
				w.patrolStuck.Add(1)
			}
			b.advanceRoute()
			b.restUntil = tick + uint32(b.randRange(NpcPatrolRestMin, NpcPatrolRestMax))
			b.enterState(NpcRest, tick, pos)
		case NpcReturn:
			// The bounded RETURN recovery (teleport after MAX_STUCK) is the
			// last resort; normal reachable returns never reach it.
			b.stuckCount = NpcMaxStuck
		}
	}
}

// walkTo plans one tick's walk toward goal at speedScale of run speed
// (hfsm _walk_to): forward input, facing the goal.
func (b *NpcBrain) walkTo(goal, pos Vec3, speedScale float64) {
	b.planYaw = yawToward(pos, goal)
	b.planMoveX, b.planMoveY = 0, int8(math.Round(speedScale*127))
	b.wantsMove = true
}

// advanceRoute moves to the next point, bouncing at both ends
// (hfsm _advance_route: endpoint reversal, route of 2+ points).
func (b *NpcBrain) advanceRoute() {
	if len(b.route) < 2 {
		return
	}
	next := b.routeIndex + b.routeDir
	if next < 0 || next >= len(b.route) {
		b.routeDir = -b.routeDir
		next = b.routeIndex + b.routeDir
	}
	if next < 0 {
		next = 0
	}
	if next >= len(b.route) {
		next = len(b.route) - 1
	}
	b.routeIndex = next
}

// checkStuck is the bounded stuck detector (hfsm _check_stuck): every
// NpcStuckCheckTicks, an NPC whose plan asked to move but advanced less
// than NpcStuckMinMove is one step closer to giving up. COMBAT gives up to
// RETURN; RETURN teleports home; PATROL skips the unreachable point and
// rests (M6-3A bounded recovery — the upstream repaths through the
// navigation mesh instead, which the Go slice does not have).
func (b *NpcBrain) checkStuck(tick uint32, pos Vec3, w *World) {
	if tick-b.stuckTick < NpcStuckCheckTicks {
		return
	}
	moved := horizontalDist(pos, b.stuckRef)
	if b.wantsMove && moved < NpcStuckMinMove {
		b.stuckCount++
		// hfsm _check_stuck: _path_tick = -1000 -> the next steer recomputes.
		b.clearPath()
		if b.stuckCount >= NpcMaxStuck {
			switch b.State {
			case NpcCombat:
				b.beginReturn(tick, w)
			case NpcPatrol:
				if w != nil {
					w.patrolStuck.Add(1)
				}
				b.advanceRoute()
				b.restUntil = tick + uint32(b.randRange(NpcPatrolRestMin, NpcPatrolRestMax))
				b.enterState(NpcRest, tick, pos)
			}
		}
	} else {
		b.stuckCount = 0
	}
	b.stuckRef = pos
	b.stuckTick = tick
	// wantsMove is NOT cleared here: the plan produced by this think keeps
	// running until the next think, and the navigation progress detector's
	// 300-tick window must see it (M6-3C §A; think() resets it per plan).
}

// enterCombat transitions to COMBAT and wakes the group (group alert,
// _begin_engagement): the first attack delay is rolled and a boss shouts
// (alerts its group up to SHOUT_RADIUS) when living companions remain.
func (b *NpcBrain) enterCombat(tick uint32, pos Vec3, w *World) {
	b.State = NpcCombat
	b.resetNavProgress()
	b.stuckCount = 0
	b.stuckTick = tick
	b.stuckRef = pos
	b.wantsMove = false
	b.targetSinceTick = tick
	b.nextAttackTick = tick + uint32(b.randRange(b.Def.FirstAttackMinTicks, b.Def.FirstAttackMaxTicks))
	if w == nil {
		return
	}
	if b.targetID == 0 {
		if self := w.Entity(b.NetID); self != nil {
			if t := b.chooseTarget(self, tick, pos, w); t != nil {
				b.targetID = t.NetID
			}
		}
	}
	if b.Def.Shouts && !b.shouted {
		b.shouted = true
		if w.groupHasLivingAlly(b.NetID) {
			w.alertNpcGroup(b.NetID, b.targetID, pos, math.Max(b.Def.AlertRadius, NpcShoutRadius), tick)
		}
	}
	w.alertNpcGroup(b.NetID, b.targetID, pos, b.Def.AlertRadius, tick)
}

func (b *NpcBrain) thinkCombat(tick uint32, self *Entity, w *World) {
	pos := self.Char.Pos
	yaw := self.Char.Yaw
	post := self.SpawnPos
	target := b.chooseTarget(self, tick, pos, w)
	if target == nil {
		b.loseTarget(tick, self, w)
		return
	}
	// LOST_TARGET_TICKS: outside perception (but inside the lose radius) the
	// target is tolerated for 180 ticks before the NPC gives up.
	if b.perceives(pos, yaw, target, w) {
		b.targetSinceTick = tick
	} else if tick-b.targetSinceTick > NpcLostTargetTicks {
		b.loseTarget(tick, self, w)
		return
	}
	if target.NetID != b.targetID {
		// Target switch: the old claim is released before the new one.
		b.releaseToken(w)
		b.targetID = target.NetID
	}

	// Leash: too far from the post -> return (regenerated and immune).
	if horizontalDist(pos, post) > b.Def.LeashRadius {
		b.beginReturn(tick, w)
		return
	}

	dist := horizontalDist(pos, target.Char.Pos)
	// A target on another floor (the yard under the walkway and the walkway
	// itself share the same XZ projection) is not in melee reach: the guard
	// closes in through the navigation path (ramp) instead of swinging at
	// the floor / circling under the bridge.
	sameFloor := math.Abs(pos.Y-target.Char.Pos.Y) <= NpcSameFloorTol
	b.planYaw = yawToward(pos, target.Char.Pos)
	b.maybeCallReinforcements(tick, self, w)

	// Mid-attack (or still inside the press window): only aim and renew the
	// token (hfsm: "it only aims, and renews its token").
	if self.Combat.IsAttackAction() || tick < b.pressUntil {
		b.planMoveX, b.planMoveY = 0, 0
		if b.tokenTarget != 0 {
			w.renewNpcToken(b.tokenTarget, b.NetID, tick)
		}
		return
	}
	if action := self.Combat.Action; action == ActionStagger || action == ActionStun || action == ActionDodge {
		b.planMoveX, b.planMoveY = 0, 0
		return
	}

	weapon := self.Combat.weapon()
	if !sameFloor {
		// slice (M6-3B): the target is on another floor, not in melee reach.
		// It closes in through the navigation path (ramp) instead of
		// circling under it or swinging at the floor.
		wp := b.steer(target.Char.Pos, pos, tick, self, w)
		b.walkTo(wp, pos, b.Def.ChaseSpeedScale)
		b.planSprint = b.Def.CanSprint && dist > 8.0
		return
	}
	ready := tick >= b.nextAttackTick
	// A planned BLOCK is spent on the spot, before claiming a token (hfsm
	// _think_combat: _planned_attack() == Attack.BLOCK -> _start_block).
	if ready && b.plannedAttack() == npcAttackBlock {
		b.startBlock(tick)
		return
	}
	heavyNext := b.plannedAttack() == npcAttackHeavy || b.plannedAttack() == npcAttackSpecial
	reach := weapon.LightReach()
	if heavyNext {
		reach = weapon.HeavyReach()
	}
	hasToken := false
	if ready && sameFloor && dist <= reach+NpcTokenRequestMargin {
		if w.tryClaimNpcToken(target.NetID, b.NetID, tick) {
			b.tokenTarget = target.NetID
			hasToken = true
		}
	}
	if hasToken {
		// The attack turns the body toward its heading on the first tick (see
		// ActionMachine), so being within reach is enough.
		if dist <= reach-NpcAttackStartSlack {
			b.startAttack(tick, weapon, heavyNext)
			return
		}
		b.closeIn(target, self, pos, tick, dist, reach, w)
		return
	}
	b.circle(target, self, pos, tick, dist, w)
}

// plannedAttack is hfsm _planned_attack: the special every special_every
// attacks (captains: every third), otherwise a roll between raising the
// shield, the heavy and the light attack. Decided once and remembered until
// carried out, cancelled or replaced (never re-rolled on every thought).
func (b *NpcBrain) plannedAttack() int {
	if b.planned == npcPlanNone {
		if b.Def.SpecialEvery > 0 && (b.attacksDone+1)%b.Def.SpecialEvery == 0 {
			b.planned = npcAttackSpecial
		} else {
			roll := b.rng.Float64()
			if roll < b.Def.BlockChance {
				b.planned = npcAttackBlock
			} else if roll < b.Def.BlockChance+b.Def.HeavyChance {
				b.planned = npcAttackHeavy
			} else {
				b.planned = npcAttackLight
			}
		}
	}
	return b.planned
}

// startAttack is hfsm _start_attack: presses PRIMARY for 2 ticks (light) or
// for charge_min_ticks+1 ticks (heavy: holding turns the light into the
// weapon heavy's charge and releasing launches it), counts the attack and
// clears the plan.
func (b *NpcBrain) startAttack(tick uint32, weapon *WeaponDef, heavy bool) {
	b.pressButtons = btnPrimary
	if heavy && weapon != nil && weapon.Heavy != nil {
		b.pressUntil = tick + uint32(weapon.Heavy.ChargeMinTicks) + 1
	} else {
		b.pressUntil = tick + NpcPressTicks
	}
	b.attacksDone++
	b.planned = npcPlanNone
	b.planMoveX, b.planMoveY = 0, 0
}

// startBlock is hfsm _start_block: raises the shield for block_s ticks and
// schedules the next attack after the block and its gap.
func (b *NpcBrain) startBlock(tick uint32) {
	duration := b.randRange(b.Def.BlockTicksMin, b.Def.BlockTicksMax)
	b.pressButtons = btnBlock
	b.pressUntil = tick + uint32(duration)
	b.nextAttackTick = tick + uint32(duration) + uint32(b.gapTicks())
	b.planned = npcPlanNone
	b.planMoveX, b.planMoveY = 0, 0
}

// maybeCallReinforcements is hfsm _maybe_call_reinforcements: when the
// boss's health drops to or below the configured fraction it calls its adds
// once per life, only while another living companion of its group remains.
// Returning home and healing does not re-arm the call; only a full reset or
// a new life does (rearm_reinforcements / OnRespawn).
func (b *NpcBrain) maybeCallReinforcements(tick uint32, self *Entity, w *World) {
	if b.reinforced || b.Def.ReinforcementID == "" || b.Def.ReinforcementCount <= 0 {
		return
	}
	if float64(self.Health) > float64(self.MaxHealth)*b.Def.ReinforcementHealthFraction {
		return
	}
	b.reinforced = true
	if w == nil || !w.groupHasLivingAlly(b.NetID) {
		return
	}
	w.requestReinforcements(self, b.Def.ReinforcementID, b.Def.ReinforcementCount, tick)
}

// rearmReinforcements gives the call back (hfsm rearm_reinforcements: the
// full neutral reset of the Hollow re-arms the Captain still alive).
func (b *NpcBrain) rearmReinforcements() { b.reinforced = false }

// gapTicks is hfsm _gap_ticks: attack_gap_s * 60.
func (b *NpcBrain) gapTicks() int {
	return b.randRange(b.Def.AttackGapMinTicks, b.Def.AttackGapMaxTicks)
}

// trackAttack is hfsm _track_attack: when an attack action ends it releases
// the token and schedules the pause before the next attack.
func (b *NpcBrain) trackAttack(tick uint32, self *Entity, w *World) {
	if self.Combat.IsAttackAction() {
		b.wasAttacking = true
		return
	}
	if b.wasAttacking {
		b.wasAttacking = false
		b.releaseToken(w)
		b.nextAttackTick = tick + uint32(b.gapTicks())
	}
}

// releaseToken drops this NPC's claim and forgets its target (_release_token).
func (b *NpcBrain) releaseToken(w *World) {
	if b.tokenTarget != 0 {
		if w != nil {
			w.releaseNpcTokens(b.NetID)
		}
		b.tokenTarget = 0
	}
}

// closeIn is hfsm _close_in: closes on the target up to the reach of the
// planned attack.
func (b *NpcBrain) closeIn(target, self *Entity, pos Vec3, tick uint32, dist, reach float64, w *World) {
	if dist <= reach-NpcApproachMargin {
		b.planMoveX, b.planMoveY = 0, 0
		return
	}
	wp := b.steer(target.Char.Pos, pos, tick, self, w)
	b.walkTo(wp, pos, b.Def.ChaseSpeedScale)
	b.planSprint = b.Def.CanSprint && dist > 8.0
}

// circle is hfsm _circle: without a token it circles the target at
// circle_distance (closes in if farther, backs off if too close, strafes at
// the ring and flips direction every 120..300 ticks).
func (b *NpcBrain) circle(target, self *Entity, pos Vec3, tick uint32, dist float64, w *World) {
	if tick >= b.strafeFlipTick {
		if b.rng.Float64() < 0.5 {
			b.strafeSign = -b.strafeSign
		}
		b.strafeFlipTick = tick + uint32(b.randRange(NpcStrafeFlipMinTicks, NpcStrafeFlipMaxTicks))
	}
	ring := b.Def.CircleDistance
	b.planYaw = yawToward(pos, target.Char.Pos)
	if dist > ring+NpcCircleOuterMargin {
		wp := b.steer(target.Char.Pos, pos, tick, self, w)
		b.walkTo(wp, pos, b.Def.ChaseSpeedScale)
		b.planSprint = b.Def.CanSprint && dist > 8.0
		if dist < NpcDirectDistance+ring {
			b.planYaw = yawToward(pos, target.Char.Pos)
		}
		return
	}
	b.wantsMove = true
	if dist < ring-NpcCircleInnerMargin {
		b.planMoveX, b.planMoveY = 0, -127
	} else {
		b.planMoveX, b.planMoveY = int8(math.Round(b.strafeSign*0.6*127)), 0
	}
}

func (b *NpcBrain) thinkReturn(tick uint32, self *Entity, w *World) {
	post := self.SpawnPos
	pos := self.Char.Pos
	b.pressButtons = 0
	teleport := tick-b.returnStartTick >= NpcReturnMaxTicks || b.stuckCount >= NpcMaxStuck
	arrived := horizontalDist(pos, post) <= 1.5 && math.Abs(pos.Y-post.Y) <= NpcSameFloorTol
	if arrived || teleport {
		// Arrived (or the upstream teleport after RETURN_MAX_TICKS /
		// MAX_STUCK): home, regenerated, back to rest.
		if !arrived {
			if w != nil {
				w.npcTeleports.Add(1)
			}
			self.Char.Pos = post
			self.Char.Vel = Vec3{}
			self.Char.Grounded = true
		}
		b.arriveHome(tick, self.Char.Yaw, self)
		return
	}
	// M6-3B: walk home through the navigation path (hfsm _think_return ->
	// _walk_to -> _steer); the teleport stays only as the bounded recovery.
	wp := b.steer(post, pos, tick, self, w)
	b.walkTo(wp, pos, b.Def.ChaseSpeedScale)
}

// arriveHome is the upstream _arrive_home: regenerated at the post, the
// rest heading becomes the arrival yaw for patrolling NPCs, the next rest
// is 180..420 ticks and the state is REST (a patrolling NPC resumes its
// route from the preserved index after the rest).
func (b *NpcBrain) arriveHome(tick uint32, yaw float64, self *Entity) {
	self.Health = self.MaxHealth
	b.targetID = 0
	b.loseRadiusOverride = 0
	b.pressUntil = 0
	b.pressButtons = 0
	b.shouted = false
	if b.tokenTarget != 0 {
		b.tokenTarget = 0
	}
	if len(b.route) >= 2 {
		b.restYaw = yaw
	}
	b.restUntil = tick + uint32(b.randRange(NpcPatrolRestMin, NpcPatrolRestMax))
	b.enterState(NpcRest, tick, self.Char.Pos)
	b.planIdle(b.restYaw)
	b.nextThinkTick = tick + b.ThinkInterval()
}

// loseTarget: nobody within the lose radius. Near the post it regenerates
// and rests (then resumes its patrol after the rest), otherwise it goes
// home (beginReturn -> RETURN).
func (b *NpcBrain) loseTarget(tick uint32, self *Entity, w *World) {
	if w != nil {
		w.npcTargetLost.Add(1)
	}
	w.releaseNpcTokens(b.NetID)
	b.targetID = 0
	b.tokenTarget = 0
	b.loseRadiusOverride = 0
	pos := self.Char.Pos
	// "Near the post" also needs the post's floor: a guard on the walkway
	// above the yard post (or on the yard below it) is not home yet.
	if horizontalDist(pos, self.SpawnPos) <= b.Def.PostRadius &&
		math.Abs(pos.Y-self.SpawnPos.Y) <= NpcSameFloorTol {
		b.arriveHome(tick, self.Char.Yaw, self)
	} else {
		b.beginReturn(tick, w)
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
	b.stuckCount = 0
	b.wantsMove = false
	b.pressButtons = 0
	b.pressUntil = 0
	b.shouted = false
	b.clearPath()
	b.resetNavProgress()
}

// OnRespawn resets the brain for a spawner respawn: a fresh brain in all
// but identity (state REST facing the spawn yaw, route from its first
// point, direction +1, no rest pending, no stuck history) — so a dead
// patrolling guard resumes the route from Patrol1 (M6-3A).
func (b *NpcBrain) OnRespawn(tick uint32, spawnYaw float64) {
	b.State = NpcRest
	b.targetID = 0
	b.tokenTarget = 0
	b.loseRadiusOverride = 0
	b.pressUntil = 0
	b.pressButtons = 0
	b.planMoveX, b.planMoveY = 0, 0
	b.routeIndex = 0
	b.routeDir = 1
	b.restUntil = 0
	b.restYaw = spawnYaw
	b.stuckCount = 0
	b.stuckTick = tick
	b.wantsMove = false
	// A respawn is a new life: plan, attack count, self-heal immunity, shout
	// and the reinforcement call start over (the original spawner creates a
	// new member and brain).
	b.planned = npcPlanNone
	b.attacksDone = 0
	b.wasAttacking = false
	b.shouted = false
	b.reinforced = false
	b.strafeFlipTick = 0
	b.targetSinceTick = 0
	b.damageLedger = make(map[uint16]uint32)
	b.clearPath()
	b.resetNavProgress()
	b.nextThinkTick = tick + uint32(int(b.NetID)%NpcThinkIntervalTicks)
}

// onDeath drops the attack plan, the press window and the tokens of a dead
// NPC (unbind + _enter leaves no claim behind).
func (b *NpcBrain) onDeath(tick uint32, w *World) {
	b.pressUntil = 0
	b.pressButtons = 0
	b.planMoveX, b.planMoveY = 0, 0
	b.wasAttacking = false
	if b.tokenTarget != 0 {
		if w != nil {
			w.releaseNpcTokens(b.NetID)
		}
		b.tokenTarget = 0
	}
	b.clearPath()
}

// InputForTick materializes the current plan as this tick's input:
// hfsm next_input emits the planned buttons only while tick < press_until.
func (b *NpcBrain) InputForTick(tick uint32, self *Entity) Input {
	buttons := uint16(0)
	if tick < b.pressUntil {
		buttons = b.pressButtons
	}
	if b.planSprint {
		buttons |= btnSprint
	}
	return Input{
		Tick:    tick,
		MoveX:   b.planMoveX,
		MoveY:   b.planMoveY,
		Yaw:     quantizeYaw(b.planYaw),
		Buttons: buttons &^ btnSubstituted,
	}
}

// receiveAlert is hfsm receive_alert: a group companion warned it from afar
// (or a boss shouted). Only a resting or patrolling NPC reacts, the target
// must be a valid enemy, the reaction delay is rolled and the lose radius
// becomes at least SHOUT_RADIUS (it knows where the enemy is without seeing
// it).
func (b *NpcBrain) receiveAlert(targetID uint16, tick uint32, self *Entity, w *World) bool {
	if self.Dead || b.Def.Passive {
		return false
	}
	if b.State != NpcRest && b.State != NpcPatrol {
		return false
	}
	target := w.Entity(targetID)
	if target == nil || target.Dead || target.Type != EntityPlayer || !CanDamage(self.Side, target.Side) {
		return false
	}
	b.targetID = targetID
	b.enterState(NpcAlert, tick, self.Char.Pos)
	b.reactionUntil = tick + uint32(b.randRange(b.Def.ReactionMinTicks, b.Def.ReactionMaxTicks))
	if lr := math.Max(b.Def.LoseRadius, NpcShoutRadius); lr > b.loseRadiusOverride {
		b.loseRadiusOverride = lr
	}
	return true
}

// alertTarget is _think_alert's target check: the known target if still a
// valid enemy inside the lose radius, otherwise a fresh sight scan.
func (b *NpcBrain) alertTarget(self *Entity, pos Vec3, w *World) *Entity {
	lose := b.Def.LoseRadius
	if b.loseRadiusOverride > lose {
		lose = b.loseRadiusOverride
	}
	if b.targetID != 0 {
		if t := w.Entity(b.targetID); t != nil && !t.Dead && t.Type == EntityPlayer &&
			CanDamage(self.Side, t.Side) && horizontalDist(pos, t.Char.Pos) <= lose {
			return t
		}
	}
	return b.scan(self, pos, self.Char.Yaw, w)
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
	b.pressButtons = 0
}

// groupHasLivingAlly is NpcWorld.count_alive_in_group(group, self) > 0: the
// slice groups NPCs by the fortress they defend (siteOfDefender, "" for
// standalone NPCs) and their definition family. A captain only calls
// reinforcements while another living member of its group remains.
func (w *World) groupHasLivingAlly(netID uint16) bool {
	self := w.Entity(netID)
	if self == nil || self.Npc == nil {
		return false
	}
	site := w.siteOfDefender(netID)
	fort := ""
	if site != nil {
		fort = site.ID
	}
	for _, id := range w.order {
		if id == netID {
			continue
		}
		e := w.entities[id]
		if e.Type != EntityNpc || e.Npc == nil || e.Dead {
			continue
		}
		if e.Npc.Def.Family != self.Npc.Def.Family {
			continue
		}
		s2 := w.siteOfDefender(id)
		fort2 := ""
		if s2 != nil {
			fort2 = s2.ID
		}
		if fort2 != fort {
			continue
		}
		return true
	}
	return false
}

// --- world helpers -------------------------------------------------------------------

func horizontalDist(a, b Vec3) float64 {
	dx := a.X - b.X
	dz := a.Z - b.Z
	return math.Sqrt(dx*dx + dz*dz)
}

// distance3 is the full 3D distance (hfsm REPATH_GOAL_DISTANCE check).
func distance3(a, b Vec3) float64 {
	dx, dy, dz := a.X-b.X, a.Y-b.Y, a.Z-b.Z
	return math.Sqrt(dx*dx + dy*dy + dz*dz)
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
	// M6-3C §B: hollow.tres: weapon npc_hollow (swipe 70 / slam 160, block
	// mitigation 0.9), block_chance 0.12, attack_gap 0.7..1.4 s, family
	// hollow. Slice deviation: max_health 300 (original 2500).
	def.WeaponID = "npc_hollow"
	def.Weapon = weaponNpcHollow
	def.BlockChance = 0.12
	def.HeavyChance = 0.2
	def.BlockTicksMin = ticksOf(0.6)
	def.BlockTicksMax = ticksOf(1.1)
	def.AttackGapMinTicks = ticksOf(0.7)
	def.AttackGapMaxTicks = ticksOf(1.4)
	def.SpecialEvery = 0
	def.Shouts = false
	def.GarrisonID = "realm_guard"
	def.Family = "hollow"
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
	def.CircleDistance = 4
	def.PostRadius = 6
	def.PatrolSpeedScale = 0.4 // ford_captain.tres patrol_speed_scale
	def.RespawnTicks = math.MaxInt32
	// M6-3C §D/§E: ford_captain.tres: weapon npc_captain (sweep 110 /
	// unblockable crush 300), heavy_chance 0, block_chance 0,
	// special_every 3 (every third attack is the crush), shouts, calls two
	// hollow reinforcements at <= 50% health once per life.
	// Slice deviations: max_health 500 (original 30000), perception 18
	// (original 22), awareness 4 (original 6), lose 26 (34), leash 14 (36).
	def.WeaponID = "npc_captain"
	def.Weapon = weaponNpcCaptain
	def.HeavyChance = 0
	def.BlockChance = 0
	def.BlockTicksMin = ticksOf(0.6)
	def.BlockTicksMax = ticksOf(1.1)
	def.AttackGapMinTicks = ticksOf(0.5)
	def.AttackGapMaxTicks = ticksOf(1.0)
	def.SpecialEvery = 3
	def.Shouts = true
	def.ReinforcementID = "hollow"
	def.ReinforcementCount = 2
	def.ReinforcementHealthFraction = 0.5
	def.GarrisonID = "realm_captain"
	def.IsBoss = true
	def.Family = "hollow"
	def.ChaseSpeedScale = 0.9
	return def
}

// GarrisonGuard is the owning realm's guard (same figures as the Hollow,
// different identity so clients can tell the garrisons apart by name).
func GarrisonGuard() NpcDefinition {
	def := HollowGuard()
	def.ID = "garrison_guard"
	// M6-3C §B: realm_guard.tres: weapon npc_guard (slash 85 / bash 150,
	// block mitigation 1.0), chase 1.0, perception 20 / cone 150 /
	// awareness 5, lose 30, leash 30, block_chance 0.2, attack_gap 0.6..1.2 s,
	// family realm. Slice deviation: max_health 300 (original 2500).
	def.WeaponID = "npc_guard"
	def.Weapon = weaponNpcGuard
	def.ChaseSpeedScale = 1.0
	def.PerceptionRadius = 20
	def.PerceptionConeDeg = 150
	def.AwarenessRadius = 5
	def.LoseRadius = 30
	def.LeashRadius = 30
	def.BlockChance = 0.2
	def.HeavyChance = 0.2
	def.BlockTicksMin = ticksOf(0.6)
	def.BlockTicksMax = ticksOf(1.1)
	def.AttackGapMinTicks = ticksOf(0.6)
	def.AttackGapMaxTicks = ticksOf(1.2)
	def.SpecialEvery = 0
	def.Shouts = false
	def.ReinforcementID = ""
	def.ReinforcementCount = 0
	def.GarrisonID = ""
	def.Family = "realm"
	return def
}

// GarrisonCaptain is the owning realm's captain (the Ford Captain's figures
// under the garrison identity).
func GarrisonCaptain() NpcDefinition {
	def := FordCaptain()
	def.ID = "garrison_captain"
	// M6-3C §D/§E: realm_captain.tres: same npc_captain weapon and
	// special_every 3, no reinforcement configuration, family realm.
	def.Family = "realm"
	def.ReinforcementID = ""
	def.ReinforcementCount = 0
	def.GarrisonID = ""
	return def
}
