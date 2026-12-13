package zone

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/auth"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/protocol"
	"github.com/tangfire/eldmark-online/go-zone-server/internal/transport"
)

// Timing constants (60 Hz unless noted).
const (
	// TimeoutTicks removes a session that has gone silent (10 s).
	TimeoutTicks = 600
	// LoadingTimeoutTicks kicks a session that authenticated but never sent
	// READY (3600 ticks = 60 s, matching the original LOADING timeout).
	LoadingTimeoutTicks = 3600
	// EventRetransmitTicks is the gap between reliable-event retransmissions
	// (100 ms at 60 Hz).
	EventRetransmitTicks = 6
	// EventMaxSends bounds the retransmission of one event (3 s).
	EventMaxSends = 30
	// InputBatchesPerSecond caps input batch rate per session.
	InputBatchesPerSecond = 200
	// AuthAttemptsPerMinute caps join attempts per address.
	AuthAttemptsPerMinute = 60
	// ControlDrainMax bounds how many control messages one tick processes.
	ControlDrainMax = 256
)

// SpawnPoint is one entry of the zone's round-robin spawn table.
type SpawnPoint struct {
	Pos game.Vec3
	Yaw float64
}

// Config configures a zone actor.
type Config struct {
	ZoneID      string
	TickRate    int
	TicketKey   []byte
	Arena       game.Arena
	Spawns      []SpawnPoint
	MaxSessions int
	SpawnDummy  bool
	DummyPos    game.Vec3
	DummyYaw    float64
	Metrics     *Metrics
	Logger      *slog.Logger
}

// ControlKind classifies messages handed from the reader to the actor.
type ControlKind int

const (
	CtrlAuth ControlKind = iota
	CtrlReady
	CtrlLeave
	CtrlEventAck
	CtrlOther
)

// ControlMessage is one non-input datagram routed to the actor.
type ControlMessage struct {
	Kind     ControlKind
	From     transport.Addr
	Header   protocol.Header
	Payload  []byte
	Received time.Time
}

// Actor is the single writer of one zone's state (blueprint B1). Everything
// that mutates sessions, the world or queues happens inside Run's tick loop.
type Actor struct {
	cfg   Config
	tx    transport.Transport
	world *game.World
	sched *Scheduler
	m     *Metrics
	log   *slog.Logger

	controlCh chan ControlMessage
	nonces    *auth.NonceCache

	// sessionIndex lets the reader resolve a session id without touching the
	// actor-owned maps.
	sessionIndex sync.Map

	sessions      map[uint64]*Session
	byAddr        map[string]uint64
	byCharacter   map[string]uint64
	spawnRound    int
	nextSessionID uint64
	tick          uint32
	// tickMirror lets the reader read the tick without a data race.
	tickMirror atomic.Uint32

	// authRate tracks join attempts per address within a sliding minute.
	authRate map[string]*rateWindow

	// pendingForce marks sessions that need an immediate snapshot (spawn).
	pendingForce map[uint64]bool
}

type rateWindow struct {
	start time.Time
	count int
}

// NewActor wires a zone actor on top of a transport.
func NewActor(cfg Config, tx transport.Transport) *Actor {
	if cfg.TickRate <= 0 {
		cfg.TickRate = 60
	}
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = 32
	}
	if cfg.Metrics == nil {
		cfg.Metrics = NewMetrics()
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	interval := time.Second / time.Duration(cfg.TickRate)
	return &Actor{
		cfg: cfg, tx: tx,
		world:        game.NewWorld(cfg.Arena),
		sched:        NewScheduler(interval),
		m:            cfg.Metrics,
		log:          cfg.Logger,
		controlCh:    make(chan ControlMessage, 1024),
		nonces:       auth.NewNonceCache(),
		sessions:     make(map[uint64]*Session),
		byAddr:       make(map[string]uint64),
		byCharacter:  make(map[string]uint64),
		authRate:     make(map[string]*rateWindow),
		pendingForce: make(map[uint64]bool),
	}
}

// ControlChannel is where the reader pushes non-input messages. It is bounded:
// when full the message is dropped and counted (never blocks the reader).
func (a *Actor) ControlChannel() chan<- ControlMessage { return a.controlCh }

// CurrentTick is the actor's tick, readable by the reader for PONG replies.
func (a *Actor) CurrentTick() uint32 { return a.tickMirror.Load() }

// World exposes the world for tests (only the actor mutates it in Run).
func (a *Actor) World() *game.World { return a.world }

// Metrics exposes the zone metrics.
func (a *Actor) Metrics() *Metrics { return a.m }

