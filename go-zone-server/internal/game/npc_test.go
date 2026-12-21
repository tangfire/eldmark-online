package game

import (
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

// npcTestWorld is the courtyard arena (FloorY=10.2, the real map plateau).
func npcTestWorld() *World { return NewWorld(VadoCourtyard()) }

func onPlateau(x, z float64) Vec3 { return Vec3{X: x, Y: 10.2, Z: z} }

// TestNpcSightAggroReachesCombatAndAttacks: a player standing inside the
// vision cone is acquired, the reaction delay (18-42 ticks) elapses, the NPC
// chases and its shared light attack damages the player — the whole upstream
// REST -> ALERT -> COMBAT chain driven through World.Step.
func TestNpcSightAggroReachesCombatAndAttacks(t *testing.T) {
	w := npcTestWorld()
	npc := w.SpawnNpc("Bandit", BanditSwordsman(), onPlateau(0, 0), 0 /* faces -Z */, 100)
	// Player 10 m ahead (yaw 0 forward = -Z).
	player := w.SpawnPlayer("P1", 1, onPlateau(0, -10), 0, 101)

	var alertTick, combatTick uint32
	for tick := uint32(100); tick < 600; tick++ {
		w.Step(tick, map[uint16]Input{})
		if npc.Npc.State == NpcAlert && alertTick == 0 {
			alertTick = tick
		}
		if npc.Npc.State == NpcCombat && alertTick != 0 && combatTick == 0 {
			combatTick = tick
		}
	}
	if alertTick == 0 {
		t.Fatal("never entered ALERT")
	}
	if combatTick == 0 {
		t.Fatal("never entered COMBAT")
	}
	// Reaction window18-42 ticks plus at most one think of slack.
	if d := combatTick - alertTick; d < 18 || d > 42+NpcThinkIntervalTicks {
		t.Fatalf("reaction delay = %d ticks, want [18, %d]", d, 42+NpcThinkIntervalTicks)
	}
	if player.Health >= 100 {
		t.Fatalf("player health = %d, want damage from the NPC attack", player.Health)
	}
	if w.AttacksStarted() == 0 {
		t.Fatal("no attack started")
	}
	// The NPC closed some distance while chasing.
	if d := horizontalDist(npc.Char.Pos, player.Char.Pos); d > 14 {
		t.Fatalf("NPC did not chase: distance = %.1f", d)
	}
	t.Logf("aggro: alert@%d combat@%d player_health=%d npc_dist=%.1f",
		alertTick, combatTick, player.Health, horizontalDist(npc.Char.Pos, player.Char.Pos))
}

// TestNpcPerceptionRadiusConeAndHearing ports the upstream perception test
// shape (slice: line of sight is always true — no occluders in the flat
// courtyard).
func TestNpcPerceptionRadiusConeAndHearing(t *testing.T) {
	w := npcTestWorld()
	npc := w.SpawnNpc("Bandit", BanditSwordsman(), onPlateau(0, 0), 0 /* faces -Z */, 100)
	player := w.SpawnPlayer("P1", 1, onPlateau(0, -5), 0, 101)
	b := npc.Npc
	pos := npc.Char.Pos
	yaw := npc.Char.Yaw

	cases := []struct {
		name string
		x, z float64
		want bool
	}{
		{"front inside radius", 0, -10, true},
		{"front beyond radius", 0, -17, false},
		{"behind outside cone", 0, 15, false},
		{"hearing behind", 0, 3, true},
		{"side outside cone", 10, 0, false},
	}
	for _, c := range cases {
		player.Char.Pos = onPlateau(c.x, c.z)
		got := b.scan(npc, pos, yaw, w) != nil
		if got != c.want {
			t.Errorf("%s (%.0f,%.0f): noticed=%v, want %v", c.name, c.x, c.z, got, c.want)
		}
	}
}

// TestNpcThinkCadence: calm NPCs think every30 ticks, engaged ones every6.
func TestNpcThinkCadence(t *testing.T) {
	def := BanditSwordsman()
	b := newNpcBrain(def, 3, 100) // phase =3
	if b.nextThinkTick != 103 {
		t.Fatalf("first think = %d, want spawn+phase = 103", b.nextThinkTick)
	}
	w := npcTestWorld()
	e := w.SpawnNpc("Bandit", def, onPlateau(0, 0), 0, 100)

	// Calm: interval30 (nobody to fight yet).
	b.Update(103, e, w)
	if b.nextThinkTick != 103+NpcCalmThinkInterval {
		t.Fatalf("calm interval = %d, want %d", b.nextThinkTick-103, NpcCalmThinkInterval)
	}
	// Engaged: interval6 (force combat with a target in range).
	w.SpawnPlayer("P1", 1, onPlateau(0, -8), 0, 101)
	b.State = NpcCombat
	b.Update(133, e, w)
	if got := b.nextThinkTick - 133; got != NpcThinkIntervalTicks {
		t.Fatalf("engaged interval = %d, want %d", got, NpcThinkIntervalTicks)
	}
	// Early Update must not think again.
	before := b.nextThinkTick
	b.Update(134, e, w)
	if b.nextThinkTick != before {
		t.Fatal("thought off-cadence")
	}
}

// TestNpcAttackTokenCapAndTTL: at most two live claims per target, expired
// claims (60 ticks) do not count.
func TestNpcAttackTokenCapAndTTL(t *testing.T) {
	w := npcTestWorld()
	if !w.tryClaimNpcToken(9, 1, 100) || !w.tryClaimNpcToken(9, 2, 101) {
		t.Fatal("first two claims must succeed")
	}
	if w.tryClaimNpcToken(9, 3, 102) {
		t.Fatal("third claim must be denied (MAX_PER_TARGET=2)")
	}
	// First claim (tick100) expires at160: only one live slot again.
	if !w.tryClaimNpcToken(9, 3, 161) {
		t.Fatal("expired claim must free its slot")
	}
	// Renewal keeps the claim alive past its original TTL: claim1 renewed at
	//150 is still live at159 (59 ticks later), so only one slot is free.
	w2 := npcTestWorld()
	w2.tryClaimNpcToken(9, 1, 100)
	w2.renewNpcToken(9, 1, 150)
	if !w2.tryClaimNpcToken(9, 2, 159) {
		t.Fatal("second slot must be free")
	}
	if w2.tryClaimNpcToken(9, 3, 159) {
		t.Fatal("renewed claim must still occupy its slot")
	}
}

// TestNpcTokensReleased: death/leash release every claim the NPC holds.
func TestNpcTokensReleased(t *testing.T) {
	w := npcTestWorld()
	w.tryClaimNpcToken(9, 1, 100)
	w.tryClaimNpcToken(9, 1, 101) // same npc twice still occupies slots
	w.releaseNpcTokens(1)
	if !w.tryClaimNpcToken(9, 2, 102) {
		t.Fatal("slots must be free after release")
	}
}

// TestNpcTargetScoringStickinessAndLedger: proximity scores, the damage
// ledger outweighs it, and stickiness keeps the current target until beaten.
func TestNpcTargetScoringStickinessAndLedger(t *testing.T) {
	w := npcTestWorld()
	npc := w.SpawnNpc("Bandit", BanditSwordsman(), onPlateau(0, 0), 0, 100)
	a := w.SpawnPlayer("A", 1, onPlateau(0, -15), 0, 101) // far
	b := w.SpawnPlayer("B", 2, onPlateau(0, -10), 0, 102) // nearer
	brain := npc.Npc
	pos := npc.Char.Pos

	got := brain.chooseTarget(npc, 200, pos, w)
	if got != b {
		t.Fatalf("nearest target chosen: got %v", got.NetID)
	}
	// B hits the NPC enough to outweigh proximity: ledger20 vs gap of4 m*4=16.
	brain.NoteDamage(b.NetID, 20, 10)
	got = brain.chooseTarget(npc, 200, pos, w)
	if got != b {
		t.Fatal("ledger must keep the attacker as the higher score")
	}
	// A becomes the current target (stickiness60) and B's ledger of50 still
	// beats A's (16*4 +60 =124 vs24*4+...): craft so B wins only with more
	// damage — here stickiness keeps A while B's ledger is small.
	brain.targetID = a.NetID
	brain.damageLedger[b.NetID] = 0
	brain.damageLedger[a.NetID] = 0
	got = brain.chooseTarget(npc, 200, pos, w)
	if got != a {
		t.Fatalf("stickiness must keep the current target: got %v", got.NetID)
	}
	brain.damageLedger[b.NetID] = 200
	got = brain.chooseTarget(npc, 200, pos, w)
	if got != b {
		t.Fatal("a big ledger must override stickiness")
	}
	// Beyond the lose radius nobody is chosen.
	b.Char.Pos = onPlateau(0, -40)
	got = brain.chooseTarget(npc, 200, pos, w)
	if got != nil && got.NetID == b.NetID {
		t.Fatal("target beyond lose radius must be dropped")
	}
}

// TestNpcLeashReturnRegeneratedAndImmune: past the leash the NPC goes home,
// takes no damage on the way and arrives healed and back at rest.
func TestNpcLeashReturnRegeneratedAndImmune(t *testing.T) {
	w := npcTestWorld()
	npc := w.SpawnNpc("Bandit", BanditSwordsman(), onPlateau(0, 0), 0, 100)
	// The player stays inside the NPC's lose radius while the NPC itself is
	// past the leash from its post.
	player := w.SpawnPlayer("P1", 1, onPlateau(33, -10), 0, 101)

	// Force the engaged state with the player inside every radius.
	npc.Npc.State = NpcCombat
	npc.Npc.targetID = player.NetID
	npc.Npc.targetSinceTick = 200
	// Move the NPC beyond the leash (32 m) while the player stays close.
	npc.Char.Pos = onPlateau(33, 0)
	w.Tick = 200
	npc.Npc.thinkCombat(200, npc, w)
	if npc.Npc.State != NpcReturn {
		t.Fatalf("state = %v, want RETURN past the leash", npc.Npc.State)
	}

	// Immune on the way home.
	healthBefore := npc.Health
	w.applyHit(player, npc, LightCombo[0], 201)
	if npc.Health != healthBefore {
		t.Fatalf("health changed while returning: %d -> %d", healthBefore, npc.Health)
	}

	// Walk home: arrive at the post -> rest, full heal.
	npc.Char.Pos = onPlateau(1, 0)
	w.Tick = 260
	npc.Npc.thinkReturn(260, npc, w)
	if npc.Npc.State != NpcRest {
		t.Fatalf("state = %v, want REST after arrival", npc.Npc.State)
	}
	if npc.Health != npc.MaxHealth {
		t.Fatalf("health = %d, want full heal %d", npc.Health, npc.MaxHealth)
	}
}

// TestNpcDamagedOutsideConeEngages: a hit from behind (outside the vision
// cone) still pushes a resting NPC into combat — the attacker is found by the
// lose-radius rescore, not by sight.
func TestNpcDamagedOutsideConeEngages(t *testing.T) {
	w := npcTestWorld()
	npc := w.SpawnNpc("Bandit", BanditSwordsman(), onPlateau(0, 0), 0 /* faces -Z */, 100)
	player := w.SpawnPlayer("P1", 1, onPlateau(0, 10) /* behind */, 0, 101)
	// Prove sight alone would miss it.
	if npc.Npc.scan(npc, npc.Char.Pos, npc.Char.Yaw, w) != nil {
		t.Fatal("player must be outside perception for this test")
	}
	w.applyHit(player, npc, LightCombo[0], 150)
	if npc.Npc.State == NpcCombat {
		t.Fatal("state must not change inside applyHit itself")
	}
	npc.Npc.nextThinkTick = 151
	npc.Npc.Update(151, npc, w)
	if npc.Npc.State != NpcCombat {
		t.Fatalf("state = %v, want COMBAT after being hit outside the cone", npc.Npc.State)
	}
}

// TestNpcRespawnAtExactTick: death schedules respawn_base ticks later; the
// NPC comes back at its post with full health and a RESPAWN event.
func TestNpcRespawnAtExactTick(t *testing.T) {
	w := npcTestWorld()
	def := BanditSwordsman()
	def.RespawnTicks = 60
	npc := w.SpawnNpc("Bandit", def, onPlateau(0, 0), 0, 100)
	player := w.SpawnPlayer("P1", 1, onPlateau(0, -10), 0, 101)

	npc.Health = 1
	w.applyHit(player, npc, LightCombo[0], 500)
	if !npc.Dead {
		t.Fatal("NPC must be dead")
	}
	if npc.RespawnTick != 500+60 {
		t.Fatalf("respawn tick = %d, want %d", npc.RespawnTick, 560)
	}
	// One tick before: still dead.
	w.Step(559, map[uint16]Input{})
	if !npc.Dead {
		t.Fatal("respawned early")
	}
	w.Step(560, map[uint16]Input{})
	if npc.Dead || npc.Health != npc.MaxHealth {
		t.Fatalf("after respawn: dead=%v health=%d", npc.Dead, npc.Health)
	}
	if npc.Char.Pos != npc.SpawnPos {
		t.Fatalf("respawn pos = %v, want post %v", npc.Char.Pos, npc.SpawnPos)
	}
	if npc.Npc.State != NpcRest {
		t.Fatalf("state after respawn = %v, want REST", npc.Npc.State)
	}
	found := false
	for _, e := range w.DrainEvents() {
		if e.Kind == protocol.EventRespawn && e.Target == npc.NetID {
			found = true
		}
	}
	if !found {
		t.Fatal("no RESPAWN event emitted")
	}
}

// TestNpcGroupAlertWakesNearbyMembers: engaging wakes resting NPCs of the
// group inside alert_radius (15 m for the bandit) and nobody farther.
func TestNpcGroupAlertWakesNearbyMembers(t *testing.T) {
	w := npcTestWorld()
	def := BanditSwordsman()
	first := w.SpawnNpc("Bandit", def, onPlateau(0, 0), 0, 100)
	near := w.SpawnNpc("Bandit", def, onPlateau(6, 0), 0, 101)  //6 m away
	far := w.SpawnNpc("Bandit", def, onPlateau(14, 14), 0, 102) // ~19.8 m

	first.Npc.enterCombat(300, first.Char.Pos, w)
	if near.Npc.State != NpcAlert {
		t.Fatalf("near member state = %v, want ALERT", near.Npc.State)
	}
	if far.Npc.State != NpcRest {
		t.Fatalf("far member state = %v, want REST", far.Npc.State)
	}
}

// TestNpcDeterministicDelays: the same spawn identity replays the same
// reaction/attack RNG sequence (upstream seed test).
func TestNpcDeterministicDelays(t *testing.T) {
	def := BanditSwordsman()
	a := newNpcBrain(def, 7, 500)
	b := newNpcBrain(def, 7, 500)
	for i := 0; i < 20; i++ {
		ra, rb := a.randRange(18, 42), b.randRange(18, 42)
		if ra != rb {
			t.Fatalf("divergent RNG at %d: %d != %d", i, ra, rb)
		}
	}
}
