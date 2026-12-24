// Package e2e runs the full join -> ready -> move -> attack chain over real
// UDP sockets against a live zone actor, using only the wire protocol (no
// internal shortcuts). It is the acceptance test for the Eldmark movement and
// attack slice.
package e2e

import (
	"math"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/auth"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/tickfire/protocol"
	"github.com/tangfire/tickfire/testkit/netsim"
	"github.com/tangfire/tickfire/transport"
	"github.com/tangfire/tickfire/zone"
)

var testKey = []byte("e2e-ticket-key-0123456789abcdef")

type zoneFixture struct {
	addr    *net.UDPAddr
	metrics *zone.Metrics
	wire    transport.Transport
	world   *game.World
	adapter *game.Adapter
	actor   *zone.Actor
	stop    func()
}

func startZone(t *testing.T) *zoneFixture {
	return startZoneImpaired(t, nil)
}

// startZoneWith is startZone (flat VadoCourtyard, no impairment) with a
// hook that runs on the freshly built world BEFORE the actor goroutine
// starts. Tests that add bodies (an NPC, a structure) spawn them there:
// mutating the world from the test goroutine while the actor steps it is
// a data race (M6-3A §D3 proved it with -race).
func startZoneWith(t *testing.T, setup func(*game.World)) *zoneFixture {
	t.Helper()
	return startZoneWorldSetup(t, "vado_gris", nil, 64, false, setup)
}

// startZoneID starts a fixture for an arbitrary zone id (M6-1 runs two
// instances: vado_gris_a / vado_gris_b).
func startZoneID(t *testing.T, zoneID string) *zoneFixture {
	t.Helper()
	return startZoneNamed(t, zoneID, nil, 64)
}

// startZoneImpaired starts the zone with an optional netsim impairment
// wrapper (delay/jitter/loss/duplication) between the clients and the zone.
func startZoneImpaired(t *testing.T, cfg *netsim.Config) *zoneFixture {
	t.Helper()
	return startZoneNamed(t, "vado_gris", cfg, 64)
}

// startZoneNamed is the full constructor: zone id, optional impairment and
// an explicit session cap (the M6-1 capacity tests use small caps). The
// world is the flat VadoCourtyard benchmark.
func startZoneNamed(t *testing.T, zoneID string, cfg *netsim.Config, maxSessions int) *zoneFixture {
	t.Helper()
	return startZoneWorld(t, zoneID, cfg, maxSessions, false)
}

// startZoneArena is startZoneNamed with the REAL VadoArena geometry — the
// world cmd/go-zone runs in production (M6-1C §4.3: keep the flat
// benchmark, add the real-geometry scenario and report per scene).
func startZoneArena(t *testing.T, zoneID string, cfg *netsim.Config, maxSessions int) *zoneFixture {
	t.Helper()
	return startZoneWorld(t, zoneID, cfg, maxSessions, true)
}

func startZoneWorld(t *testing.T, zoneID string, cfg *netsim.Config, maxSessions int, arena bool) *zoneFixture {
	t.Helper()
	return startZoneWorldSetup(t, zoneID, cfg, maxSessions, arena, nil)
}

// startZoneWorldSetup is startZoneWorld plus the pre-actor setup hook
// (see startZoneWith).
func startZoneWorldSetup(t *testing.T, zoneID string, cfg *netsim.Config, maxSessions int, arena bool, setup func(*game.World)) *zoneFixture {
	t.Helper()
	tx, err := transport.ListenUDP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wire transport.Transport = tx
	if cfg != nil && cfg.Enabled() {
		wire = netsim.Wrap(tx, *cfg)
	}
	metrics := zone.NewMetrics()
	var world *game.World
	if arena {
		realArena, err := game.VadoArena()
		if err != nil {
			t.Fatalf("VadoArena: %v", err)
		}
		world = game.NewWorld(realArena)
	} else {
		world = game.NewWorld(game.VadoCourtyard())
	}
	world.SpawnDummy(game.VadoDummyPos(), math.Pi /* faces the -Z spawn side */, 0)
	if setup != nil {
		setup(world)
	}
	adapter := game.NewAdapter(world, game.VadoSpawns())
	actor := zone.NewActor(zone.Config{
		ZoneID:   zoneID,
		TickRate: 60,
		// Headroom above the load test's client count (the default cap is 32).
		MaxSessions: maxSessions,
		Verifier:    auth.NewVerifier(testKey, zoneID),
		Metrics:     metrics,
	}, adapter, wire)
	stop := make(chan struct{})
	var stopOnce sync.Once
	stopFn := func() { stopOnce.Do(func() { close(stop); _ = tx.Close() }) }
	go zone.ReadLoop(wire, actor, stop)
	go actor.Run(stop)
	t.Cleanup(stopFn)
	local := tx.LocalAddr()
	return &zoneFixture{addr: local, metrics: metrics, wire: wire, world: world,
		adapter: adapter, actor: actor, stop: stopFn}
}