// LookupSession lets the reader resolve a session id to its mailbox.
func (a *Actor) LookupSession(id uint64) *Session {
	if s, ok := a.sessionIndex.Load(id); ok {
		return s.(*Session)
	}
	return nil
}

// Run drives the fixed-tick loop until stop is closed.
func (a *Actor) Run(stop <-chan struct{}) {
	if a.cfg.SpawnDummy && a.world.Entity(1) == nil {
		a.world.SpawnDummy(a.cfg.DummyPos, a.cfg.DummyYaw)
	}
	for {
		lag, reset := a.sched.Wait()
		select {
		case <-stop:
			return
		default:
		}
		a.tick++
		a.tickMirror.Store(a.tick)
		start := time.Now()
		a.step()
		a.m.ObserveTick(time.Since(start), lag, reset, a.sched.Interval)
	}
}

// step is one full tick in the canonical order: control -> inputs -> simulate
// -> events -> snapshots -> retransmits -> housekeeping.
func (a *Actor) step() {
	tick := a.tick
	a.drainControl(tick)
	a.collectInputs(tick)
	a.world.Step(tick, a.buildInputs(tick))
	a.fanoutEvents(tick)
	a.sendSnapshots(tick)
	a.retransmitEvents(tick)
	a.housekeeping(tick)
	a.m.SetSessions(len(a.sessions))
}

// ---- control plane ----

func (a *Actor) drainControl(tick uint32) {
	for i := 0; i < ControlDrainMax; i++ {
		select {
		case msg := <-a.controlCh:
			a.handleControl(msg, tick)
		default:
			return
		}
	}
	if len(a.controlCh) > cap(a.controlCh)*3/4 {
		a.m.IncControlDrops()
	}
}

func (a *Actor) handleControl(msg ControlMessage, tick uint32) {
	if s := a.sessions[msg.Header.SessionID]; s != nil && msg.Header.Sequence > s.lastClientSeq {
		s.lastClientSeq = msg.Header.Sequence
		s.LastHeard.Store(tick)
	}
	switch msg.Kind {
	case CtrlAuth:
		a.handleAuth(msg, tick)
	case CtrlReady:
		a.handleReady(msg.Header.SessionID, tick)
	case CtrlLeave:
		a.handleLeave(msg.Header.SessionID, tick)
	case CtrlEventAck:
		a.handleEventAck(msg)
	}
}

func (a *Actor) handleAuth(msg ControlMessage, tick uint32) {
	_, authMsg, err := protocol.DecodeAuth(msg.Payload)
	if err != nil {
		a.m.IncAuthRejected()
		return
	}
	addr := msg.From.String()
	if !a.allowAuth(addr) {
		a.m.IncAuthRateLimit()
		a.sendReject(msg.From, protocol.RejectRateLimit, "too many attempts")
		return
	}
	claims, err := auth.Verify(string(authMsg.Ticket), a.cfg.TicketKey, time.Now(), a.cfg.ZoneID)
	if err != nil {
		a.m.IncAuthRejected()
		a.sendReject(msg.From, rejectCodeFor(err), err.Error())
		return
	}
	if err := a.nonces.Use(claims.Nonce, claims.ExpiresAt, time.Now()); err != nil {
		a.m.IncAuthRejected()
		a.sendReject(msg.From, protocol.RejectReplay, err.Error())
		return
	}
	// Single session per character: a new join evicts the old one.
	if oldID, ok := a.byCharacter[claims.CharacterID]; ok {
		if old := a.sessions[oldID]; old != nil {
			a.m.IncKickDuplicate()
			a.removeSession(old, tick, protocol.DespawnKick, "duplicate login")
		}
	}
	if len(a.sessions) >= a.cfg.MaxSessions {
		a.m.IncAuthRejected()
		a.sendReject(msg.From, protocol.RejectFull, "zone full")
		return
	}

	a.nextSessionID++
	s := &Session{
		ID: a.nextSessionID, Addr: msg.From,
		UserID: claims.UserID, CharacterID: claims.CharacterID, Name: claims.CharacterName,
		State: StateAuthenticated, JoinedTick: tick,
	}
	s.LastHeard.Store(tick)
	a.sessions[s.ID] = s
	a.byAddr[addr] = s.ID
	a.byCharacter[s.CharacterID] = s.ID
	a.sessionIndex.Store(s.ID, s)
	a.m.IncAuthAccepted()

	welcome := protocol.Welcome{
		ServerTick: tick,
		SimVersion: protocol.SimVersion,
		NetID:      0, // assigned on READY
		ZoneID:     a.cfg.ZoneID,
		Name:       s.Name,
	}
	data, err := protocol.EncodeWelcome(a.header(protocol.MsgWelcome, s), welcome)
	if err != nil {
		a.log.Error("encode welcome", "err", err)
		return
	}
	a.sendTo(s, data)
}

