// M7-02 §D: standalone load-bot process for the indirect Zone soak.
//
// It speaks the real TickFire v0.5.1 wire protocol over UDP, mints its own
// short-lived join tickets with the shared acceptance key (the Zone verifier
// still checks signature/expiry/zone/realm/nonce), joins sequentially, and
// drives every client at ~60 Hz with a mixed sword/bow action pattern
// (primary, heavy/charged hold, dodge, shield abilities, bow volley/slowing/
// evasive, aoE status paths) while auto-acknowledging every event.
//
// The bot process reports its own window counters plus Zone /metrics
// snapshots taken at the exact measurement-window boundaries.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/auth"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/tickfire/protocol"
)

type client struct {
	idx      int
	conn     *net.UDPConn
	autoAck  bool
	closed   chan struct{}
	closeOne sync.Once

	mu        sync.Mutex
	sessionID uint64
	seq       uint32
	welcomes  []protocol.Welcome
	rejects   []protocol.Reject
	events    []protocol.Event
	asm       *protocol.SnapshotAssembler
	lastSnap  protocol.Snapshot
	haveSnap  bool
	ownID     uint16
	bytesIn   uint64
	packetsIn uint64

	snapTotal             atomic.Uint64
	snapWin               atomic.Uint64
	evTotal               [7]atomic.Uint64 // indexed by mapped event kind (hit=1..respawn=4, spawn=5, despawn=6)
	evWin                 [7]atomic.Uint64
	acksTotal             atomic.Uint64 // ACK datagrams sent successfully (single or batch)
	acksWin               atomic.Uint64
	ackSingleTotal        atomic.Uint64 // single MsgEventAck datagrams sent successfully
	ackSingleWin          atomic.Uint64
	ackItemTotal          atomic.Uint64 // event seq items acknowledged successfully
	ackItemWin            atomic.Uint64
	ackBatchTotal         atomic.Uint64 // MsgEventAckBatch datagrams sent successfully
	ackBatchWin           atomic.Uint64
	ackEncodeErrTotal     atomic.Uint64 // ACK encode failures (attempted datagrams)
	ackEncodeErrWin       atomic.Uint64
	ackWriteErrTotal      atomic.Uint64 // ACK UDP write failures (attempted datagrams/items)
	ackWriteErrWin        atomic.Uint64
	ackWriteErrItemsTotal atomic.Uint64
	ackWriteErrItemsWin   atomic.Uint64
	dupWin                atomic.Uint64
	bytesWin              atomic.Uint64
	pktsWin               atomic.Uint64
	// afterDeliverHook is test-only (nil in production): lets a deterministic
	// boundary test pause between receive accounting and ACK emission.
	afterDeliverHook func()
	seenSeq          map[uint32]struct{}
	wantedVersion    uint8 // requested at AUTH (3 or 4)
	version          uint8 // negotiated/current wire version
	eventBatch       bool  // WELCOME v4 advertised CapEventBatch
	ackBatch         bool  // WELCOME v4 advertised CapEventAckBatch
}

func kindIndex(k uint8) int {
	switch k {
	case protocol.EventHit:
		return 1
	case protocol.EventDeath:
		return 2
	case protocol.EventKill:
		return 3
	case protocol.EventRespawn:
		return 4
	case protocol.EventSpawn:
		return 5
	case protocol.EventDespawn:
		return 6
	}
	return 0
}

var (
	measureOn  atomic.Bool
	windowGate sync.RWMutex
)

// measurementBegin opens the window only after all datagrams read before the
// boundary have finished processing.
func measurementBegin() {
	windowGate.Lock()
	measureOn.Store(true)
	windowGate.Unlock()
}

// measurementEnd closes the window and waits for every datagram that was
// attributed to the open window to finish receive+ACK accounting.
func measurementEnd() {
	windowGate.Lock()
	measureOn.Store(false)
	windowGate.Unlock()
}

func (c *client) close() {
	c.closeOne.Do(func() {
		close(c.closed)
		_ = c.conn.Close()
	})
}

func (c *client) send(data []byte) error {
	_, err := c.conn.Write(data)
	return err
}

func (c *client) nextHeader(t uint8) protocol.Header {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	ver := c.version
	if ver == 0 {
		ver = protocol.VersionV3
	}
	return protocol.Header{
		Magic: protocol.Magic, Version: ver, Type: t,
		SessionID: c.sessionID, Sequence: c.seq,
	}
}

func (c *client) setVersion(v uint8) {
	c.mu.Lock()
	c.version = v
	c.mu.Unlock()
}

// deliverEventLocked records one received event (first copy or duplicate) and
// updates the existing per-kind/duplicate counters. Caller holds c.mu.
func (c *client) deliverEventLocked(e protocol.Event, inWindow bool) {
	c.events = append(c.events, e)
	if len(c.events) > 512 {
		c.events = c.events[len(c.events)-512:]
	}
	if _, seen := c.seenSeq[e.Seq]; seen {
		if inWindow {
			c.dupWin.Add(1)
		}
	} else if e.Seq != 0 {
		if c.seenSeq == nil {
			c.seenSeq = map[uint32]struct{}{}
		}
		c.seenSeq[e.Seq] = struct{}{}
	}
	ki := kindIndex(e.Kind)
	if ki > 0 {
		c.evTotal[ki].Add(1)
		if inWindow {
			c.evWin[ki].Add(1)
		}
	}
	if e.Kind == protocol.EventSpawn && e.Flags&protocol.SpawnFlagSelf != 0 {
		c.ownID = e.Target
	}
}