// bot is a minimal protocol client: it owns one UDP socket and records every
// decoded server message.
//
// Snapshot handling is protocol v2: MsgSnapshot and MsgSnapshotPart both feed
// one protocol.SnapshotAssembler (the same one the GDScript client uses), and
// only COMPLETE frames advance snapshots — a >55-record frame arrives as two
// parts and a bot that ignored parts would never see its first snapshot at
// 56+ sessions (M6-1C §1). Completed-frame storage is bounded: snapArrivals
// is the monotonic counter tests wait on, lastSnap the newest frame.
//
// seq and sessionID are shared between the receive loop and the input/ack
// senders; both are guarded by mu. Code already holding mu must build ack
// headers inline (nextHeader takes mu — never call it while holding it).
type bot struct {
	t testing.TB

	conn       *net.UDPConn
	serverAddr *net.UDPAddr
	sessionID  uint64 // guarded by mu
	seq        uint32 // guarded by mu

	mu           sync.Mutex
	welcomes     []protocol.Welcome
	rejects      []protocol.Reject
	snapArrivals uint64            // completed frames, monotonic (guarded by mu)
	lastSnap     protocol.Snapshot // newest completed frame (guarded by mu)
	events       []protocol.Event
	pongs        []protocol.Pong

	// autoAck acknowledges every event arrival (first-time AND retransmit)
	// from the receive loop, the way the real client does (GoZoneTransport);
	// without it the join backlog retransmits for its full budget. Manual
	// acks (eventAck) stay available for the loss/retransmit tests.
	autoAck bool

	// asm is the v2 frame assembler. Only the receive loop touches it; it is
	// still read/written under mu so tests can inspect counters safely.
	asm *protocol.SnapshotAssembler
	// frameWire accumulates datagram bytes per frame tick so duplicate
	// parts (the link duplicates) and abandoned frames under loss never
	// double-count or bleed into the next frame's byte stats.
	frameWire map[uint32]*frameWire

	// Per-frame verification and window accounting, set/reset by tests under
	// mu before a measurement window; updated by the receive loop under mu.
	expectIDs       map[uint16]bool // expected remote entity set; nil = off
	frameViolations uint64          // completed frames whose entity set differs
	firstBadTick    uint32
	frameTicks      []uint32 // completed frame ticks within the window
	frameRecs       []int    // entity records per completed frame
	frameBytes      []int    // datagram bytes per completed frame
	maxDatagram     int      // largest snapshot(-part) datagram seen
	badDatagrams    int      // datagrams over protocol.MaxDatagram
	windowArrivals  uint64   // completed frames since resetFrameWindow

	closed chan struct{}
	once   sync.Once
	// inputLead is how many ticks ahead of the newest snapshot the bot numbers
	// its inputs (the real client's TickSync lead); 1 on a zero-RTT link.
	inputLead int

	// M7-06 D: optional v4 batch/ACK client support (defaults to v3).
	requestedVersion    uint8
	version             uint8 // negotiated wire version
	welcomeVersion      uint8
	welcomeCaps         uint8
	eventBatch          bool
	ackBatch            bool
	eventBatchDatagrams int
	eventBatchEvents    int
	ackBatchDatagrams   int
	ackBatchItems       int
	ackSingleDatagrams  int
	ackSingleItems      int
}

func newBot(t testing.TB, addr *net.UDPAddr) *bot {
	return newBotMode(t, addr, false)
}

// newBotMode is newBot with an explicit auto-ack mode (set before the
// receive goroutine starts, so the flag is never written concurrently).
func newBotMode(t testing.TB, addr *net.UDPAddr, autoAck bool) *bot {
	return newBotVersion(t, addr, autoAck, protocol.Version)
}

