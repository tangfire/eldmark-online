package e2e

import (
	"encoding/json"
	"math"
	"net"
	"os"
	"testing"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/tickfire/protocol"
)

// TestPatrolLiveObserver (M6-3A §C): a REAL protocol client against a LIVE
// zone (started by scripts/m6_npc_patrol_e2e.sh with -fortress and the
// harness ticket key). It joins as a normal player (the first session, so
// it spawns inside the keep room, hidden from the garrison's sight), records
// the authoritative guard trajectories by net_id from the snapshots, and
// then drives the acceptance choreography:
//
//  1. patrol_inside_keep — stands at (-1, 1) inside the keep while both
//     guards walk their routes on the real ramp/walkway geometry; waits for
//     the GO signal file (the graphical observers are in the zone and ready).
//  2. approach_and_hold — walks out to the south route's yard point (7, 7)
//     and holds until a guard comes within 4 m (the south guard reaches its
//     patrol point P0 and engages: chase observed).
//  3. retreat_beyond_leash — retreats via (6, -6) to (-5, -5), > 15 m from
//     the south post (leash 12 m): the guard gives up, returns to its post.
//  4. watch_return_and_resume — watches the guard rest at its post and
//     resume the patrol.
//
// Gated by PATROL_LIVE_ADDR (host:port). Unset = skipped and never counted
// as a pass: the orchestrator requires the report file.
func TestPatrolLiveObserver(t *testing.T) {
	addr := os.Getenv("PATROL_LIVE_ADDR")
	if addr == "" {
		t.Skip("PATROL_LIVE_ADDR not set (the live observer runs from scripts/m6_npc_patrol_e2e.sh)")
	}
	outPath := os.Getenv("PATROL_LIVE_OUT")
	if outPath == "" {
		t.Fatal("PATROL_LIVE_OUT not set")
	}
	goPath := os.Getenv("PATROL_LIVE_GO")
	raddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		t.Fatalf("resolve %s: %v", addr, err)
	}
	b := newBotMode(t, raddr, true)
	defer b.close()
	if err := b.auth(ticketRealm(t, "char-patrol-watcher", "PatrolWatcher", "vado_gris", 1,
		time.Now().Add(300*time.Second).Unix())); err != nil {
		t.Fatalf("auth: %v", err)
	}
	w, err := b.waitWelcome(3 * time.Second)
	if err != nil {
		t.Fatalf("welcome: %v", err)
	}
	if w.ZoneID != "vado_gris" {
		t.Fatalf("welcome zone %q, want vado_gris", w.ZoneID)
	}
	if err := b.ready(); err != nil {
		t.Fatalf("ready: %v", err)
	}
	if _, err := b.waitSpawnNamed("PatrolWatcher", 3*time.Second); err != nil {
		t.Fatalf("own spawn: %v", err)
	}
	if _, err := b.waitSnapshotAfter(0, 3*time.Second); err != nil {
		t.Fatalf("first snapshot: %v", err)
	}

	// The join backlog (roster SPAWN events) names the fort's NPCs and
	// carries their spawn markers (the guard posts).
	guardNames := map[string]bool{"Hollow Guard": true, "Garrison Guard": true,
		"Ford Captain": true, "Garrison Captain": true}
	type sample struct {
		Tick uint32  `json:"tick"`
		X    float64 `json:"x"`
		Y    float64 `json:"y"`
		Z    float64 `json:"z"`
	}
	type guardTraj struct {
		NetID   uint16   `json:"net_id"`
		Name    string   `json:"name"`
		Samples []sample `json:"samples"`
	}
	traj := map[uint16]*guardTraj{}
	guardIDs := map[uint16]string{}
	waitUntil := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitUntil) {
		b.mu.Lock()
		for _, ev := range b.events {
			if ev.Kind == protocol.EventSpawn && guardNames[ev.Name] {
				guardIDs[ev.Target] = ev.Name
			}
		}
		b.mu.Unlock()
		if len(guardIDs) >= 5 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(guardIDs) < 5 {
		t.Fatalf("guard SPAWN events = %d, want 5 (4 Hollow Guards + Ford Captain): %v",
			len(guardIDs), guardIDs)
	}
	for id, name := range guardIDs {
		traj[id] = &guardTraj{NetID: id, Name: name}
	}
	type phase struct {
		Name      string  `json:"name"`
		StartTick uint32  `json:"start_tick"`
		EndTick   uint32  `json:"end_tick"`
		StartX    float64 `json:"start_x"`
		StartZ    float64 `json:"start_z"`
		EndX      float64 `json:"end_x"`
		EndZ      float64 `json:"end_z"`
	}
	var phases []phase
	var ownSamples []sample

	// record consumes a new snapshot: guard trajectories + own position.
	seen := uint64(0)
	var lastTick uint32
	var botX, botZ, lastOwnY float64
	var botHP int
	record := func() (protocol.Snapshot, bool) {
		b.mu.Lock()
		arr := b.snapArrivals
		snap := b.lastSnap
		b.mu.Unlock()
		if arr == 0 || arr == seen {
			return snap, false
		}
		seen = arr
		lastTick = snap.ServerTick
		botX, botZ = float64(snap.Own.X), float64(snap.Own.Z)
		lastOwnY = float64(snap.Own.Y)
		botHP = int(snap.Own.Health)
		ownSamples = append(ownSamples, sample{Tick: snap.ServerTick, X: botX,
			Y: float64(snap.Own.Y), Z: botZ})
		for _, rec := range snap.Entities {
			if gt, ok := traj[rec.NetID]; ok {
				gt.Samples = append(gt.Samples, sample{Tick: snap.ServerTick,
					X: float64(rec.X), Y: float64(rec.Y), Z: float64(rec.Z)})
			}
		}
		return snap, true
	}
	// drive polls snapshots and walks toward (tx,tz) when walk is true
	// (stops within 0.5 m). stop is polled every iteration; true ends the
	// loop early.
	prevInputTick := uint32(0)
	drive := func(dur time.Duration, walk bool, tx, tz float64, stop func() bool) bool {
		deadline := time.Now().Add(dur)
		for time.Now().Before(deadline) {
			record()
			var in protocol.Input
			in.Tick = lastTick + 8
			if walk && lastTick > 0 {
				dx, dz := tx-botX, tz-botZ
				if dx*dx+dz*dz > 0.5*0.5 {
					in.MoveY = 127
					in.Yaw = aimYaw(game.Vec3{X: botX, Z: botZ}, game.Vec3{X: tx, Z: tz})
				}
			}
			inputs := []protocol.Input{in}
			if prevInputTick > 0 && prevInputTick < in.Tick {
				inputs = append([]protocol.Input{{Tick: prevInputTick,
					MoveY: in.MoveY, Yaw: in.Yaw, Buttons: in.Buttons}}, inputs...)
			}
			if err := b.inputBatch(in.Tick, inputs); err == nil {
				prevInputTick = in.Tick
			}
			if stop != nil && stop() {
				return true
			}
			time.Sleep(4 * time.Millisecond)
		}
		return false
	}
	fileExists := func(p string) bool {
		if p == "" {
			return true
		}
		_, err := os.Stat(p)
		return err == nil
	}
	// same-floor trigger: a guard on the ramp/walkway above the hold point
	// is within 4 m HORIZONTALLY but on another level.
	nearGuard := func(r float64) uint16 {
		for id, gt := range traj {
			if len(gt.Samples) == 0 {
				continue
			}
			s := gt.Samples[len(gt.Samples)-1]
			if s.Tick != lastTick {
				continue
			}
			if horiz(game.Vec3{X: botX, Z: botZ}, game.Vec3{X: s.X, Z: s.Z}) < r &&
				math.Abs(s.Y-lastOwnY) < 1.5 {
				return id
			}
		}
		return 0
	}
	startPhase := func(name string) phase {
		return phase{Name: name, StartTick: lastTick, StartX: botX, StartZ: botZ}
	}
	endPhase := func(p *phase) {
		p.EndTick = lastTick
		p.EndX, p.EndZ = botX, botZ
		phases = append(phases, *p)
	}

	// Phase 1: stay inside the keep room (hidden from the garrison: the keep
	// walls block sight) while the guards walk their routes, until the
	// graphical observers are ready (GO signal) or 240 s.
	p1 := startPhase("patrol_inside_keep")
	if !drive(240*time.Second, true, -1, 1, func() bool { return fileExists(goPath) }) {
		t.Errorf("GO signal %q never appeared (observers not ready in 240 s)", goPath)
	}
	endPhase(&p1)

	// Phase 2: walk out to the south route's yard point (7, 7) and hold
	// until a guard comes within 4 m (chase observed).
	p2 := startPhase("approach_and_hold")
	var chaseGuard uint16
	got := drive(150*time.Second, true, 7, 7, func() bool {
		if id := nearGuard(4.0); id != 0 {
			chaseGuard = id
			return true
		}
		return false
	})
	endPhase(&p2)
	if !got || chaseGuard == 0 {
		t.Fatalf("no guard came within 4 m of the hold point (7, 7) in 150 s (bot at %.2f, %.2f hp=%d)",
			botX, botZ, botHP)
	}
	chaseTick := lastTick

	// Phase 3: retreat via (6, -6) (south of the keep) to (-5, -5), > 15 m
	// from the south post (12, 12), leash 12 m: the guard gives up, returns
	// to its post.
	p3 := startPhase("retreat_beyond_leash")
	drive(2500*time.Millisecond, true, 6, -6, nil)
	drive(9*time.Second, true, -5, -5, func() bool {
		dx, dz := botX-(-5), botZ-(-5)
		return dx*dx+dz*dz < 0.5*0.5
	})
	drive(1500*time.Millisecond, false, 0, 0, nil)
	endPhase(&p3)

	// Phase 4: watch the return to the post and the resumed patrol (45 s).
	p4 := startPhase("watch_return_and_resume")
	drive(45*time.Second, false, 0, 0, nil)
	endPhase(&p4)

	// --- analysis from the recorded trajectories only (snapshots) ------------
	south := []game.Vec3{{X: 7, Z: 7}, {X: 7, Z: 18.77}, {X: -12, Z: 18.77}}
	north := []game.Vec3{{X: 7, Z: -7}, {X: 7, Z: -18.77}, {X: -12, Z: -18.77}}
	visitCount := func(gt *guardTraj, pts []game.Vec3) int {
		hit := make([]bool, len(pts))
		for _, s := range gt.Samples {
			for i, p := range pts {
				if hit[i] {
					continue
				}
				if horiz(game.Vec3{X: s.X, Z: s.Z}, p) <= 1.6 {
					hit[i] = true
				}
			}
		}
		n := 0
		for _, h := range hit {
			if h {
				n++
			}
		}
		return n
	}
	// Home posts: the SPAWN events of the late-join roster carry the guard's
	// CURRENT position, not its post. The two patrolling posts are bound to
	// their scene routes (VadoGuardPosts): a guard that walked a route
	// belongs to that post; fixed posts and the captain keep their position.
	posts := game.VadoGuardPosts()
	homePost := map[uint16][2]float64{}
	for id, gt := range traj {
		var p game.Vec3
		matched := false
		for _, gp := range posts {
			if len(gp.Route) >= 2 && visitCount(gt, gp.Route) >= 1 {
				p = gp.Pos
				matched = true
				break
			}
		}
		if !matched && len(gt.Samples) > 0 {
			p = game.Vec3{X: gt.Samples[0].X, Z: gt.Samples[0].Z}
		}
		homePost[id] = [2]float64{p.X, p.Z}
	}
	southVisited, northVisited := 0, 0
	var southGuardNet, northGuardNet uint16
	walkwaySamples := map[uint16]int{}
	for id, gt := range traj {
		w := 0
		for _, s := range gt.Samples {
			if s.Y > 13.0 {
				w++
			}
		}
		walkwaySamples[id] = w
		if gt.Name != "Hollow Guard" {
			continue
		}
		if v := visitCount(gt, south); v > southVisited {
			southVisited = v
			southGuardNet = id
		}
		if v := visitCount(gt, north); v > northVisited {
			northVisited = v
			northGuardNet = id
		}
	}
	// holdTick: the first own sample at the hold point (7, 7) in phase 2.
	var holdTick uint32
	for _, s := range ownSamples {
		if s.Tick >= p2.StartTick &&
			horiz(game.Vec3{X: s.X, Z: s.Z}, game.Vec3{X: 7, Z: 7}) <= 0.6 {
			holdTick = s.Tick
			break
		}
	}
	// chased: from the moment the player stands at the hold point until the
	// end of the retreat, a guard reached the hold point (7, 7) within 4 m
	// on the SAME floor (the yard, y~10.2; a guard on the ramp/walkway above
	// does not count), i.e. it engaged the player at its patrol point and
	// followed the retreat.
	chased := false
	for _, gt := range traj {
		for _, s := range gt.Samples {
			if holdTick > 0 && s.Tick >= holdTick && s.Tick <= p3.EndTick &&
				horiz(game.Vec3{X: s.X, Z: s.Z}, game.Vec3{X: 7, Z: 7}) <= 4.0 &&
				math.Abs(s.Y-10.2) < 1.5 {
				chased = true
			}
		}
	}
	gtChase := traj[chaseGuard]
	post := homePost[chaseGuard]
	// min distance between the chased guard and the bot's own trajectory
	// over the hold + retreat window (common ticks).
	ownByTick := map[uint32][2]float64{}
	for _, s := range ownSamples {
		ownByTick[s.Tick] = [2]float64{s.X, s.Z}
	}
	chaseMinDist := 1e9
	for _, s := range gtChase.Samples {
		if s.Tick < chaseTick-120 || s.Tick > p3.EndTick {
			continue
		}
		if o, ok := ownByTick[s.Tick]; ok {
			if d := horiz(game.Vec3{X: s.X, Z: s.Z}, game.Vec3{X: o[0], Z: o[1]}); d < chaseMinDist {
				chaseMinDist = d
			}
		}
	}
	// back_at_post: after the chase began, the chased guard comes within
	// 3.0 m of its spawn post; resumed_patrol: after that it moves more than
	// 4.0 m away from the post again (leaves on its route).
	backAtPost := false
	var returnTick uint32
	for _, s := range gtChase.Samples {
		if s.Tick <= chaseTick {
			continue
		}
		if horiz(game.Vec3{X: s.X, Z: s.Z}, game.Vec3{X: post[0], Z: post[1]}) < 3.0 {
			backAtPost = true
			returnTick = s.Tick
			break
		}
	}
	resumed := false
	maxFromPostAfter := 0.0
	if backAtPost {
		for _, s := range gtChase.Samples {
			if s.Tick < returnTick {
				continue
			}
			if d := horiz(game.Vec3{X: s.X, Z: s.Z}, game.Vec3{X: post[0], Z: post[1]}); d > maxFromPostAfter {
				maxFromPostAfter = d
			}
		}
		resumed = maxFromPostAfter > 4.0
	}
	report := map[string]any{
		"observer":    "PatrolWatcher",
		"zone":        "vado_gris",
		"guards":      traj,
		"own_samples": ownSamples,
		"phases":      phases,
		"home_posts":  homePost,
		"chase_guard": chaseGuard,
		"phase_span":  map[string]any{"start_tick": ownSamples[0].Tick, "end_tick": lastTick},
		"findings": map[string]any{
			"south_route_points_visited": southVisited,
			"north_route_points_visited": northVisited,
			"south_guard_net":            southGuardNet,
			"north_guard_net":            northGuardNet,
			"walkway_samples":            walkwaySamples,
			"hold_tick":                  holdTick,
			"chased":                     chased,
			"chase_guard":                chaseGuard,
			"chase_guard_post":           post,
			"chase_min_distance":         chaseMinDist,
			"back_at_post":               backAtPost,
			"return_tick":                returnTick,
			"resumed_patrol":             resumed,
			"max_from_post_after_return": maxFromPostAfter,
		},
	}
	if raw, err := json.MarshalIndent(report, "", "  "); err == nil {
		if err := os.WriteFile(outPath, raw, 0o644); err != nil {
			t.Fatalf("write %s: %v", outPath, err)
		}
	}
	t.Logf("live observer: ticks %d..%d, guards=%d, southVisited=%d northVisited=%d chased=%v guard=%d post=(%.1f,%.1f) minDist=%.2f backAtPost=%v returnTick=%d resumed=%v maxAfter=%.2f botHP=%d",
		ownSamples[0].Tick, lastTick, len(traj), southVisited, northVisited, chased, chaseGuard,
		post[0], post[1], chaseMinDist, backAtPost, returnTick, resumed, maxFromPostAfter, botHP)
	for _, p := range phases {
		t.Logf("phase %-24s ticks %d..%d bot (%.2f,%.2f)->(%.2f,%.2f)",
			p.Name, p.StartTick, p.EndTick, p.StartX, p.StartZ, p.EndX, p.EndZ)
	}
	for id, gt := range traj {
		if len(gt.Samples) > 0 {
			a, z := gt.Samples[0], gt.Samples[len(gt.Samples)-1]
			t.Logf("guard %d %-16s samples=%d walkway=%d first=(%.2f,%.2f) last=(%.2f,%.2f) post=(%.1f,%.1f)",
				id, gt.Name, len(gt.Samples), walkwaySamples[id], a.X, a.Z, z.X, z.Z,
				homePost[id][0], homePost[id][1])
		}
	}
	if southVisited < 2 {
		t.Errorf("south route points visited = %d, want >= 2 (the south guard must walk its route)", southVisited)
	}
	if northVisited < 2 {
		t.Errorf("north route points visited = %d, want >= 2", northVisited)
	}
	if !chased {
		t.Error("no guard approached the hold point (7, 7) (chase not observed)")
	}
	if !backAtPost {
		t.Error("the chased guard did not return to its post within 3 m")
	}
	if !resumed {
		t.Errorf("the chased guard did not resume its patrol after returning (max %.2f m from post)",
			maxFromPostAfter)
	}
}