// sendAcksLocked acknowledges every received event seq. With a v4 session
// whose WELCOME advertised CapEventAckBatch, a batch arrival (or batch=true)
// is confirmed with ONE MsgEventAckBatch carrying every seq in that datagram;
// otherwise each seq gets a single MsgEventAck (event-batch-only and v3).
// Caller holds c.mu.
func (c *client) sendAcksLocked(seqs []uint32, allowBatch, inWindow bool) {
	if len(seqs) == 0 {
		return
	}
	if allowBatch && c.ackBatch && len(seqs) <= protocol.MaxAckBatchSeqs {
		c.seq++
		ackBytes, err := protocol.EncodeEventAckBatch(protocol.Header{
			Magic: protocol.Magic, Version: protocol.VersionV4, Type: protocol.MsgEventAckBatch,
			SessionID: c.sessionID, Sequence: c.seq,
		}, protocol.EventAckBatch{Seqs: seqs})
		if err != nil {
			c.ackEncodeErrTotal.Add(1)
			if inWindow {
				c.ackEncodeErrWin.Add(1)
			}
			return
		}
		if _, err := c.conn.Write(ackBytes); err == nil {
			c.acksTotal.Add(1)
			c.ackBatchTotal.Add(1)
			c.ackItemTotal.Add(uint64(len(seqs)))
			if inWindow {
				c.acksWin.Add(1)
				c.ackBatchWin.Add(1)
				c.ackItemWin.Add(uint64(len(seqs)))
			}
		} else {
			c.ackWriteErrTotal.Add(1)
			c.ackWriteErrItemsTotal.Add(uint64(len(seqs)))
			if inWindow {
				c.ackWriteErrWin.Add(1)
				c.ackWriteErrItemsWin.Add(uint64(len(seqs)))
			}
		}
		return
	}
	ver := c.version
	if ver == 0 {
		ver = protocol.VersionV3
	}
	for _, seq := range seqs {
		c.seq++
		ack, err := protocol.EncodeEventAck(protocol.Header{
			Magic: protocol.Magic, Version: ver,
			Type: protocol.MsgEventAck, SessionID: c.sessionID,
			Sequence: c.seq,
		}, protocol.EventAck{Seq: seq})
		if err != nil {
			c.ackEncodeErrTotal.Add(1)
			if inWindow {
				c.ackEncodeErrWin.Add(1)
			}
			continue
		}
		if _, err := c.conn.Write(ack); err == nil {
			c.acksTotal.Add(1)
			c.ackSingleTotal.Add(1)
			c.ackItemTotal.Add(1)
			if inWindow {
				c.acksWin.Add(1)
				c.ackSingleWin.Add(1)
				c.ackItemWin.Add(1)
			}
		} else {
			c.ackWriteErrTotal.Add(1)
			c.ackWriteErrItemsTotal.Add(1)
			if inWindow {
				c.ackWriteErrWin.Add(1)
				c.ackWriteErrItemsWin.Add(1)
			}
		}
	}
}

func (c *client) recvLoop() {
	buf := make([]byte, 2048)
	for {
		select {
		case <-c.closed:
			return
		default:
		}
		_ = c.conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		n, err := c.conn.Read(buf)
		if err != nil {
			continue
		}
		// One measurement-window decision per inbound datagram: its bytes,
		// events, duplicates and ACK outcomes all belong to the same window.
		// The read lock lets measurementEnd wait for in-flight processing.
		windowGate.RLock()
		inWindow := measureOn.Load()
		c.mu.Lock()
		c.bytesIn += uint64(n)
		c.packetsIn++
		if inWindow {
			c.bytesWin.Add(uint64(n))
			c.pktsWin.Add(1)
		}
		hdr, err := protocol.DecodeHeader(buf[:n])
		if err != nil {
			c.mu.Unlock()
			windowGate.RUnlock()
			continue
		}
		switch hdr.Type {
		case protocol.MsgWelcome:
			if hdrv, w, err := protocol.DecodeWelcome(buf[:n]); err == nil {
				c.sessionID = hdr.SessionID
				c.version = hdrv.Version
				c.eventBatch = hdrv.Version == protocol.VersionV4 && w.Capabilities&protocol.CapEventBatch != 0
				c.ackBatch = c.eventBatch && w.Capabilities&protocol.CapEventAckBatch != 0
				c.welcomes = append(c.welcomes, w)
			}
		case protocol.MsgReject:
			if _, r, err := protocol.DecodeReject(buf[:n]); err == nil {
				c.rejects = append(c.rejects, r)
			}
		case protocol.MsgSnapshot:
			if _, s, err := protocol.DecodeSnapshot(buf[:n]); err == nil {
				c.asm.Expire(s.ServerTick)
				if f, ok := c.asm.Push(s); ok {
					c.acceptFrame(f, inWindow)
				}
			}
		case protocol.MsgSnapshotPart:
			if _, p, err := protocol.DecodeSnapshotPart(buf[:n]); err == nil {
				c.asm.Expire(p.Snap.ServerTick)
				if f, ok := c.asm.PushPart(p); ok {
					c.acceptFrame(f, inWindow)
				}
			}
		case protocol.MsgEvent:
			if _, e, err := protocol.DecodeEvent(buf[:n]); err == nil {
				c.deliverEventLocked(e, inWindow)
				if c.afterDeliverHook != nil {
					c.afterDeliverHook()
				}
				if c.autoAck {
					c.sendAcksLocked([]uint32{e.Seq}, false, inWindow)
				}
			}
		case protocol.MsgEventBatch:
			if _, evs, err := protocol.DecodeEventBatch(buf[:n]); err == nil {
				seqs := make([]uint32, 0, len(evs))
				for _, e := range evs {
					c.deliverEventLocked(e, inWindow)
					seqs = append(seqs, e.Seq)
				}
				if c.afterDeliverHook != nil {
					c.afterDeliverHook()
				}
				if c.autoAck {
					c.sendAcksLocked(seqs, true, inWindow)
				}
			}
		}
		c.mu.Unlock()
		windowGate.RUnlock()
	}
}

func (c *client) acceptFrame(f protocol.AssembledFrame, inWindow bool) {
	c.lastSnap = f.Snapshot
	c.haveSnap = true
	c.snapTotal.Add(1)
	if inWindow {
		c.snapWin.Add(1)
	}
}