func newBotVersion(t testing.TB, addr *net.UDPAddr, autoAck bool, version uint8) *bot {
	conn, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		t.Fatal(err)
	}
	if version == 0 {
		version = protocol.Version
	}
	b := &bot{t: t, conn: conn, serverAddr: addr, closed: make(chan struct{}),
		autoAck: autoAck, asm: protocol.NewSnapshotAssembler(),
		requestedVersion: version, version: version}
	go b.recvLoop()
	t.Cleanup(b.close)
	return b
}

type botProtocolInfo struct {
	Version             uint8
	WelcomeVersion      uint8
	WelcomeCaps         uint8
	EventBatch          bool
	AckBatch            bool
	EventBatchDatagrams int
	EventBatchEvents    int
	AckBatchDatagrams   int
	AckBatchItems       int
	AckSingleDatagrams  int
	AckSingleItems      int
}

func (b *bot) protocolInfo() botProtocolInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	return botProtocolInfo{
		Version: b.version, WelcomeVersion: b.welcomeVersion, WelcomeCaps: b.welcomeCaps,
		EventBatch: b.eventBatch, AckBatch: b.ackBatch,
		EventBatchDatagrams: b.eventBatchDatagrams, EventBatchEvents: b.eventBatchEvents,
		AckBatchDatagrams: b.ackBatchDatagrams, AckBatchItems: b.ackBatchItems,
		AckSingleDatagrams: b.ackSingleDatagrams, AckSingleItems: b.ackSingleItems,
	}
}

func (b *bot) close() {
	b.once.Do(func() {
		close(b.closed)
		_ = b.conn.Close()
	})
}

func (b *bot) recvLoop() {
	buf := make([]byte, 2048)
	for {
		select {
		case <-b.closed:
			return
		default:
		}
		_ = b.conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		n, err := b.conn.Read(buf)
		if err != nil {
			continue
		}
		hdr, err := protocol.DecodeHeader(buf[:n])
		if err != nil {
			continue
		}
		b.mu.Lock()
		switch hdr.Type {
		case protocol.MsgWelcome:
			if hdrv, w, err := protocol.DecodeWelcome(buf[:n]); err == nil {
				b.sessionID = hdr.SessionID
				b.welcomeVersion = hdrv.Version
				b.welcomeCaps = w.Capabilities
				b.version = hdrv.Version
				b.eventBatch = hdrv.Version == protocol.VersionV4 && w.Capabilities&protocol.CapEventBatch != 0
				b.ackBatch = b.eventBatch && w.Capabilities&protocol.CapEventAckBatch != 0
				b.welcomes = append(b.welcomes, w)
			}
		case protocol.MsgReject:
			if _, r, err := protocol.DecodeReject(buf[:n]); err == nil {
				b.rejects = append(b.rejects, r)
			}
		case protocol.MsgSnapshot:
			if _, s, err := protocol.DecodeSnapshot(buf[:n]); err == nil {
				b.trackWire(s.ServerTick, -1, n)
				b.asm.Expire(s.ServerTick)
				if f, ok := b.asm.Push(s); ok {
					b.acceptFrame(f, s.ServerTick)
				}
			}
		case protocol.MsgSnapshotPart:
			if _, p, err := protocol.DecodeSnapshotPart(buf[:n]); err == nil {
				tick := p.Snap.ServerTick
				b.trackWire(tick, int(p.PartIndex), n)
				b.asm.Expire(tick)
				if f, ok := b.asm.PushPart(p); ok {
					b.acceptFrame(f, tick)
				}
			}
		case protocol.MsgEvent:
			if _, e, err := protocol.DecodeEvent(buf[:n]); err == nil {
				b.events = append(b.events, e)
				if b.autoAck {
					// Per-arrival ack from the first packet: the first copy
					// and every retransmit confirm this exact seq (the
					// per-event ACK contract). Inline header build: we hold
					// b.mu and nextHeader takes it.
					b.seq++
					ver := b.version
					if ver == 0 {
						ver = protocol.Version
					}
					ack, err := protocol.EncodeEventAck(protocol.Header{
						Magic: protocol.Magic, Version: ver,
						Type: protocol.MsgEventAck, SessionID: b.sessionID,
						Sequence: b.seq,
					}, protocol.EventAck{Seq: e.Seq})
					if err == nil {
						if _, werr := b.conn.Write(ack); werr == nil {
							b.ackSingleDatagrams++
							b.ackSingleItems++
						}
					}
				}
			}
		case protocol.MsgEventBatch:
			if _, evs, err := protocol.DecodeEventBatch(buf[:n]); err == nil {
				b.eventBatchDatagrams++
				b.eventBatchEvents += len(evs)
				seqs := make([]uint32, 0, len(evs))
				for _, e := range evs {
					b.events = append(b.events, e)
					seqs = append(seqs, e.Seq)
				}
				if b.autoAck && len(seqs) > 0 {
					if b.ackBatch {
						b.seq++
						ack, aerr := protocol.EncodeEventAckBatch(protocol.Header{
							Magic: protocol.Magic, Version: protocol.VersionV4,
							Type: protocol.MsgEventAckBatch, SessionID: b.sessionID, Sequence: b.seq,
						}, protocol.EventAckBatch{Seqs: seqs})
						if aerr == nil {
							if _, werr := b.conn.Write(ack); werr == nil {
								b.ackBatchDatagrams++
								b.ackBatchItems += len(seqs)
							}
						}
					} else {
						ver := b.version
						if ver == 0 {
							ver = protocol.Version
						}
						for _, seq := range seqs {
							b.seq++
							ack, aerr := protocol.EncodeEventAck(protocol.Header{
								Magic: protocol.Magic, Version: ver,
								Type: protocol.MsgEventAck, SessionID: b.sessionID, Sequence: b.seq,
							}, protocol.EventAck{Seq: seq})
							if aerr == nil {
								if _, werr := b.conn.Write(ack); werr == nil {
									b.ackSingleDatagrams++
									b.ackSingleItems++
								}
							}
						}
					}
				}
			}
		case protocol.MsgPong:
			if _, p, err := protocol.DecodePong(buf[:n]); err == nil {
				b.pongs = append(b.pongs, p)
			}
		}
		b.mu.Unlock()
	}
}

