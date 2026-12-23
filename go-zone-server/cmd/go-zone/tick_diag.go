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

func (g *diagGame) DrainEvents() []protocol.Event {
	start := game.MonoNanos()
	out := g.inner.DrainEvents()
	g.diag.ObserveDrain(start, game.MonoNanos(), len(out))
	return out
}

func (g *diagGame) OwnState(entity zone.EntityID, tick uint32) (protocol.OwnState, bool) {
	start := game.MonoNanos()
	out, ok := g.inner.OwnState(entity, tick)
	g.diag.ObserveOwnState(tick, start, game.MonoNanos())
	return out, ok
}

func (g *diagGame) EntityRecords(entity zone.EntityID) []protocol.EntityRecord {
	start := game.MonoNanos()
	out := g.inner.EntityRecords(entity)
	g.diag.ObserveEntityRecords(start, game.MonoNanos(), len(out))
	return out
}

// JoinEvents preserves the optional zone.JoinEvents capability of Adapter.
func (g *diagGame) JoinEvents(tick uint32, who zone.Identity, entity zone.EntityID) []protocol.Event {
	return g.inner.JoinEvents(tick, who, entity)
}

type diagTransport struct {
	inner transport.Transport
	diag  *game.TickDiagnostics
}

func (t *diagTransport) ReadDatagram() (transport.Datagram, error) { return t.inner.ReadDatagram() }

func (t *diagTransport) Send(to transport.Addr, data []byte) error {
	start := game.MonoNanos()
	err := t.inner.Send(to, data)
	t.diag.ObserveSend(start, game.MonoNanos(), len(data))
	return err
}

func (t *diagTransport) Close() error           { return t.inner.Close() }
func (t *diagTransport) Stats() transport.Stats { return t.inner.Stats() }