func (c *client) ready() error {
	data, err := protocol.EncodeReady(c.nextHeader(protocol.MsgReady))
	if err != nil {
		return err
	}
	return c.send(data)
}

func (c *client) waitWelcome(timeout time.Duration) (protocol.Welcome, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		if len(c.welcomes) > 0 {
			w := c.welcomes[0]
			c.mu.Unlock()
			return w, nil
		}
		if len(c.rejects) > 0 {
			r := c.rejects[0]
			c.mu.Unlock()
			return protocol.Welcome{}, fmt.Errorf("rejected code=%d reason=%s", r.Code, r.Reason)
		}
		c.mu.Unlock()
		time.Sleep(3 * time.Millisecond)
	}
	return protocol.Welcome{}, fmt.Errorf("timeout waiting for welcome")
}

func (c *client) waitSnapshot(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		ok := c.haveSnap
		c.mu.Unlock()
		if ok {
			return nil
		}
		time.Sleep(3 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for first snapshot")
}

func quantizeYaw(yaw float64) uint16 {
	tau := 2 * math.Pi
	y := math.Mod(yaw, tau)
	if y < 0 {
		y += tau
	}
	return uint16(int(math.Round(y/tau*65536)) % 65536)
}

func quantizePitch(pitch float64) int16 {
	return int16(math.Round(pitch / (math.Pi / 2) * 32767))
}

func (c *client) drive(stop <-chan struct{}, idx int, aimNearest bool, fireMode string, clientsN int) {
	prevTick, prevButtons := uint32(0), uint16(0)
	var prevMoveX, prevMoveY int8
	nextTick := uint32(0)
	sword := idx%2 == 0
	for {
		select {
		case <-stop:
			return
		default:
		}
		c.mu.Lock()
		have := c.haveSnap
		snap := c.lastSnap
		c.mu.Unlock()
		if !have {
			time.Sleep(4 * time.Millisecond)
			continue
		}
		snapTick := snap.ServerTick
		if nextTick == 0 {
			nextTick = snapTick + 8
		} else if nextTick+2 <= snapTick {
			// The real client predicts/syncs its newest tick to the server
			// (NetClient._tick_sync), so a host stall never leaves it sending
			// stale ticks. Without this resync a lagging bot kept sending
			// already-consumed ticks (TickFire counts every stale-only batch
			// in inputs_rejected). Jump to the normal lead: this skips stale
			// ticks (server substitutes them) and keeps the same 60 Hz batch
			// rate; it never lowers load, events or reliability.
			nextTick = snapTick + 8
		}
		if nextTick > snapTick+25 {
			time.Sleep(2 * time.Millisecond)
			continue
		}
		tick := nextTick
		nextTick++
		phaseOffset := idx * 29 // legacy mixed/random phase spread
		switch fireMode {
		case "burst":
			phaseOffset = 0 // every client fires on the same schedule phase
		case "stagger":
			if clientsN > 0 {
				phaseOffset = idx * 240 / clientsN // evenly distributed firing phases
			}
		}
		rel := (int(tick) + phaseOffset) % 240
		own := game.Vec3{X: float64(snap.Own.X), Y: float64(snap.Own.Y), Z: float64(snap.Own.Z)}
		target := game.VadoDummyPos().Add(game.Vec3{Y: 0.9})
		targetDist := -1.0
		if aimNearest {
			best := math.Inf(1)
			found := false
			for _, e := range snap.Entities {
				if e.Flags&protocol.EntFlagPlayer != 0 {
					continue
				}
				dx, dy, dz := float64(e.X)-own.X, float64(e.Y)-own.Y, float64(e.Z)-own.Z
				d2 := dx*dx + dy*dy + dz*dz
				if d2 < best {
					best = d2
					target = game.Vec3{X: float64(e.X), Y: float64(e.Y) + 0.9, Z: float64(e.Z)}
					found = true
				}
			}
			if found {
				targetDist = math.Sqrt(best)
			}
		}
		yaw, pitch := game.AimLookFor(own, target, false)
		aimYaw, aimPitch := quantizeYaw(yaw), quantizePitch(pitch)

		var moveX, moveY int8
		if aimNearest && targetDist >= 0 {
			switch {
			case targetDist > 2.2:
				moveY = 110
				moveX = int8((idx%3 - 1) * 25)
			case targetDist < 1.5:
				moveY = -70
				moveX = 60
			default:
				moveX = 90
			}
		} else {
			switch {
			case rel < 45:
				moveY = 100
			case rel < 90:
				moveY = -100
			case rel < 120:
				moveX = -90
			default:
				moveX = 90
			}
		}
		var buttons uint16
		if sword {
			switch {
			case rel < 8:
				buttons = protocol.BtnPrimary // light tap
			case rel >= 40 && rel < 85:
				buttons = protocol.BtnPrimary // heavy charge hold
			case rel == 100:
				buttons = protocol.BtnDodge
			case rel >= 115 && rel < 118:
				buttons = protocol.BtnAbility1 // shield_bash
			case rel >= 135 && rel < 138:
				buttons = protocol.BtnAbility2 // shield_rush
			case rel >= 155 && rel < 175:
				buttons = protocol.BtnAbility3 // shield_wall
			case rel == 200 || rel == 201:
				buttons = protocol.BtnJump
			}
		} else {
			switch {
			case rel < 3:
				buttons = protocol.BtnPrimary // quick arrow
			case rel >= 40 && rel < 100:
				buttons = protocol.BtnPrimary // charged bow_drawn
			case rel >= 120 && rel < 123:
				buttons = protocol.BtnAbility1 // bow_volley
			case rel >= 145 && rel < 148:
				buttons = protocol.BtnAbility2 // bow_slowing_shot
			case rel >= 170 && rel < 173:
				buttons = protocol.BtnAbility3 // bow_evasive_shot
			case rel == 200:
				buttons = protocol.BtnDodge
			case rel == 220 || rel == 221:
				buttons = protocol.BtnJump
			}
		}
		if rel >= 225 && rel < 235 {
			buttons = protocol.BtnBlock
		}
		inputs := []protocol.Input{{Tick: tick, MoveX: moveX, MoveY: moveY, Yaw: aimYaw, Pitch: aimPitch, Buttons: buttons}}
		if prevTick > 0 && prevTick < tick {
			inputs = append([]protocol.Input{{Tick: prevTick, MoveX: prevMoveX, MoveY: prevMoveY,
				Yaw: aimYaw, Pitch: aimPitch, Buttons: prevButtons}}, inputs...)
		}
		data, err := protocol.EncodeInputBatch(c.nextHeader(protocol.MsgInputBatch), protocol.InputBatch{
			AckSnapshotTick: snapTick, Inputs: inputs,
		})
		if err != nil {
			return
		}
		_ = c.send(data)
		prevTick, prevButtons, prevMoveX, prevMoveY = tick, buttons, moveX, moveY
		time.Sleep(16 * time.Millisecond)
	}
}

type worldSample struct {
	Sec               float64 `json:"sec"`
	Tick              int64   `json:"tick"`
	Sessions          int64   `json:"sessions"`
	LiveEntities      int64   `json:"live_entities"`
	NpcRegistered     int64   `json:"registered_npcs"`
	LiveNpcs          int64   `json:"live_npcs"`
	NpcCorpses        int64   `json:"npc_corpses"`
	NpcsEngaged       int64   `json:"npcs_engaged"`
	NpcTicksTotal     int64   `json:"npc_ticks_total"`
	NpcAliveAnyTicks  int64   `json:"npc_alive_any_ticks"`
	NpcCorpseTicks    int64   `json:"npc_corpse_ticks"`
	NpcCombatTicks    int64   `json:"npc_combat_ticks"`
	LiveProjectiles   int64   `json:"live_projectiles"`
	LiveStatuses      int64   `json:"live_status_effects"`
	Attacks           int64   `json:"attacks"`
	Hits              int64   `json:"hits"`
	Deaths            int64   `json:"deaths"`
	NpcDeaths         int64   `json:"npc_deaths"`
	PlayerDeaths      int64   `json:"player_deaths"`
	Respawns          int64   `json:"respawns"`
	NpcRespawns       int64   `json:"npc_respawns"`
	PlayerRespawns    int64   `json:"player_respawns"`
	NpcReinforcements int64   `json:"npc_reinforcements"`
	NpcTargetLost     int64   `json:"npc_target_lost"`
	NavSearches       int64   `json:"nav_searches"`
	NavFailures       int64   `json:"nav_failures"`
	NavStalls         int64   `json:"nav_stalls"`
	NavFailStart      int64   `json:"nav_fail_start_snap"`
	NavFailGoal       int64   `json:"nav_fail_goal_snap"`
	NavFailBudget     int64   `json:"nav_fail_budget"`
	NavFailUnreach    int64   `json:"nav_fail_unreachable"`
	NavFailPathLen    int64   `json:"nav_fail_path_too_long"`
	PendingEvents     int64   `json:"pending_events"`
	PendingHighWater  int64   `json:"pending_high_water"`
	ControlHighWater  int64   `json:"control_queue_high_water"`
	SendMaxCallsTick  int64   `json:"send_max_calls_per_tick"`
	SendMaxNsTick     int64   `json:"send_max_ns_per_tick"`
	SnapshotTick      int64   `json:"snapshot_tick"`
}

func fetchMetricsMap(url string) (map[string]int64, error) {
	hc := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := hc.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		if v, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
			out[parts[0]] = v
		}
	}
	return out, nil
}