// frameWire is one frame's wire accounting (caller holds b.mu).
type frameWire struct {
	bytes int
	seen  [2]bool // part index; a frame is either one whole snapshot or parts
}

// trackWire records snapshot(-part) wire sizes for a frame tick. Duplicate
// datagrams (link duplication) are counted once per part; the map is bounded
// (stats only — an abandoned frame's bytes are dropped when it overflows).
func (b *bot) trackWire(tick uint32, partIdx int, n int) {
	if n > b.maxDatagram {
		b.maxDatagram = n
	}
	if n > protocol.MaxDatagram {
		b.badDatagrams++
	}
	if b.frameWire == nil {
		b.frameWire = map[uint32]*frameWire{}
	}
	if len(b.frameWire) > 128 {
		// Evict ONLY the oldest pending tick (wrap-safe order): clearing
		// wholesale would wipe the bytes of the frame currently being
		// assembled and under-report its size.
		var oldest uint32
		first := true
		for tk := range b.frameWire {
			if first || int32(tk-oldest) < 0 {
				oldest = tk
				first = false
			}
		}
		delete(b.frameWire, oldest)
	}
	fw := b.frameWire[tick]
	if fw == nil {
		fw = &frameWire{}
		b.frameWire[tick] = fw
	}
	idx := partIdx
	if idx < 0 {
		idx = 0 // whole snapshot occupies slot0 (a frame never mixes forms)
	}
	if fw.seen[idx] {
		return // duplicate datagram for this part
	}
	fw.seen[idx] = true
	fw.bytes += n
}