func (a *Actor) handleReady(id uint64, tick uint32) {
	s := a.sessions[id]
	if s == nil || s.State != StateAuthenticated {
		return
	}
	sp := a.cfg.Spawns[a.spawnRound%len(a.cfg.Spawns)]
	a.spawnRound++
	e := a.world.SpawnPlayer(s.Name, sp.Pos, sp.Yaw)
	s.Entity = e
	s.Queue = NewInputQueue()
	s.Queue.Reset(tick, game.NeutralInput(tick))
	s.State = StateInWorld
	s.ReadyTick = tick
	a.pendingForce[s.ID] = true
}

func (a *Actor) handleLeave(id uint64, tick uint32) {
	if s := a.sessions[id]; s != nil {
		a.removeSession(s, tick, protocol.DespawnLeave, "client leave")
	}
}

func (a *Actor) handleEventAck(msg ControlMessage) {
	_, ack, err := protocol.DecodeEventAck(msg.Payload)
	if err != nil {
		return
	}
	s := a.sessions[msg.Header.SessionID]
	if s == nil || ack.Seq <= s.lastEventAck {
		return
	}
	if ack.Seq > s.nextEventSeq {
		ack.Seq = s.nextEventSeq
	}
	acked := uint64(0)
	kept := s.pendingEvts[:0]
	for _, p := range s.pendingEvts {
		if p.ev.Seq <= ack.Seq {
			acked++
			continue
		}
		kept = append(kept, p)
	}
	s.pendingEvts = kept
	s.lastEventAck = ack.Seq
	a.m.IncEventsAcked(acked)
}

// removeSession tears a session down and unregisters it everywhere.
func (a *Actor) removeSession(s *Session, tick uint32, reason uint8, why string) {
	if s.State == StateClosed {
		return
	}
	if s.Entity != nil {
		a.world.RemoveEntity(s.Entity.NetID, reason)
	}
	s.State = StateClosed
	delete(a.sessions, s.ID)
	if id, ok := a.byAddr[s.Addr.String()]; ok && id == s.ID {
		delete(a.byAddr, s.Addr.String())
	}
	if id, ok := a.byCharacter[s.CharacterID]; ok && id == s.ID {
		delete(a.byCharacter, s.CharacterID)
	}
	a.sessionIndex.Delete(s.ID)
	delete(a.pendingForce, s.ID)
	a.log.Info("session removed", "session", s.ID, "char", s.CharacterID, "reason", why, "tick", tick)
}

func rejectCodeFor(err error) uint8 {
	switch err {
	case auth.ErrExpired:
		return protocol.RejectExpired
	case auth.ErrReplay:
		return protocol.RejectReplay
	case auth.ErrZone:
		return protocol.RejectWrongZone
	case auth.ErrVersion:
		return protocol.RejectVersion
	default:
		return protocol.RejectBadTicket
	}
}

func (a *Actor) allowAuth(addr string) bool {
	now := time.Now()
	w := a.authRate[addr]
	if w == nil || now.Sub(w.start) >= time.Minute {
		a.authRate[addr] = &rateWindow{start: now, count: 1}
		// Opportunistic prune so the map cannot grow unbounded.
		if len(a.authRate) > 4096 {
			for k, v := range a.authRate {
				if now.Sub(v.start) >= time.Minute {
					delete(a.authRate, k)
				}
			}
		}
		return true
	}
	w.count++
	return w.count <= AuthAttemptsPerMinute
}

// ---- inputs ----

// collectInputs pops each session's newest batch (latest wins) and pushes its
// records into the per-player input queue with window validation.
func (a *Actor) collectInputs(tick uint32) {
	for _, s := range a.sessions {
		if s.State != StateInWorld || s.Entity == nil {
			continue
		}
		batch, viewOffsetQ, clientSeq, ok := s.TakeLatestInput()
		if !ok {
			continue
		}
		if clientSeq > s.lastClientSeq {
			s.lastClientSeq = clientSeq
		}
		// Rate limit: count batches per second window.
		now := time.Now()
		if now.Sub(s.rateWindowStart) >= time.Second {
			s.rateWindowStart = now
			s.batchesThisSecond = 0
		}
		s.batchesThisSecond++
		if s.batchesThisSecond > InputBatchesPerSecond {
			s.inputsRejected++
			a.m.IncInputsRejected(uint64(len(batch.Inputs)))
			continue
		}
		accepted := uint64(0)
		for _, in := range batch.Inputs {
			if s.Queue.Push(in, viewOffsetQ, tick) == PushAccepted {
				accepted++
			} else {
				s.inputsRejected++
			}
		}
		s.inputsAccepted += accepted
		a.m.IncInputsAccepted(accepted)
		if accepted == 0 {
			a.m.IncInputsRejected(uint64(len(batch.Inputs)))
		}
	}
}