func buildWorldSample(sec float64, m map[string]int64) worldSample {
	return worldSample{
		Sec: sec, Tick: m["tickfire_zone_ticks"], Sessions: m["tickfire_zone_sessions"],
		LiveEntities: m["game_live_entities"], NpcRegistered: m["game_npc_registered"],
		LiveNpcs: m["game_live_npcs"], NpcCorpses: m["game_npc_corpses"],
		NpcsEngaged: m["game_live_npcs_engaged"], NpcTicksTotal: m["game_npc_ticks_total"],
		NpcAliveAnyTicks: m["game_npc_alive_any_ticks"], NpcCorpseTicks: m["game_npc_corpse_ticks"],
		NpcCombatTicks: m["game_npc_combat_ticks"], LiveProjectiles: m["game_live_projectiles"],
		LiveStatuses: m["game_live_status_effects"],
		Attacks:      m["game_attacks_started"], Hits: m["game_hits_resolved"], Deaths: m["game_deaths"],
		NpcDeaths: m["game_npc_deaths"], PlayerDeaths: m["game_player_deaths"], Respawns: m["game_respawns"],
		NpcRespawns: m["game_npc_respawns"], PlayerRespawns: m["game_player_respawns"],
		NpcReinforcements: m["game_npc_reinforcements"], NpcTargetLost: m["game_npc_target_lost"],
		NavSearches: m["game_nav_searches"], NavFailures: m["game_nav_failures"], NavStalls: m["game_nav_stalls"],
		NavFailStart: m["game_nav_fail_start_snap"], NavFailGoal: m["game_nav_fail_goal_snap"],
		NavFailBudget: m["game_nav_fail_budget"], NavFailUnreach: m["game_nav_fail_unreachable"],
		NavFailPathLen: m["game_nav_fail_path_too_long"],
		PendingEvents:  m["tickfire_zone_pending_events"], PendingHighWater: m["tickfire_zone_pending_events_high_water"],
		ControlHighWater: m["tickfire_zone_control_queue_high_water"],
		SendMaxCallsTick: m["tickfire_zone_send_max_calls_per_tick"], SendMaxNsTick: m["tickfire_zone_send_max_ns_per_tick"],
		SnapshotTick: m["tickfire_zone_snapshot_tick"],
	}
}

func maxSnapshotTick(clients []*client) uint64 {
	var max uint64
	for _, c := range clients {
		c.mu.Lock()
		if c.haveSnap {
			if t := uint64(c.lastSnap.ServerTick); t > max {
				max = t
			}
		}
		c.mu.Unlock()
	}
	return max
}