// acceptFrame hands a completed frame to the app: bounded accounting only,
// no unbounded frame storage (caller holds b.mu).
func (b *bot) acceptFrame(f protocol.AssembledFrame, tick uint32) {
	b.snapArrivals++
	b.lastSnap = f.Snapshot
	b.windowArrivals++
	bytes := 0
	if fw := b.frameWire[tick]; fw != nil {
		bytes = fw.bytes
		delete(b.frameWire, tick)
	}

	if b.expectIDs != nil {
		ok := true
		seen := make(map[uint16]bool, len(f.Snapshot.Entities))
		for _, e := range f.Snapshot.Entities {
			seen[e.NetID] = true
		}
		if len(seen) != len(b.expectIDs) {
			ok = false
		}
		for id := range b.expectIDs {
			if !seen[id] {
				ok = false
				break
			}
		}
		if !ok {
			b.frameViolations++
			if b.firstBadTick == 0 {
				b.firstBadTick = f.Snapshot.ServerTick
			}
		}
	}
	if b.frameTicks != nil {
		if len(b.frameTicks) < cap(b.frameTicks) {
			b.frameTicks = append(b.frameTicks, f.Snapshot.ServerTick)
			b.frameRecs = append(b.frameRecs, len(f.Snapshot.Entities))
			b.frameBytes = append(b.frameBytes, bytes)
		}
	}
}

// resetFrameWindow starts a new measurement window for per-frame accounting
// (call after the roster is stable; frames already completed are excluded).
// expectIDs is left untouched.
func (b *bot) resetFrameWindow(capacity int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.windowArrivals = 0
	b.frameViolations = 0
	b.firstBadTick = 0
	b.frameTicks = make([]uint32, 0, capacity)
	b.frameRecs = make([]int, 0, capacity)
	b.frameBytes = make([]int, 0, capacity)
}

// setExpectIDs installs the expected remote entity set (nil clears it).
func (b *bot) setExpectIDs(ids []uint16) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ids == nil {
		b.expectIDs = nil
		return
	}
	m := make(map[uint16]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	b.expectIDs = m
}

// resetAssembly clears frame assembly state: a (re)built connection must not
// merge parts of the old session with the new one.
func (b *bot) resetAssembly() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.asm = protocol.NewSnapshotAssembler()
	b.frameWire = nil
}

// frameWindow returns the per-frame window accounting (call after the run).
func (b *bot) frameWindow() (ticks []uint32, recs, bytes []int, violations uint64, firstBad uint32,
	maxDgram, badDgram int, arrivals uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.frameTicks, b.frameRecs, b.frameBytes, b.frameViolations,
		b.firstBadTick, b.maxDatagram, b.badDatagrams, b.windowArrivals
}

func (b *bot) send(data []byte) error {
	_, err := b.conn.Write(data)
	return err
}

// nextHeader builds the next outgoing header. seq and sessionID are shared
// with the receive loop, so both are read under mu — callers must NOT hold
// mu when calling this.
func (b *bot) nextHeader(t uint8) protocol.Header {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	ver := b.version
	if ver == 0 {
		ver = protocol.Version
	}
	return protocol.Header{
		Magic: protocol.Magic, Version: ver, Type: t,
		SessionID: b.sessionID, Sequence: b.seq,
	}
}

func (b *bot) auth(ticket string) error {
	// A fresh handshake starts a fresh assembly window (M6-1C §1.1:
	// connection rebuilds must reset frame state).
	b.resetAssembly()
	b.mu.Lock()
	b.seq++
	ver := b.requestedVersion
	if ver == 0 {
		ver = protocol.Version
	}
	header := protocol.Header{
		Magic: protocol.Magic, Version: ver, Type: protocol.MsgAuth,
		SessionID: b.sessionID, Sequence: b.seq,
	}
	nonce := uint64(b.seq)
	b.mu.Unlock()
	data, err := protocol.EncodeAuth(header, protocol.Auth{
		Ticket: []byte(ticket), ClientNonce: nonce,
	})
	if err != nil {
		return err
	}
	return b.send(data)
}

func (b *bot) ready() error {
	data, err := protocol.EncodeReady(b.nextHeader(protocol.MsgReady))
	if err != nil {
		return err
	}
	return b.send(data)
}

func (b *bot) leave() error {
	data, err := protocol.EncodeLeave(b.nextHeader(protocol.MsgLeave))
	if err != nil {
		return err
	}
	return b.send(data)
}

func (b *bot) inputBatch(tick uint32, inputs []protocol.Input) error {
	data, err := protocol.EncodeInputBatch(b.nextHeader(protocol.MsgInputBatch), protocol.InputBatch{
		AckSnapshotTick: b.lastAckTick(),
		Inputs:          inputs,
	})
	if err != nil {
		return err
	}
	return b.send(data)
}

