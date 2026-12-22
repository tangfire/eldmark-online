package e2e

import (
	"encoding/json"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/tickfire/protocol"
)

// npcDebugJSON mirrors game.NpcDebugSnapshot (the /debug/npcs payload).
type npcDebugJSON struct {
	Tick uint32 `json:"tick"`
	NPCs []struct {
		NetID      uint16     `json:"net_id"`
		Name       string     `json:"name"`
		State      uint8      `json:"state"`
		TargetID   uint16     `json:"target_id"`
		RouteIndex int        `json:"route_index"`
		StuckCount int        `json:"stuck_count"`
		PathLen    int        `json:"path_len"`
		Pos        [3]float64 `json:"pos"`
		Dead       bool       `json:"dead"`
	} `json:"npcs"`
	Teleports   uint64 `json:"teleports"`
	PatrolStuck uint64 `json:"patrol_stuck"`
	NavSearches uint64 `json:"nav_searches"`
	NavFailures uint64 `json:"nav_failures"`
	NavReplans  uint64 `json:"nav_replans"`
	NavStalls   uint64 `json:"nav_stalls"`
}

// TestPatrolLiveObserver (M6-3A §C, extended M6-3B): a REAL protocol client
// against a LIVE zone (started by scripts/m6_npc_patrol_e2e.sh with
// -fortress, -npc-debug and the harness ticket key). It joins as a normal
// player (the first session, so it spawns inside the keep room, hidden from
// the garrison's sight), records the authoritative guard trajectories by
// net_id from the snapshots, polls the server's NPC brain states
// (/debug/npcs: the server-side state machine and target ids), and drives
// the acceptance choreography:
//
//  1. patrol_inside_keep — stands at (-1, 1) inside the keep while both
//     guards walk their routes on the real ramp/walkway geometry; waits for
//     the GO signal file (the graphical observers are in the zone and ready).
//  2. approach_and_hold — walks out to the south route's yard point (7, 7)
//     and holds until a guard comes within 4 m on the same floor.
//  3. retreat_beyond_leash — retreats via (6, -6) to (-5, -5), beyond the
//     south post's 12 m leash: the guard gives up, returns to its post.
//  4. watch_return_and_resume — watches the guard rest at its post and
//     resume the patrol.
//
// The report carries the raw trajectories, the server state transitions,
// the guard lifecycle events and the findings the cross-check script
// (scripts/m6_npc_patrol_check.py) validates against the graphical clients.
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
	debugURL := os.Getenv("PATROL_LIVE_DEBUG_URL")
	runID := os.Getenv("PATROL_LIVE_RUN_ID")
	statusURL := os.Getenv("PATROL_LIVE_STATUS_URL")
	if statusURL == "" && debugURL != "" {
		statusURL = strings.TrimSuffix(debugURL, "/debug/npcs") + "/status"
	}
	// zoneStatus is the /status identity record: run id, process instance id
	// (boot-unique), build version and zone. The cross-check script matches
	// the final metrics scrape and both graphical observers against it.
	type zoneStatus struct {
		ZoneID     string `json:"zone_id"`
		RunID      string `json:"run_id"`
		InstanceID string `json:"instance_id"`
		Version    string `json:"version"`
		Tick       uint32 `json:"tick"`
	}
	statusClient := &http.Client{Timeout: 500 * time.Millisecond}
	fetchStatus := func() zoneStatus {
		var st zoneStatus
		if statusURL == "" {
			return st
		}
		resp, err := statusClient.Get(statusURL)
		if err != nil {
			return st
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return st
		}
		_ = json.NewDecoder(resp.Body).Decode(&st)
		return st
	}
	stStart := fetchStatus()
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
	ownSpawn, err := b.waitSpawnNamed("PatrolWatcher", 3*time.Second)
	if err != nil {
		t.Fatalf("own spawn: %v", err)
	}
	ownNet := ownSpawn.Target
	if _, err := b.waitSnapshotAfter(0, 3*time.Second); err != nil {
		t.Fatalf("first snapshot: %v", err)
	}

	// The join backlog (roster SPAWN events) names the fort's NPCs.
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

	// --- server NPC state polling (/debug/npcs) --------------------------------
	type npcStateRec struct {
		Tick       uint32  `json:"tick"`
		NetID      uint16  `json:"net_id"`
		State      uint8   `json:"state"`
		Target     uint16  `json:"target_id"`
		RouteIndex int     `json:"route_index"`
		Stuck      int     `json:"stuck_count"`
		PathLen    int     `json:"path_len"`
		X          float64 `json:"x"`
		Y          float64 `json:"y"`
		Z          float64 `json:"z"`
	}
	var npcStates []npcStateRec
	type lastState struct {
		state, target uint8
		route         int
	}
	lastSeen := map[uint16]lastState{}
	// latest server-side (state, target) per guard, from the debug poll:
	// the hold trigger only fires for a guard the server has engaged with
	// THIS observer (ALERT/COMBAT, target == own net id), so a guard that
	// merely walks past the hold point cannot trigger the choreography.
	type dbgNow struct{ state, target uint8 }
	liveState := map[uint16]dbgNow{}
	var dbgCounters = map[string]uint64{}
	dbgClient := &http.Client{Timeout: 400 * time.Millisecond}
	lastPoll := time.Time{}
	pollDebug := func(force bool) {
		if debugURL == "" {
			return
		}
		if !force && time.Since(lastPoll) < 80*time.Millisecond {
			return
		}
		lastPoll = time.Now()
		resp, err := dbgClient.Get(debugURL)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return
		}
		var snap npcDebugJSON
		if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
			return
		}
		for _, n := range snap.NPCs {
			liveState[n.NetID] = dbgNow{state: n.State, target: uint8(n.TargetID & 0xFF)}
			ls, ok := lastSeen[n.NetID]
			if !ok || ls.state != n.State || ls.target != uint8(n.TargetID&0xFF) || ls.route != n.RouteIndex {
				npcStates = append(npcStates, npcStateRec{Tick: snap.Tick, NetID: n.NetID, State: n.State,
					Target: n.TargetID, RouteIndex: n.RouteIndex, Stuck: n.StuckCount, PathLen: n.PathLen,
					X: n.Pos[0], Y: n.Pos[1], Z: n.Pos[2]})
				lastSeen[n.NetID] = lastState{state: n.State, target: uint8(n.TargetID & 0xFF), route: n.RouteIndex}
			}
		}
		dbgCounters["tick"] = uint64(snap.Tick)
		dbgCounters["teleports"] = snap.Teleports
		dbgCounters["patrol_stuck"] = snap.PatrolStuck
		dbgCounters["nav_searches"] = snap.NavSearches
		dbgCounters["nav_failures"] = snap.NavFailures
		dbgCounters["nav_replans"] = snap.NavReplans
		dbgCounters["nav_stalls"] = snap.NavStalls
	}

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
			Y: lastOwnY, Z: botZ})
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
			pollDebug(false)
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
	// is within 4 m HORIZONTALLY but on another level. With the debug
	// endpoint the guard must also be engaged with THIS observer on the
	// server (ALERT/COMBAT, target == own net id).
	nearGuard := func(r float64) uint16 {
		for id, gt := range traj {
			if len(gt.Samples) == 0 {
				continue
			}
			s := gt.Samples[len(gt.Samples)-1]
			if s.Tick != lastTick {
				continue
			}
			if horiz(game.Vec3{X: botX, Z: botZ}, game.Vec3{X: s.X, Z: s.Z}) >= r ||
				math.Abs(s.Y-lastOwnY) >= 1.5 {
				continue
			}
			if debugURL != "" {
				st, ok := liveState[id]
				if !ok || (st.state != 2 && st.state != 3) || uint16(st.target) != ownNet {
					continue
				}
			}
			return id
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
	// until a guard comes within 4 m on the same floor. The trigger only
	// fires once the observer stands AT the hold point: a guard brushing
	// past the approach path is not the choreography.
	p2 := startPhase("approach_and_hold")
	var chaseGuard uint16
	got := drive(150*time.Second, true, 7, 7, func() bool {
		dx, dz := botX-7, botZ-7
		if dx*dx+dz*dz > 0.6*0.6 {
			return false
		}
		if id := nearGuard(4.0); id != 0 {
			chaseGuard = id
			return true
		}
		return false
	})
	endPhase(&p2)
	pollDebug(true)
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

	// Phase 4: watch the return to the post and the resumed patrol (45 s;
	// PATROL_LIVE_WATCH_S extends it, e.g. 90 s for the control group where
	// the live observer joins last and the record must still cover a full
	// patrol cycle of both routes).
	watchS := 45
	if v := os.Getenv("PATROL_LIVE_WATCH_S"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 300 {
			watchS = n
		}
	}
	p4 := startPhase("watch_return_and_resume")
	drive(time.Duration(watchS)*time.Second, false, 0, 0, nil)
	endPhase(&p4)
	pollDebug(true)

	// --- analysis ---------------------------------------------------------------
	south := []game.Vec3{{X: 7, Z: 7}, {X: 7, Z: 18.77}, {X: -12, Z: 18.77}}
	north := []game.Vec3{{X: 7, Z: -7}, {X: 7, Z: -18.77}, {X: -12, Z: -18.77}}
	// expected surface heights along each route (yard point on the ground,
	// the two walkway points on the walkway top 13.55)
	routeHeights := []float64{10.2, 13.55, 13.55}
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
	type routeVisit struct {
		Point int     `json:"point"`
		Tick  uint32  `json:"tick"`
		X     float64 `json:"x"`
		Y     float64 `json:"y"`
		Z     float64 `json:"z"`
	}
	// routeVisits returns the sequence of distinct route point visits of one
	// guard: a sample within 1.6 m horizontally of point i AND on the
	// expected surface height (yard point ~10.2, walkway points ~13.55).
	routeVisits := func(gt *guardTraj, pts []game.Vec3) []routeVisit {
		var out []routeVisit
		last := -1
		for _, s := range gt.Samples {
			for i, p := range pts {
				if i == last {
					continue
				}
				if horiz(game.Vec3{X: s.X, Z: s.Z}, p) <= 1.6 && math.Abs(s.Y-routeHeights[i]) <= 0.6 {
					out = append(out, routeVisit{Point: i, Tick: s.Tick, X: s.X, Y: s.Y, Z: s.Z})
					last = i
					break
				}
			}
		}
		return out
	}
	// patternCovered reports whether seq contains the bounce pattern
	// [0,1,2,1] or [2,1,0,1] as a contiguous run (all three points, the
	// endpoint reversal and the return leg).
	patternCovered := func(seq []routeVisit) bool {
		pts := make([]int, len(seq))
		for i, v := range seq {
			pts[i] = v.Point
		}
		for i := 0; i+4 <= len(pts); i++ {
			w := pts[i : i+4]
			if (w[0] == 0 && w[1] == 1 && w[2] == 2 && w[3] == 1) ||
				(w[0] == 2 && w[1] == 1 && w[2] == 0 && w[3] == 1) {
				return true
			}
		}
		return false
	}
	posts := game.VadoGuardPosts()
	homePost := map[uint16][2]float64{}
	routeOf := map[uint16]string{}
	for id, gt := range traj {
		var p game.Vec3
		matched := false
		for _, gp := range posts {
			if len(gp.Route) >= 2 && visitCount(gt, gp.Route) >= 1 {
				p = gp.Pos
				matched = true
				routeOf[id] = gp.RouteName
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
	routeVisitsByGuard := map[uint16][]routeVisit{}
	southCovered, northCovered := false, false
	var southRouteGuard, northRouteGuard uint16
	for id, gt := range traj {
		ws := 0
		for _, s := range gt.Samples {
			if s.Y > 13.0 {
				ws++
			}
		}
		walkwaySamples[id] = ws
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
		// route specific to this guard's post (hollow_north / hollow_south)
		switch routeOf[id] {
		case "hollow_south":
			rv := routeVisits(gt, south)
			routeVisitsByGuard[id] = rv
			if patternCovered(rv) {
				southCovered = true
				southRouteGuard = id
			}
		case "hollow_north":
			rv := routeVisits(gt, north)
			routeVisitsByGuard[id] = rv
			if patternCovered(rv) {
				northCovered = true
				northRouteGuard = id
			}
		}
	}
	// fixed posts: guards whose post is not one of the two patrolling posts
	// must stay at their post the whole observation.
	patrolPosts := map[[2]float64]bool{}
	for _, gp := range posts {
		if len(gp.Route) >= 2 {
			patrolPosts[[2]float64{gp.Pos.X, gp.Pos.Z}] = true
		}
	}
	fixedDrift := map[uint16]float64{}
	for id, gt := range traj {
		if patrolPosts[homePost[id]] {
			continue
		}
		maxD := 0.0
		for _, s := range gt.Samples {
			if d := horiz(game.Vec3{X: s.X, Z: s.Z}, game.Vec3{X: homePost[id][0], Z: homePost[id][1]}); d > maxD {
				maxD = d
			}
		}
		fixedDrift[id] = maxD
	}
	// jumps: consecutive samples (tick gap <= 6) whose horizontal step
	// exceeds the maximum walk/run speed (chase 0.85 * 5 m/s) + tolerance.
	type jumpRec struct {
		Tick  uint32  `json:"tick"`
		Prev  uint32  `json:"prev_tick"`
		Step  float64 `json:"step"`
		FromX float64 `json:"from_x"`
		FromZ float64 `json:"from_z"`
		ToX   float64 `json:"to_x"`
		ToZ   float64 `json:"to_z"`
	}
	var jumps []jumpRec
	for id, gt := range traj {
		for i := 1; i < len(gt.Samples); i++ {
			a, c := gt.Samples[i-1], gt.Samples[i]
			dt := c.Tick - a.Tick
			if dt == 0 || dt > 6 {
				continue
			}
			allowed := 4.6*(float64(dt)/60.0) + 0.06
			if d := horiz(game.Vec3{X: a.X, Z: a.Z}, game.Vec3{X: c.X, Z: c.Z}); d > allowed {
				jumps = append(jumps, jumpRec{Tick: c.Tick, Prev: a.Tick, Step: d,
					FromX: a.X, FromZ: a.Z, ToX: c.X, ToZ: c.Z})
				_ = id
			}
		}
	}
	// guard lifecycle events from the protocol stream (death/respawn/spawn/
	// despawn): the cross-check script classifies jumps against these.
	type lifeEvent struct {
		Tick   uint32 `json:"tick"`
		Kind   uint8  `json:"kind"`
		Target uint16 `json:"target"`
		Name   string `json:"name"`
	}
	var lifecycle []lifeEvent
	b.mu.Lock()
	for _, ev := range b.events {
		if _, ok := traj[ev.Target]; !ok {
			continue
		}
		if ev.Kind == protocol.EventDeath || ev.Kind == protocol.EventRespawn ||
			ev.Kind == protocol.EventSpawn || ev.Kind == protocol.EventDespawn {
			lifecycle = append(lifecycle, lifeEvent{Tick: ev.Tick, Kind: ev.Kind, Target: ev.Target, Name: ev.Name})
		}
	}
	b.mu.Unlock()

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
	// 3.0 m of its post; resumed_patrol: after that it moves more than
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
	// server-side state machine (from /debug/npcs): the SAME guard must have
	// entered COMBAT/ALERT with target_id == this client's net id, then
	// RETURN, then REST at its post and PATROL again, in that order.
	const (
		stateRest   = 0
		statePatrol = 1
		stateAlert  = 2
		stateCombat = 3
		stateReturn = 4
	)
	serverAlert, serverCombat := false, false
	serverReturn, serverHome, serverResume := false, false, false
	var tCombat, tReturn, tHome, tResume uint32
	var chaseSeq []npcStateRec
	for _, rec := range npcStates {
		if rec.NetID == chaseGuard {
			chaseSeq = append(chaseSeq, rec)
		}
	}
	guardByTick := map[uint32][2]float64{}
	for _, sm := range gtChase.Samples {
		guardByTick[sm.Tick] = [2]float64{sm.X, sm.Z}
	}
	// episode distance: minimum horizontal distance between the guard and
	// the observer's own trajectory over [t_combat, t_return + 60 ticks]
	episodeMinDist := func(tCombatRec uint32, retTick uint32) float64 {
		md := 1e9
		for t, g := range guardByTick {
			if t < tCombatRec-6 || t > retTick+60 {
				continue
			}
			if o, ok := ownByTick[t]; ok {
				if d := horiz(game.Vec3{X: g[0], Z: g[1]}, game.Vec3{X: o[0], Z: o[1]}); d < md {
					md = d
				}
			}
		}
		return md
	}
	// The COMBAT episode that counts is one where the guard actually got
	// close to the observer while chasing (an aggro from beyond the leash
	// that immediately leashes is a different episode).
	chooseCombatAt := func(idx int) {
		rec := chaseSeq[idx]
		serverCombat = true
		tCombat = rec.Tick
		for _, r := range chaseSeq {
			if r.Tick <= tCombat {
				continue
			}
			switch r.State {
			case stateReturn:
				if !serverReturn {
					serverReturn = true
					tReturn = r.Tick
				}
			case stateRest:
				if serverReturn && !serverHome {
					serverHome = true
					tHome = r.Tick
				}
			case statePatrol:
				if serverHome && !serverResume {
					serverResume = true
					tResume = r.Tick
				}
			}
		}
	}
	for i, rec := range chaseSeq {
		if rec.State == stateAlert && rec.Target == ownNet && !serverCombat {
			serverAlert = true
		}
		if rec.State != stateCombat || rec.Target != ownNet || serverCombat {
			continue
		}
		retTick := uint32(0)
		for _, r := range chaseSeq[i+1:] {
			if r.State == stateReturn {
				retTick = r.Tick
				break
			}
		}
		if retTick == 0 {
			retTick = rec.Tick + 600
		}
		if episodeMinDist(rec.Tick, retTick) <= 4.0 {
			chooseCombatAt(i)
		}
	}
	stEnd := fetchStatus()
	if statusURL != "" {
		if stStart.InstanceID == "" {
			t.Errorf("/status %s returned no instance_id (cannot bind the run to the zone process)", statusURL)
		}
		if stStart.InstanceID != "" && stEnd.InstanceID != stStart.InstanceID {
			t.Errorf("zone instance changed during the run: %q -> %q", stStart.InstanceID, stEnd.InstanceID)
		}
		if runID != "" && stStart.RunID != runID {
			t.Errorf("zone run_id = %q, want %q", stStart.RunID, runID)
		}
		if stStart.ZoneID != "vado_gris" {
			t.Errorf("zone status zone_id = %q, want vado_gris", stStart.ZoneID)
		}
	}
	report := map[string]any{
		"observer":      "PatrolWatcher",
		"role":          "npc_observe_live",
		"device_id":     "protocol-live-observer",
		"display_name":  "PatrolWatcher",
		"character":     "PatrolWatcher",
		"run_id":        runID,
		"zone":          "vado_gris",
		"instance_id":   stStart.InstanceID,
		"build_version": stStart.Version,
		"zone_status": map[string]any{
			"zone_id": stStart.ZoneID, "run_id": stStart.RunID,
			"instance_id": stStart.InstanceID, "version": stStart.Version,
			"tick_start": stStart.Tick, "tick_end": stEnd.Tick,
		},
		"own_net":         ownNet,
		"guards":          traj,
		"own_samples":     ownSamples,
		"phases":          phases,
		"home_posts":      homePost,
		"route_of":        routeOf,
		"route_visits":    routeVisitsByGuard,
		"npc_states":      npcStates,
		"events":          lifecycle,
		"jumps":           jumps,
		"chase_guard":     chaseGuard,
		"phase_span":      map[string]any{"start_tick": ownSamples[0].Tick, "end_tick": lastTick},
		"server_counters": dbgCounters,
		"findings": map[string]any{
			"south_route_points_visited": southVisited,
			"north_route_points_visited": northVisited,
			"south_guard_net":            southGuardNet,
			"north_guard_net":            northGuardNet,
			"south_route_covered":        southCovered,
			"north_route_covered":        northCovered,
			"south_route_guard":          southRouteGuard,
			"north_route_guard":          northRouteGuard,
			"walkway_samples":            walkwaySamples,
			"fixed_post_drift":           fixedDrift,
			"jumps":                      len(jumps),
			"hold_tick":                  holdTick,
			"chased":                     chased,
			"chase_guard":                chaseGuard,
			"chase_target_net":           ownNet,
			"chase_guard_post":           post,
			"chase_min_distance":         chaseMinDist,
			"back_at_post":               backAtPost,
			"return_tick":                returnTick,
			"resumed_patrol":             resumed,
			"max_from_post_after_return": maxFromPostAfter,
			"server_alert":               serverAlert,
			"server_combat":              serverCombat,
			"server_return":              serverReturn,
			"server_home":                serverHome,
			"server_resume":              serverResume,
			"server_ticks":               map[string]any{"combat": tCombat, "return": tReturn, "home": tHome, "resume": tResume},
			"server_teleports":           dbgCounters["teleports"],
			"server_patrol_stuck":        dbgCounters["patrol_stuck"],
			"nav_searches":               dbgCounters["nav_searches"],
			"nav_failures":               dbgCounters["nav_failures"],
			"nav_replans":                dbgCounters["nav_replans"],
			"nav_stalls":                 dbgCounters["nav_stalls"],
		},
	}
	if raw, err := json.MarshalIndent(report, "", "  "); err == nil {
		if err := os.WriteFile(outPath, raw, 0o644); err != nil {
			t.Fatalf("write %s: %v", outPath, err)
		}
	}
	t.Logf("live observer: ticks %d..%d, guards=%d, southVisited=%d northVisited=%d covered=%v/%v chased=%v guard=%d post=(%.1f,%.1f) minDist=%.2f backAtPost=%v returnTick=%d resumed=%v maxAfter=%.2f jumps=%d botHP=%d",
		ownSamples[0].Tick, lastTick, len(traj), southVisited, northVisited, southCovered, northCovered, chased, chaseGuard,
		post[0], post[1], chaseMinDist, backAtPost, returnTick, resumed, maxFromPostAfter, len(jumps), botHP)
	t.Logf("server states: alert=%v combat=%v(target=%d) return=%v home=%v resume=%v ticks=%d/%d/%d/%d counters=%v",
		serverAlert, serverCombat, ownNet, serverReturn, serverHome, serverResume, tCombat, tReturn, tHome, tResume, dbgCounters)
	for _, p := range phases {
		t.Logf("phase %-24s ticks %d..%d bot (%.2f,%.2f)->(%.2f,%.2f)",
			p.Name, p.StartTick, p.EndTick, p.StartX, p.StartZ, p.EndX, p.EndZ)
	}
	for id, gt := range traj {
		if len(gt.Samples) > 0 {
			a, z := gt.Samples[0], gt.Samples[len(gt.Samples)-1]
			t.Logf("guard %d %-16s samples=%d walkway=%d route=%s visits=%d post=(%.1f,%.1f) drift=%.2f last=(%.2f,%.2f)",
				id, gt.Name, len(gt.Samples), walkwaySamples[id], routeOf[id], len(routeVisitsByGuard[id]),
				homePost[id][0], homePost[id][1], fixedDrift[id], z.X, z.Z)
			_ = a
		}
	}
	if len(jumps) != 0 || dbgCounters["teleports"] != 0 {
		t.Errorf("position jumps=%d server teleports=%d, want 0", len(jumps), dbgCounters["teleports"])
	}
	if dbgCounters["patrol_stuck"] != 0 {
		t.Errorf("server patrol stuck events=%d, want 0", dbgCounters["patrol_stuck"])
	}
	if dbgCounters["nav_stalls"] != 0 {
		t.Errorf("server navigation progress stalls=%d, want 0", dbgCounters["nav_stalls"])
	}
	if debugURL != "" && dbgCounters["nav_searches"] == 0 {
		t.Errorf("no navigation search recorded on the server (nav_searches=0)")
	}
	for id, d := range fixedDrift {
		if d > 1.5 {
			t.Errorf("fixed-post guard %d drifted %.2f m from its post, want <= 1.5", id, d)
		}
	}
	if !southCovered {
		t.Errorf("south route not covered (needs points 0,1,2,1 or 2,1,0,1 on the right heights): visits=%v", routeVisitsByGuard)
	}
	if !northCovered {
		t.Errorf("north route not covered (needs points 0,1,2,1 or 2,1,0,1 on the right heights): visits=%v", routeVisitsByGuard)
	}
	if !chased {
		t.Error("no guard approached the hold point (7, 7) on the same floor (chase not observed)")
	}
	if debugURL != "" && !serverCombat {
		t.Errorf("server never reported COMBAT with target=%d for guard %d (states=%v)", ownNet, chaseGuard, chaseSeq)
	}
	if debugURL != "" && (!serverReturn || !serverHome || !serverResume) {
		t.Errorf("server state sequence incomplete: return=%v home=%v resume=%v (states=%v)", serverReturn, serverHome, serverResume, chaseSeq)
	}
	if !backAtPost {
		t.Error("the chased guard did not return to its post within 3 m")
	}
	if !resumed {
		t.Errorf("the chased guard did not resume its patrol after returning (max %.2f m from post)",
			maxFromPostAfter)
	}
}