type reportClient struct {
	SnapshotsWindow uint64 `json:"snapshots_window"`
	SnapshotsTotal  uint64 `json:"snapshots_total"`
	BytesWindow     uint64 `json:"bytes_window"`
	PacketsWindow   uint64 `json:"packets_window"`
}

type report struct {
	Timestamp   string   `json:"timestamp"`
	GoVersion   string   `json:"go_version"`
	OS          string   `json:"os"`
	Arch        string   `json:"arch"`
	NumCPU      int      `json:"num_cpu"`
	GOMAXPROCS  int      `json:"gomaxprocs"`
	Addr        string   `json:"addr"`
	Zone        string   `json:"zone"`
	Clients     int      `json:"clients"`
	Connected   int      `json:"clients_connected"`
	Failed      int      `json:"clients_failed"`
	Failures    []string `json:"failures,omitempty"`
	WarmupSec   float64  `json:"warmup_s"`
	DurationSec float64  `json:"duration_s"`
	WindowSec   float64  `json:"window_s"`
	FireMode    string   `json:"fire_mode,omitempty"`
	Window      struct {
		Snapshots           uint64            `json:"snapshots_received"`
		SnapshotHzPerClient float64           `json:"snapshot_hz_per_client"`
		MinPerClient        uint64            `json:"snapshots_min_per_client"`
		MaxPerClient        uint64            `json:"snapshots_max_per_client"`
		ZeroClientCount     int               `json:"zero_snapshot_clients"`
		FirstServerTick     uint64            `json:"first_server_tick"`
		LastServerTick      uint64            `json:"last_server_tick"`
		BytesIn             uint64            `json:"bytes_in"`
		PacketsIn           uint64            `json:"packets_in"`
		Events              map[string]uint64 `json:"events"`
		EventsReceived      uint64            `json:"events_received"`
		EventsDuplicate     uint64            `json:"events_duplicate"`
		AcksSent            uint64            `json:"acks_sent"`
		AckSingleDatagrams  uint64            `json:"ack_single_datagrams"`
		AckBatchDatagrams   uint64            `json:"ack_batch_datagrams"`
		AckItemsSent        uint64            `json:"ack_items_sent"`
		AckEncodeErrors     uint64            `json:"ack_encode_errors"`
		AckWriteErrors      uint64            `json:"ack_write_errors"`
		AckWriteErrorItems  uint64            `json:"ack_write_error_items"`
	} `json:"window"`
	Drain struct {
		EnabledSec        float64 `json:"enabled_s"`
		DurationSec       float64 `json:"duration_s"`
		MetricsFile       string  `json:"metrics_file,omitempty"`
		PendingBefore     uint64  `json:"pending_before"`
		PendingAfter      uint64  `json:"pending_after"`
		SnapshotTickStart uint64  `json:"snapshot_tick_start"`
		SnapshotTickEnd   uint64  `json:"snapshot_tick_end"`
	} `json:"drain"`
	ProtocolMode string `json:"protocol_mode,omitempty"`
	Total        struct {
		Snapshots uint64            `json:"snapshots_received"`
		Events    map[string]uint64 `json:"events"`
		BytesIn   uint64            `json:"bytes_in"`
		PacketsIn uint64            `json:"packets_in"`
	} `json:"total"`
	BotProcess struct {
		Goroutines   int    `json:"goroutines"`
		HeapAlloc    uint64 `json:"heap_alloc_bytes"`
		HeapSys      uint64 `json:"heap_sys_bytes"`
		TotalAlloc   uint64 `json:"total_alloc_bytes"`
		NumGC        uint32 `json:"num_gc"`
		GCPauseTotal uint64 `json:"gc_pause_total_ns"`
	} `json:"bot_process"`
	MetricsStart  string        `json:"metrics_start_file,omitempty"`
	MetricsEnd    string        `json:"metrics_end_file,omitempty"`
	MetricsErr    string        `json:"metrics_error,omitempty"`
	DiagFile      string        `json:"diag_file,omitempty"`
	DiagStartFile string        `json:"diag_start_file,omitempty"`
	WorldSeries   []worldSample `json:"world_series,omitempty"`
}

func eventMap(get func(int) uint64) map[string]uint64 {
	names := map[int]string{1: "hit", 2: "death", 3: "kill", 4: "respawn", 5: "spawn", 6: "despawn"}
	out := map[string]uint64{}
	for i, n := range names {
		if v := get(i); v > 0 {
			out[n] = v
		}
	}
	return out
}

func fetchMetrics(url, path string) error {
	if url == "" {
		return nil
	}
	hc := &http.Client{Timeout: 3 * time.Second}
	resp, err := hc.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	return os.WriteFile(path, body, 0o644)
}

func readMetricsFile(path string) (map[string]int64, error) {
	out := map[string]int64{}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 2 || strings.Contains(parts[0], "{") {
			continue
		}
		if v, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
			out[parts[0]] = v
		}
	}
	return out, nil
}

