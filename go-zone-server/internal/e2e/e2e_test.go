// Package e2e runs the full join -> ready -> move -> attack chain over real
// UDP sockets against a live zone actor, using only the wire protocol (no
// internal shortcuts). It is the acceptance test for the Eldmark movement and
// attack slice.
package e2e

import (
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
	actor   *zone.Actor
	stop    func()
}

func startZone(t *testing.T) *zoneFixture {
	return startZoneImpaired(t, nil)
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
// an explicit session cap (the M6-1 capacity tests use small caps).
func startZoneNamed(t *testing.T, zoneID string, cfg *netsim.Config, maxSessions int) *zoneFixture {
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
	world := game.NewWorld(game.VadoCourtyard())
	world.SpawnDummy(game.VadoDummyPos(), 0, 0)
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
		actor: actor, stop: stopFn}
}

// bot is a minimal protocol client: it owns one UDP socket and records every
// decoded server message.
type bot struct {
	t testing.TB

	conn       *net.UDPConn
	serverAddr *net.UDPAddr
	sessionID  uint64
	seq        uint32

	mu        sync.Mutex
	welcomes  []protocol.Welcome
	rejects   []protocol.Reject
	snapshots []protocol.Snapshot
	events    []protocol.Event
	pongs     []protocol.Pong

	closed chan struct{}
	once   sync.Once
	// inputLead is how many ticks ahead of the newest snapshot the bot numbers
	// its inputs (the real client's TickSync lead); 1 on a zero-RTT link.
	inputLead int
}

func newBot(t testing.TB, addr *net.UDPAddr) *bot {
	conn, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		t.Fatal(err)
	}
	b := &bot{t: t, conn: conn, serverAddr: addr, closed: make(chan struct{})}
	go b.recvLoop()
	t.Cleanup(b.close)
	return b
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
			if _, w, err := protocol.DecodeWelcome(buf[:n]); err == nil {
				b.sessionID = hdr.SessionID
				b.welcomes = append(b.welcomes, w)
			}
		case protocol.MsgReject:
			if _, r, err := protocol.DecodeReject(buf[:n]); err == nil {
				b.rejects = append(b.rejects, r)
			}
		case protocol.MsgSnapshot:
			if _, s, err := protocol.DecodeSnapshot(buf[:n]); err == nil {
				b.snapshots = append(b.snapshots, s)
			}
		case protocol.MsgEvent:
			if _, e, err := protocol.DecodeEvent(buf[:n]); err == nil {
				b.events = append(b.events, e)
			}
		case protocol.MsgPong:
			if _, p, err := protocol.DecodePong(buf[:n]); err == nil {
				b.pongs = append(b.pongs, p)
			}
		}
		b.mu.Unlock()
	}
}

func (b *bot) send(data []byte) error {
	_, err := b.conn.Write(data)
	return err
}

func (b *bot) nextHeader(t uint8) protocol.Header {
	b.seq++
	return protocol.Header{
		Magic: protocol.Magic, Version: protocol.Version, Type: t,
		SessionID: b.sessionID, Sequence: b.seq,
	}
}

func (b *bot) auth(ticket string) error {
	data, err := protocol.EncodeAuth(b.nextHeader(protocol.MsgAuth), protocol.Auth{
		Ticket: []byte(ticket), ClientNonce: uint64(b.seq),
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
	if len(b.snapshots) == 0 {
		return 0
	}
	return b.snapshots[len(b.snapshots)-1].ServerTick
}

func (b *bot) eventAck(seq uint32) error {
	data, err := protocol.EncodeEventAck(b.nextHeader(protocol.MsgEventAck), protocol.EventAck{Seq: seq})
	if err != nil {
		return err
	}
	return b.send(data)
}

func (b *bot) counts() (welcomes, rejects, snapshots, events int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.welcomes), len(b.rejects), len(b.snapshots), len(b.events)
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

// waitSnapshotAfter waits until at least n+1 snapshots arrived and returns the
// newest one.
func (b *bot) waitSnapshotAfter(n int, timeout time.Duration) (protocol.Snapshot, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		if len(b.snapshots) > n {
			s := b.snapshots[len(b.snapshots)-1]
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
	claims := auth.Claims{
		UserID: "user-" + characterID, CharacterID: characterID, CharacterName: name,
		ZoneID: zoneID, IssuedAt: time.Now().Unix(), ExpiresAt: expiresAt,
		Nonce:    characterID + "-nonce-" + time.Now().Format("150405.000000000"),
		Protocol: auth.ProtocolVersion,
	}
	tok, err := auth.Sign(claims, testKey)
	if err != nil {
		t.Fatal(err)
	}
	return tok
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
		Nonce: nonce, Protocol: auth.ProtocolVersion,
	}, testKey)
}