// buildInputs consumes one input per player for this tick and refreshes the
// rewind parameters the combat resolver reads.
func (a *Actor) buildInputs(tick uint32) map[uint16]game.Input {
	inputs := make(map[uint16]game.Input, len(a.sessions))
	for _, s := range a.sessions {
		if s.State != StateInWorld || s.Entity == nil {
			continue
		}
		in := s.Queue.Take(tick)
		inputs[s.Entity.NetID] = game.FromProtocol(in)
		vo, lead := s.Queue.RewindParams(tick)
		s.Entity.ViewOffsetQ = vo
		s.Entity.InputLead = lead
		s.Entity.TypicalLead = s.Queue.TypicalLead(tick)
	}
	return inputs
}

// ---- events ----

// fanoutEvents assigns a per-session sequence to every world event and queues
// it for reliable delivery (retransmit until acked or bounded out).
func (a *Actor) fanoutEvents(tick uint32) {
	bodies := a.world.DrainEvents()
	if len(bodies) == 0 {
		return
	}
	for _, s := range a.sessions {
		if s.State != StateInWorld {
			continue
		}
		for _, b := range bodies {
			// Do not echo a body's own despawn back to the leaver.
			if b.Kind == protocol.EventDespawn && s.Entity != nil && b.Target == s.Entity.NetID {
				continue
			}
			s.nextEventSeq++
			ev := protocol.Event{
				Seq: s.nextEventSeq, Tick: b.Tick, Kind: b.Kind,
				Attacker: b.Attacker, Target: b.Target, Amount: b.Amount,
				DamageType: b.DamageType, HitFlags: b.HitFlags, AttackID: b.AttackID,
				Killer: b.Killer, Name: b.Name,
				X: float32(b.X), Y: float32(b.Y), Z: float32(b.Z), Yaw: float32(b.Yaw),
				MaxHealth: b.MaxHealth, Reason: b.Reason,
			}
			s.pendingEvts = append(s.pendingEvts, pendingEvent{ev: ev, sentTick: tick, sends: 1})
			a.sendEvent(s, ev)
		}
	}
}

func (a *Actor) sendEvent(s *Session, ev protocol.Event) {
	data, err := protocol.EncodeEvent(a.header(protocol.MsgEvent, s), ev)
	if err != nil {
		return
	}
	if a.sendTo(s, data) == nil {
		a.m.IncEventsSent()
	}
}

// retransmitEvents resends pending events that were not acked yet.
func (a *Actor) retransmitEvents(tick uint32) {
	for _, s := range a.sessions {
		if len(s.pendingEvts) == 0 {
			continue
		}
		kept := s.pendingEvts[:0]
		for _, p := range s.pendingEvts {
			if tick-p.sentTick < EventRetransmitTicks {
				kept = append(kept, p)
				continue
			}
			if p.sends >= EventMaxSends {
				a.m.AddEventsDropped(1)
				continue
			}
			p.sentTick = tick
			p.sends++
			a.sendEvent(s, p.ev)
			kept = append(kept, p)
		}
		s.pendingEvts = kept
	}
}

// ---- snapshots ----

func (a *Actor) sendSnapshots(tick uint32) {
	interval := 2 // 30 Hz snapshots at 60 Hz ticks
	for _, s := range a.sessions {
		if s.State != StateInWorld || s.Entity == nil {
			continue
		}
		force := a.pendingForce[s.ID]
		if !force && int(tick)%interval != int(s.Entity.NetID)%interval {
			continue
		}
		delete(a.pendingForce, s.ID)
		a.sendSnapshot(s, tick, interval)
	}
}

func (a *Actor) sendSnapshot(s *Session, tick uint32, interval int) {
	subs := s.Queue.TotalSubstitutions() - s.lastSentSubs
	s.lastSentSubs += subs
	snap := protocol.Snapshot{
		ServerTick:    tick,
		InputAckTick:  s.Queue.AckTick(),
		InputMargin:   s.Queue.PopMinLead(),
		Substitutions: uint16(subs),
		Own:           a.world.BuildOwnState(s.Entity, tick),
		Entities:      a.world.EntityRecords(s.Entity.NetID),
	}
	data, err := protocol.EncodeSnapshot(a.header(protocol.MsgSnapshot, s), snap)
	if err != nil {
		// Over budget: drop the entities section rather than the whole tick.
		snap.Entities = nil
		data, err = protocol.EncodeSnapshot(a.header(protocol.MsgSnapshot, s), snap)
		if err != nil {
			return
		}
	}
	if a.sendTo(s, data) == nil {
		a.m.IncSnapshots()
	}
}

