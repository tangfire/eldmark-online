package main

// M7-03 §C: cmd/go-zone wrappers for the bounded tick diagnostics. They are
// installed ONLY when -tick-diag is set and forward every zone.Game /
// JoinEvents / transport.Transport call unchanged; the wrappers only add
// monotonic timestamps around the actor's calls so /debug/tick-diag can
// attribute one tick's time to Adapter.Step/World phases, DrainEvents,
// snapshot OwnState/EntityRecords, transport sends, and unobserved gaps.

import (
	"sync/atomic"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/game"
	"github.com/tangfire/tickfire/protocol"
	"github.com/tangfire/tickfire/transport"
	"github.com/tangfire/tickfire/zone"
)

type diagGame struct {
	inner *game.Adapter
	diag  *game.TickDiagnostics
	live  atomic.Int64
}

func (g *diagGame) Join(tick uint32, who zone.Identity) (zone.EntityID, bool) {
	id, ok := g.inner.Join(tick, who)
	if ok {
		g.diag.SetActiveClients(int(g.live.Add(1)))
	}
	return id, ok
}

func (g *diagGame) Leave(entity zone.EntityID, reason uint8) {
	g.inner.Leave(entity, reason)
	n := g.live.Add(-1)
	if n < 0 {
		n = 0
	}
	g.diag.SetActiveClients(int(n))
}

func (g *diagGame) Step(tick uint32, inputs map[zone.EntityID]protocol.Input, rewind map[zone.EntityID]zone.RewindParams) {
	g.inner.Step(tick, inputs, rewind)
}

// DrainEvents/OwnState/EntityRecords are observed inside Adapter itself
// (Adapter.diag is the same TickDiagnostics). Forwarding without a second
// Observe* call avoids double-counting drain/snapshot time and event counts
// that M7-03's wrapper accidentally duplicated.
func (g *diagGame) DrainEvents() []protocol.Event { return g.inner.DrainEvents() }

func (g *diagGame) OwnState(entity zone.EntityID, tick uint32) (protocol.OwnState, bool) {
	return g.inner.OwnState(entity, tick)
}

func (g *diagGame) EntityRecords(entity zone.EntityID) []protocol.EntityRecord {
	return g.inner.EntityRecords(entity)
}

// JoinEvents preserves the optional zone.JoinEvents capability of Adapter.
func (g *diagGame) JoinEvents(tick uint32, who zone.Identity, entity zone.EntityID) []protocol.Event {
	return g.inner.JoinEvents(tick, who, entity)
}

type diagTransport struct {
	inner transport.Transport
	diag  *game.TickDiagnostics
}

func (t *diagTransport) ReadDatagram() (transport.Datagram, error) {
	d, err := t.inner.ReadDatagram()
	if err == nil && len(d.Data) > 0 {
		if hdr, herr := protocol.DecodeHeader(d.Data); herr == nil {
			t.diag.ObserveIncoming(hdr.Type)
			switch hdr.Type {
			case protocol.MsgEventAck:
				t.diag.ObserveAckItems(1)
			case protocol.MsgEventAckBatch:
				if _, ack, aerr := protocol.DecodeEventAckBatch(d.Data); aerr == nil {
					t.diag.ObserveAckItems(len(ack.Seqs))
				}
			}
		} else {
			t.diag.ObserveIncoming(0)
		}
	}
	return d, err
}

func (t *diagTransport) Send(to transport.Addr, data []byte) error {
	start := game.MonoNanos()
	err := t.inner.Send(to, data)
	end := game.MonoNanos()
	if hdr, herr := protocol.DecodeHeader(data); herr == nil {
		if hdr.Type == protocol.MsgEventBatch {
			if _, evs, eerr := protocol.DecodeEventBatch(data); eerr == nil {
				t.diag.ObserveWireBatchSend(start, end, hdr.SessionID, evs, len(data))
				return err
			}
		}
		var evKind uint8
		var evSeq uint32
		if hdr.Type == protocol.MsgEvent {
			if _, ev, eerr := protocol.DecodeEvent(data); eerr == nil {
				evKind, evSeq = ev.Kind, ev.Seq
			}
		}
		t.diag.ObserveWireSend(start, end, hdr.Type, hdr.SessionID, evKind, evSeq, len(data))
		return err
	}
	t.diag.ObserveWireSend(start, end, 0, 0, 0, 0, len(data))
	return err
}

func (t *diagTransport) Close() error           { return t.inner.Close() }
func (t *diagTransport) Stats() transport.Stats { return t.inner.Stats() }