func (b *bot) lastAckTick() uint32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.snapArrivals == 0 {
		return 0
	}
	return b.lastSnap.ServerTick
}

func (b *bot) eventAck(seq uint32) error {
	data, err := protocol.EncodeEventAck(b.nextHeader(protocol.MsgEventAck), protocol.EventAck{Seq: seq})
	if err != nil {
		return err
	}
	return b.send(data)
}

// deliveryStats computes the reliable-event delivery ledger from the
// recorded arrivals: a duplicate is a retransmitted arrival (seq already
// seen), a reorder is a GENUINELY NEW event arriving behind newer ones —
// a retransmission of an old seq is a duplicate, never a reorder.
func (b *bot) deliveryStats() (reorders, duplicates int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	seen := make(map[uint32]bool, len(b.events))
	var maxSeq uint32
	have := false
	for _, e := range b.events {
		if seen[e.Seq] {
			duplicates++
			continue
		}
		if have && e.Seq < maxSeq {
			reorders++
		}
		seen[e.Seq] = true
		if !have || e.Seq > maxSeq {
			maxSeq = e.Seq
			have = true
		}
	}
	return reorders, duplicates
}

// deliveryStatsFrom is deliveryStats over events from index from on
// (window-scoped accounting: the caller snapshots len(events) at the
// window start).
func (b *bot) deliveryStatsFrom(from int) (reorders, duplicates int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if from < 0 {
		from = 0
	}
	if from > len(b.events) {
		from = len(b.events)
	}
	seen := make(map[uint32]bool, len(b.events)-from)
	var maxSeq uint32
	have := false
	for _, e := range b.events[from:] {
		if seen[e.Seq] {
			duplicates++
			continue
		}
		if have && e.Seq < maxSeq {
			reorders++
		}
		seen[e.Seq] = true
		if !have || e.Seq > maxSeq {
			maxSeq = e.Seq
			have = true
		}
	}
	return reorders, duplicates
}

func (b *bot) counts() (welcomes, rejects, snapshots, events int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.welcomes), len(b.rejects), int(b.snapArrivals), len(b.events)
}

func (b *bot) waitWelcome(timeout time.Duration) (protocol.Welcome, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		if len(b.welcomes) > 0 {
			w := b.welcomes[0]
			b.mu.Unlock()
			return w, nil
		}
		if len(b.rejects) > 0 {
			r := b.rejects[0]
			b.mu.Unlock()
			return protocol.Welcome{}, &rejectError{r}
		}
		b.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	return protocol.Welcome{}, errTimeout("welcome")
}

func (b *bot) waitReject(timeout time.Duration) (protocol.Reject, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		if len(b.rejects) > 0 {
			r := b.rejects[0]
			b.mu.Unlock()
			return r, nil
		}
		b.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	return protocol.Reject{}, errTimeout("reject")
}

// waitSnapshotAfter waits until more than n completed frames have arrived
// (snapArrivals is monotonic) and returns the newest one.
func (b *bot) waitSnapshotAfter(n int, timeout time.Duration) (protocol.Snapshot, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		if b.snapArrivals > uint64(n) {
			s := b.lastSnap
			b.mu.Unlock()
			return s, nil
		}
		b.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	return protocol.Snapshot{}, errTimeout("snapshot")
}