// ---- housekeeping ----

func (a *Actor) housekeeping(tick uint32) {
	for _, s := range a.sessions {
		last := s.LastHeard.Load()
		if tick > last && tick-last > TimeoutTicks {
			a.m.IncKickTimeout()
			a.removeSession(s, tick, protocol.DespawnKick, "timeout")
			continue
		}
		if s.State == StateAuthenticated && tick-s.JoinedTick > LoadingTimeoutTicks {
			a.m.IncKickLoading()
			a.removeSession(s, tick, protocol.DespawnKick, "loading timeout")
		}
	}
}

// ---- send helpers ----

func (a *Actor) header(t uint8, s *Session) protocol.Header {
	h := protocol.Header{Magic: protocol.Magic, Version: protocol.Version, Type: t}
	if s != nil {
		h.SessionID = s.ID
		s.outSeq++
		h.Sequence = s.outSeq
		h.Ack = s.lastClientSeq
	}
	return h
}

func (a *Actor) sendTo(s *Session, data []byte) error {
	if err := a.tx.Send(s.Addr, data); err != nil {
		a.m.IncSendErrors()
		return err
	}
	return nil
}

func (a *Actor) sendReject(to transport.Addr, code uint8, reason string) {
	data, err := protocol.EncodeReject(protocol.Header{
		Magic: protocol.Magic, Version: protocol.Version, Type: protocol.MsgReject,
	}, protocol.Reject{Code: code, Reason: reason})
	if err != nil {
		return
	}
	if err := a.tx.Send(to, data); err != nil {
		a.m.IncSendErrors()
	}
}

// ReadLoop is the transport reader: it decodes only the header, routes input
// batches into per-session mailboxes, answers pings and forwards the rest to
// the actor's control channel. It never blocks on the actor.
func ReadLoop(tx transport.Transport, a *Actor, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		default:
		}
		d, err := tx.ReadDatagram()
		if err != nil {
			if err == transport.ErrClosed {
				return
			}
			continue
		}
		hdr, err := protocol.DecodeHeader(d.Data)
		if err != nil {
			a.m.IncBadDatagrams()
			continue
		}
		if hdr.Type == protocol.MsgAuth {
			a.pushControl(ControlMessage{
				Kind: CtrlAuth, From: d.From, Header: hdr, Payload: d.Data, Received: d.At,
			})
			continue
		}
		s := a.LookupSession(hdr.SessionID)
		if s == nil {
			a.m.IncUnknownSession()
			continue
		}
		s.LastHeard.Store(a.CurrentTick())
		switch hdr.Type {
		case protocol.MsgInputBatch:
			_, batch, err := protocol.DecodeInputBatch(d.Data)
			if err != nil {
				a.m.IncBadDatagrams()
				continue
			}
			if s.PushLatestInput(batch, batch.ViewOffsetQ, hdr.Sequence) {
				a.m.IncInputOverwrite(1)
			}
		case protocol.MsgPing:
			_, ping, err := protocol.DecodePing(d.Data)
			if err != nil {
				a.m.IncBadDatagrams()
				continue
			}
			pong, err := protocol.EncodePong(protocol.Header{
				Magic: protocol.Magic, Version: protocol.Version, Type: protocol.MsgPong,
				SessionID: s.ID,
			}, protocol.Pong{ClientTime: ping.ClientTime, ServerTick: a.CurrentTick()})
			if err == nil {
				if err := tx.Send(d.From, pong); err != nil {
					a.m.IncSendErrors()
				}
			}
		default:
			kind := CtrlOther
			switch hdr.Type {
			case protocol.MsgReady:
				kind = CtrlReady
			case protocol.MsgLeave:
				kind = CtrlLeave
			case protocol.MsgEventAck:
				kind = CtrlEventAck
			}
			a.pushControl(ControlMessage{
				Kind: kind, From: d.From, Header: hdr, Payload: d.Data, Received: d.At,
			})
		}
	}
}

func (a *Actor) pushControl(msg ControlMessage) {
	select {
	case a.controlCh <- msg:
	default:
		a.m.IncControlDrops()
	}
}