func main() {
	var (
		addr        = flag.String("addr", "127.0.0.1:24700", "Zone UDP address")
		zoneID      = flag.String("zone", "vado_gris", "zone id")
		ticketKey   = flag.String("ticket-key", "m7-load-key", "shared join ticket key")
		clientsN    = flag.Int("clients", 16, "concurrent clients")
		warmup      = flag.Duration("warmup", 15*time.Second, "warm-up before measurement")
		duration    = flag.Duration("duration", 60*time.Second, "measured window")
		reportPath  = flag.String("report", "", "JSON report path")
		metricsURL  = flag.String("metrics-url", "", "Zone /metrics URL captured at window boundaries")
		outDir      = flag.String("out-dir", ".", "directory for metrics snapshots")
		joinTimeout = flag.Duration("join-timeout", 10*time.Second, "welcome/snapshot timeout per client")
		resetURL    = flag.String("window-reset-url", "", "acceptance Zone POST /debug/window/reset URL")
		aimMode     = flag.String("aim", "dummy", "target selection: dummy (legacy) or nearest (nearest non-player snapshot entity)")
		diagURL     = flag.String("diag-url", "", "optional Zone GET /debug/tick-diag URL fetched at window end")
		diagOut     = flag.String("diag-out", "", "output path for the diagnostic JSON")
		sampleEvery = flag.Duration("sample-interval", time.Second, "world metrics time-series interval during the window (0 disables)")
		fireMode    = flag.String("fire-mode", "random", "firing schedule: random (legacy mixed phases), burst (all clients synchronized), stagger (evenly spaced phases)")
		eventBatch  = flag.Bool("event-batch", false, "M7-05: request TickFire protocol v4 event batching (AUTH header v4; falls back to v3 if server negotiates v3/v4 is unsupported)")
		ackBatch    = flag.Bool("ack-batch", false, "M7-05: with -event-batch, send MsgEventAckBatch when the server advertises CapEventAckBatch")
		drain       = flag.Duration("drain", 2*time.Second, "M7-06 bounded post-window drain: stop new inputs, keep receiving/ACKing until pending drains or timeout (0 disables)")
	)
	flag.Parse()
	if *clientsN < 1 || *clientsN > 64 {
		fmt.Fprintln(os.Stderr, "clients must be in [1,64]")
		os.Exit(2)
	}
	if *fireMode != "random" && *fireMode != "burst" && *fireMode != "stagger" {
		fmt.Fprintln(os.Stderr, "fire-mode must be random, burst or stagger")
		os.Exit(2)
	}
	if *ackBatch && !*eventBatch {
		*eventBatch = true
	}
	if *drain < 0 {
		*drain = 0
	}
	if *drain > 30*time.Second {
		*drain = 30 * time.Second
	}
	wantedVersion := protocol.VersionV3
	if *eventBatch {
		wantedVersion = protocol.VersionV4
	}
	udpAddr, err := net.ResolveUDPAddr("udp", *addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "resolve:", err)
		os.Exit(2)
	}
	key := []byte(*ticketKey)
	start := time.Now()
	clients := make([]*client, 0, *clientsN)
	rep := report{
		Timestamp: start.UTC().Format(time.RFC3339), GoVersion: runtime.Version(),
		OS: runtime.GOOS, Arch: runtime.GOARCH, NumCPU: runtime.NumCPU(),
		GOMAXPROCS: runtime.GOMAXPROCS(0), Addr: *addr, Zone: *zoneID, Clients: *clientsN,
		WarmupSec: warmup.Seconds(), DurationSec: duration.Seconds(), FireMode: *fireMode,
		MetricsStart: filepath.Join(*outDir, "zone-metrics-start.txt"),
		MetricsEnd:   filepath.Join(*outDir, "zone-metrics-end.txt"),
	}
	for i := 0; i < *clientsN; i++ {
		conn, err := net.DialUDP("udp", nil, udpAddr)
		if err != nil {
			rep.Failures = append(rep.Failures, fmt.Sprintf("client %d dial: %v", i, err))
			continue
		}
		c := &client{idx: i, conn: conn, autoAck: true, closed: make(chan struct{}),
			asm: protocol.NewSnapshotAssembler(), wantedVersion: wantedVersion, version: wantedVersion}
		clients = append(clients, c)
		go c.recvLoop()
		now := time.Now().Unix()
		nonce := fmt.Sprintf("m7load-%d-%d", i, start.UnixNano())
		tok, err := auth.Sign(auth.Claims{
			UserID: fmt.Sprintf("u-load-%02d", i), CharacterID: fmt.Sprintf("c-load-%02d", i),
			CharacterName: fmt.Sprintf("Load%02d", i), ZoneID: *zoneID,
			IssuedAt: now, ExpiresAt: now + 120, Nonce: nonce,
			Protocol: auth.ProtocolVersion, Realm: 1, CharRef: fmt.Sprintf("cr_load_%02d", i),
		}, key)
		if err != nil {
			rep.Failures = append(rep.Failures, fmt.Sprintf("client %d sign: %v", i, err))
			c.close()
			continue
		}
		sendAuth := func(c *client) error {
			hdr := c.nextHeader(protocol.MsgAuth)
			data, err := protocol.EncodeAuth(hdr, protocol.Auth{Ticket: []byte(tok), ClientNonce: 1})
			if err == nil {
				err = c.send(data)
			}
			return err
		}
		// Handshake with bounded retransmits of the same AUTH ticket (a single
		// UDP WELCOME can be lost even under 1% loss). A v4 request first
		// retransmits v4 for up to 1.5 s, then downgrades to v3 with the same
		// ticket for old v0.5.1 servers that silently drop v4 headers.
		deadline := time.Now().Add(*joinTimeout)
		fallbackAt := time.Time{}
		if wantedVersion == protocol.VersionV4 {
			fallbackAt = time.Now().Add(1500 * time.Millisecond)
		}
		const authRetry = 250 * time.Millisecond
		sentV3 := wantedVersion != protocol.VersionV4
		var lastSend time.Time
		var werr error
		for {
			c.mu.Lock()
			welcomed := len(c.welcomes) > 0
			rejected := len(c.rejects) > 0
			c.mu.Unlock()
			if welcomed {
				werr = nil
				break
			}
			if rejected {
				werr = fmt.Errorf("rejected by server")
				break
			}
			now := time.Now()
			if !now.Before(deadline) {
				werr = fmt.Errorf("timeout waiting for welcome")
				break
			}
			if !sentV3 && !now.Before(fallbackAt) {
				sentV3 = true
				c.setVersion(protocol.VersionV3)
				lastSend = time.Time{}
			}
			if lastSend.IsZero() || now.Sub(lastSend) >= authRetry {
				if err := sendAuth(c); err != nil {
					werr = fmt.Errorf("auth send: %w", err)
					break
				}
				lastSend = now
			}
			wait := 100 * time.Millisecond
			if rem := time.Until(deadline); rem < wait {
				wait = rem
			}
			if !sentV3 && !fallbackAt.IsZero() {
				if rem := time.Until(fallbackAt); rem < wait {
					wait = rem
				}
			}
			if wait < 5*time.Millisecond {
				wait = 5 * time.Millisecond
			}
			if _, err := c.waitWelcome(wait); err == nil {
				werr = nil
				break
			} else if strings.HasPrefix(err.Error(), "rejected") {
				werr = err
				break
			}
		}
		if werr != nil {
			rep.Failures = append(rep.Failures, fmt.Sprintf("client %d %v", i, werr))
			c.close()
			continue
		}
		// READY is also a single critical UDP datagram; retransmit it (the
		// server ignores duplicate READY while in world) until the first
		// snapshot arrives or joinTimeout expires.
		readyDeadline := time.Now().Add(*joinTimeout)
		var lastReady time.Time
		var rerr error
		for {
			c.mu.Lock()
			haveSnap := c.haveSnap
			c.mu.Unlock()
			if haveSnap {
				rerr = nil
				break
			}
			if !time.Now().Before(readyDeadline) {
				rerr = fmt.Errorf("timeout waiting for first snapshot")
				break
			}
			if lastReady.IsZero() || time.Since(lastReady) >= 250*time.Millisecond {
				if err := c.ready(); err != nil {
					rerr = fmt.Errorf("ready: %w", err)
					break
				}
				lastReady = time.Now()
			}
			wait := 100 * time.Millisecond
			if rem := time.Until(readyDeadline); rem < wait {
				wait = rem
			}
			if wait < 5*time.Millisecond {
				wait = 5 * time.Millisecond
			}
			if err := c.waitSnapshot(wait); err == nil {
				rerr = nil
				break
			}
		}
		if rerr != nil {
			rep.Failures = append(rep.Failures, fmt.Sprintf("client %d %v", i, rerr))
			c.close()
			continue
		}
		rep.Connected++
	}
	rep.Failed = len(rep.Failures)
	if len(clients) > 0 {
		c0 := clients[0]
		c0.mu.Lock()
		switch {
		case c0.version == protocol.VersionV4 && c0.ackBatch:
			rep.ProtocolMode = "v4-batch-ack"
		case c0.version == protocol.VersionV4 && c0.eventBatch:
			rep.ProtocolMode = "v4-batch"
		default:
			rep.ProtocolMode = "v3"
		}
		c0.mu.Unlock()
	}
	if rep.Connected != *clientsN {
		_ = writeReport(*reportPath, rep)
		fmt.Fprintf(os.Stderr, "only %d/%d clients joined (%v)\n", rep.Connected, *clientsN, rep.Failures)
		os.Exit(1)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	aimNearest := *aimMode == "nearest"
	for i, c := range clients {
		wg.Add(1)
		go func(i int, c *client) {
			defer wg.Done()
			c.drive(stop, i, aimNearest, *fireMode, *clientsN)
		}(i, c)
	}
	time.Sleep(*warmup)
	if *resetURL != "" {
		ring := int(duration.Seconds()*60*1.15) + 240
		rc := &http.Client{Timeout: 3 * time.Second}
		req, rerr := http.NewRequest(http.MethodPost, fmt.Sprintf("%s?ticks=%d", *resetURL, ring), nil)
		if rerr == nil {
			if resp, err := rc.Do(req); err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					rep.MetricsErr = fmt.Sprintf("window reset status %d", resp.StatusCode)
				}
			} else if rep.MetricsErr == "" {
				rep.MetricsErr = err.Error()
			}
		}
	}
	measurementBegin()
	if err := fetchMetrics(*metricsURL, rep.MetricsStart); err != nil {
		rep.MetricsErr = err.Error()
	}
	if *diagURL != "" {
		startPath := filepath.Join(*outDir, "zone-tick-diag-start.json")
		if err := fetchMetrics(*diagURL, startPath); err != nil {
			if rep.MetricsErr == "" {
				rep.MetricsErr = "diag start: " + err.Error()
			}
		} else {
			rep.DiagStartFile = startPath
		}
	}
	rep.Window.FirstServerTick = maxSnapshotTick(clients)
	winStart := time.Now()
	stopSampler := make(chan struct{})
	var sampleMu sync.Mutex
	samples := make([]worldSample, 0, 128)
	var swg sync.WaitGroup
	if *metricsURL != "" && *sampleEvery > 0 {
		swg.Add(1)
		go func() {
			defer swg.Done()
			take := func() {
				m, err := fetchMetricsMap(*metricsURL)
				if err != nil {
					return
				}
				s := buildWorldSample(time.Since(winStart).Seconds(), m)
				sampleMu.Lock()
				if len(samples) < 2000 {
					samples = append(samples, s)
				}
				sampleMu.Unlock()
			}
			take()
			ticker := time.NewTicker(*sampleEvery)
			defer ticker.Stop()
			for {
				select {
				case <-stopSampler:
					return
				case <-ticker.C:
					take()
				}
			}
		}()
	}
	time.Sleep(*duration)
	close(stopSampler)
	swg.Wait()
	winEnd := time.Now()
	measurementEnd()
	rep.Window.LastServerTick = maxSnapshotTick(clients)
	sampleMu.Lock()
	rep.WorldSeries = append([]worldSample(nil), samples...)
	sampleMu.Unlock()
	if err := fetchMetrics(*metricsURL, rep.MetricsEnd); err != nil && rep.MetricsErr == "" {
		rep.MetricsErr = err.Error()
	}
	if *diagURL != "" {
		outPath := *diagOut
		if outPath == "" {
			outPath = filepath.Join(*outDir, "zone-tick-diag.json")
		}
		if err := fetchMetrics(*diagURL, outPath); err != nil {
			if rep.MetricsErr == "" {
				rep.MetricsErr = "diag: " + err.Error()
			}
		} else {
			rep.DiagFile = outPath
		}
	}
	// Stop generating new operations for the bounded drain; receive loops and
	// ACK emission stay active. Window results above are already frozen.
	close(stop)
	wg.Wait()
	rep.Drain.EnabledSec = drain.Seconds()
	rep.Drain.MetricsFile = filepath.Join(*outDir, "zone-metrics-drain.txt")
	drainStart := time.Now()
	if *metricsURL != "" && *drain > 0 {
		deadline := drainStart.Add(*drain)
		for time.Now().Before(deadline) {
			m, err := fetchMetricsMap(*metricsURL)
			if err == nil {
				if rep.Drain.SnapshotTickStart == 0 {
					if v := m["tickfire_zone_snapshot_tick"]; v > 0 {
						rep.Drain.SnapshotTickStart = uint64(v)
					}
				}
				if m["tickfire_zone_pending_events"] == 0 && time.Since(drainStart) >= 150*time.Millisecond {
					break
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
	} else if *metricsURL != "" {
		time.Sleep(100 * time.Millisecond)
	}
	rep.Drain.DurationSec = time.Since(drainStart).Seconds()
	if err := fetchMetrics(*metricsURL, rep.Drain.MetricsFile); err != nil && rep.MetricsErr == "" {
		rep.MetricsErr = "drain metrics: " + err.Error()
	}
	if *metricsURL != "" {
		if dm, err := readMetricsFile(rep.Drain.MetricsFile); err == nil {
			rep.Drain.PendingAfter = uint64(dm["tickfire_zone_pending_events"])
			rep.Drain.SnapshotTickEnd = uint64(dm["tickfire_zone_snapshot_tick"])
		}
		if wm, err := readMetricsFile(rep.MetricsEnd); err == nil {
			rep.Drain.PendingBefore = uint64(wm["tickfire_zone_pending_events"])
			if rep.Drain.SnapshotTickStart == 0 {
				rep.Drain.SnapshotTickStart = uint64(wm["tickfire_zone_snapshot_tick"])
			}
		}
	}

	rep.WindowSec = winEnd.Sub(winStart).Seconds()
	var minS, maxS uint64 = ^uint64(0), 0
	var totalSnap, totalBytes, totalPkts, winAcks, winAckItems, winAckBatches, winAckSingle, winDup uint64
	var winAckEncErr, winAckWriteErr, winAckWriteErrItems uint64
	var winEv, totEv [7]uint64
	for _, c := range clients {
		s := c.snapWin.Load()
		totalSnap += s
		totalBytes += c.bytesWin.Load()
		totalPkts += c.pktsWin.Load()
		winAcks += c.acksWin.Load()
		winAckItems += c.ackItemWin.Load()
		winAckBatches += c.ackBatchWin.Load()
		winAckSingle += c.ackSingleWin.Load()
		winAckEncErr += c.ackEncodeErrWin.Load()
		winAckWriteErr += c.ackWriteErrWin.Load()
		winAckWriteErrItems += c.ackWriteErrItemsWin.Load()
		winDup += c.dupWin.Load()
		if s < minS {
			minS = s
		}
		if s > maxS {
			maxS = s
		}
		if s == 0 {
			rep.Window.ZeroClientCount++
		}
		for k := 0; k < 7; k++ {
			winEv[k] += c.evWin[k].Load()
			totEv[k] += c.evTotal[k].Load()
		}
	}
	if minS == ^uint64(0) {
		minS = 0
	}
	rep.Window.Snapshots = totalSnap
	rep.Window.MinPerClient = minS
	rep.Window.MaxPerClient = maxS
	rep.Window.BytesIn = totalBytes
	rep.Window.PacketsIn = totalPkts
	rep.Window.Events = eventMap(func(k int) uint64 { return winEv[k] })
	var winEvTotal uint64
	for k := 0; k < 7; k++ {
		winEvTotal += winEv[k]
	}
	rep.Window.EventsReceived = winEvTotal
	rep.Window.EventsDuplicate = winDup
	rep.Window.AcksSent = winAcks
	rep.Window.AckSingleDatagrams = winAckSingle
	rep.Window.AckBatchDatagrams = winAckBatches
	rep.Window.AckItemsSent = winAckItems
	rep.Window.AckEncodeErrors = winAckEncErr
	rep.Window.AckWriteErrors = winAckWriteErr
	rep.Window.AckWriteErrorItems = winAckWriteErrItems
	if rep.WindowSec > 0 {
		rep.Window.SnapshotHzPerClient = float64(totalSnap) / rep.WindowSec / float64(rep.Connected)
	}
	var allSnap, allBytes, allPkts uint64
	for _, c := range clients {
		c.mu.Lock()
		allBytes += c.bytesIn
		allPkts += c.packetsIn
		c.mu.Unlock()
		allSnap += c.snapTotal.Load()
	}
	rep.Total.Snapshots = allSnap
	rep.Total.BytesIn = allBytes
	rep.Total.PacketsIn = allPkts
	rep.Total.Events = eventMap(func(k int) uint64 { return totEv[k] })
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	rep.BotProcess.Goroutines = runtime.NumGoroutine()
	rep.BotProcess.HeapAlloc = ms.HeapAlloc
	rep.BotProcess.HeapSys = ms.HeapSys
	rep.BotProcess.TotalAlloc = ms.TotalAlloc
	rep.BotProcess.NumGC = ms.NumGC
	rep.BotProcess.GCPauseTotal = ms.PauseTotalNs
	if err := writeReport(*reportPath, rep); err != nil {
		fmt.Fprintln(os.Stderr, "write report:", err)
		os.Exit(1)
	}
	for _, c := range clients {
		c.close()
	}
	fmt.Printf("LOADBOT_OK clients=%d window=%.1fs snap_hz=%.1f snapshots=%d events=%v\n",
		rep.Connected, rep.WindowSec, rep.Window.SnapshotHzPerClient, rep.Window.Snapshots, rep.Window.Events)
}

func writeReport(path string, rep report) error {
	if path == "" {
		return nil
	}
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}