// waitEvent waits for an event of the given kind, optionally matching a
// target net id (0 = any).
// waitSpawnNamed waits for an SPAWN event whose character name matches.
func (b *bot) waitSpawnNamed(name string, timeout time.Duration) (protocol.Event, error) {
	deadline := time.Now().Add(timeout)
	seen := 0
	for time.Now().Before(deadline) {
		b.mu.Lock()
		for ; seen < len(b.events); seen++ {
			e := b.events[seen]
			if e.Kind == protocol.EventSpawn && e.Name == name {
				b.mu.Unlock()
				return e, nil
			}
		}
		b.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	return protocol.Event{}, errTimeout("spawn " + name)
}

func (b *bot) waitEvent(kind uint8, target uint16, timeout time.Duration) (protocol.Event, error) {
	deadline := time.Now().Add(timeout)
	seen := 0
	for time.Now().Before(deadline) {
		b.mu.Lock()
		for ; seen < len(b.events); seen++ {
			e := b.events[seen]
			if e.Kind == kind && (target == 0 || e.Target == target) {
				b.mu.Unlock()
				return e, nil
			}
		}
		b.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	return protocol.Event{}, errTimeout("event")
}

type rejectError struct{ r protocol.Reject }

func (e *rejectError) Error() string {
	return "rejected code=" + itoa(int(e.r.Code)) + " reason=" + e.r.Reason
}

type timeoutError struct{ what string }

func (e *timeoutError) Error() string { return "timeout waiting for " + e.what }
func errTimeout(what string) error    { return &timeoutError{what} }

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [8]byte
	pos := len(b)
	for i > 0 {
		pos--
		b[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(b[pos:])
}

func ticket(t testing.TB, characterID, name, zoneID string, expiresAt int64) string {
	t.Helper()
	return ticketRealm(t, characterID, name, zoneID, 1, expiresAt)
}

// ticketRealm signs a test ticket with an EXPLICIT faction (M6-2A): join
// order assigns nothing any more, so a test that needs the enemy side says
// so. Realm1 is the default for every other test identity.
func ticketRealm(t testing.TB, characterID, name, zoneID string, realm int, expiresAt int64) string {
	t.Helper()
	claims := auth.Claims{
		UserID: "user-" + characterID, CharacterID: characterID, CharacterName: name,
		ZoneID: zoneID, IssuedAt: time.Now().Unix(), ExpiresAt: expiresAt,
		Nonce:    characterID + "-nonce-" + time.Now().Format("150405.000000000"),
		Protocol: auth.ProtocolVersion,
		Realm:    uint8(realm),
	}
	tok, err := auth.Sign(claims, testKey)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// ticketAccount signs a ticket for an EXPLICIT account/character/ref triple
// (M6-2A §1.1): two accounts may share a legacy character id and display
// name — the global charref in the ticket is what keeps their sessions
// apart.
func ticketAccount(t testing.TB, userID, characterID, name, charRef, zoneID string, realm int, expiresAt int64) string {
	t.Helper()
	claims := auth.Claims{
		UserID: userID, CharacterID: characterID, CharacterName: name,
		ZoneID: zoneID, IssuedAt: time.Now().Unix(), ExpiresAt: expiresAt,
		Nonce:    charRef + "-nonce-" + time.Now().Format("150405.000000000"),
		Protocol: auth.ProtocolVersion,
		Realm:    uint8(realm),
		CharRef:  charRef,
	}
	tok, err := auth.Sign(claims, testKey)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// joinAccount joins one account/character/ref without the shared join
// helpers (they fix the user and leave the ref empty).
func joinAccount(t *testing.T, fx *zoneFixture, userID, characterID, name, charRef string, realm int) *bot {
	t.Helper()
	b := newBotMode(t, fx.addr, false)
	if err := b.auth(ticketAccount(t, userID, characterID, name, charRef, "vado_gris", realm, time.Now().Add(30*time.Second).Unix())); err != nil {
		t.Fatal(err)
	}
	if _, err := b.waitWelcome(2 * time.Second); err != nil {
		t.Fatalf("%s welcome: %v", name, err)
	}
	if err := b.ready(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.waitSnapshotAfter(0, 2*time.Second); err != nil {
		t.Fatalf("%s first snapshot: %v", name, err)
	}
	return b
}

// signNonce signs a ticket with an explicit nonce (for replay tests).
func signNonce(t testing.TB, characterID, name, zoneID, nonce string) (string, error) {
	t.Helper()
	return signNonceWithExpiry(t, characterID, name, zoneID, nonce, time.Now().Add(30*time.Second).Unix())
}

// signNonceWithExpiry signs a ticket with an explicit nonce and expiry.
func signNonceWithExpiry(t testing.TB, characterID, name, zoneID, nonce string, expiresAt int64) (string, error) {
	t.Helper()
	issued := time.Now().Unix()
	if issued > expiresAt-1 {
		issued = expiresAt - 1
	}
	return auth.Sign(auth.Claims{
		UserID: "user-" + characterID, CharacterID: characterID, CharacterName: name,
		ZoneID: zoneID, IssuedAt: issued, ExpiresAt: expiresAt,
		Nonce: nonce, Protocol: auth.ProtocolVersion, Realm: 1,
	}, testKey)
}
