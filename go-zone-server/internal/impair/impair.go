// Package impair wraps a transport.Transport with deterministic latency, loss
// and duplication for network-condition tests (100 ms RTT, 10 % loss, 5 %
// duplicates...). It lives in the Eldmark Online repo: impairment is a test
// capability of the Go Zone deployment, not part of the TickFire framework.
package impair

import (
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tangfire/tickfire/transport"
)

// Config describes the impairment applied in each direction.
type Config struct {
	// RTT is the full round trip; each direction is delayed RTT/2.
	RTT time.Duration
	// Loss is the per-packet drop probability in [0, 1).
	Loss float64
	// Dup is the per-packet duplication probability in [0, 1).
	Dup float64
	// Seed makes the impairment reproducible.
	Seed int64
}

// Enabled reports whether the config changes anything.
func (c Config) Enabled() bool {
	return c.RTT > 0 || c.Loss > 0 || c.Dup > 0
}

type wrapped struct {
	inner transport.Transport
	cfg   Config

	mu       sync.Mutex
	rngIn    *rand.Rand
	rngOut   *rand.Rand
	delayed  chan transport.Datagram
	outDone  chan struct{}
	closed   atomic.Bool
	dropped  atomic.Uint64
	duped    atomic.Uint64
	sendDrop atomic.Uint64
	sendDup  atomic.Uint64
}

// Wrap returns a transport that delays/drops/duplicates datagrams in both
// directions. The inner transport is closed when the wrapper is closed.
func Wrap(inner transport.Transport, cfg Config) transport.Transport {
	w := &wrapped{
		inner:   inner,
		cfg:     cfg,
		rngIn:   rand.New(rand.NewSource(cfg.Seed + 1)),
		rngOut:  rand.New(rand.NewSource(cfg.Seed + 2)),
		delayed: make(chan transport.Datagram, 1024),
		outDone: make(chan struct{}),
	}
	go w.pump()
	return w
}

// pump reads the inner transport, applies impairment and forwards with delay.
func (w *wrapped) pump() {
	defer close(w.outDone)
	for {
		d, err := w.inner.ReadDatagram()
		if err != nil {
			return
		}
		w.mu.Lock()
		if w.rngIn.Float64() < w.cfg.Loss {
			w.mu.Unlock()
			w.dropped.Add(1)
			continue
		}
		dup := w.rngIn.Float64() < w.cfg.Dup
		w.mu.Unlock()
		if dup {
			w.duped.Add(1)
		}
		w.schedule(d)
		if dup {
			w.schedule(d)
		}
	}
}

// schedule delivers the datagram after the one-way delay.
func (w *wrapped) schedule(d transport.Datagram) {
	delay := w.cfg.RTT / 2
	if delay <= 0 {
		select {
		case w.delayed <- d:
		default:
			w.dropped.Add(1)
		}
		return
	}
	time.AfterFunc(delay, func() {
		if w.closed.Load() {
			return
		}
		select {
		case w.delayed <- d:
		default:
			w.dropped.Add(1)
		}
	})
}

func (w *wrapped) ReadDatagram() (transport.Datagram, error) {
	select {
	case d := <-w.delayed:
		return d, nil
	case <-w.outDone:
		// Drain whatever is still queued before reporting the close.
		select {
		case d := <-w.delayed:
			return d, nil
		default:
			return transport.Datagram{}, transport.ErrClosed
		}
	}
}

// Send applies the same impairment to outgoing datagrams.
func (w *wrapped) Send(to transport.Addr, data []byte) error {
	w.mu.Lock()
	if w.rngOut.Float64() < w.cfg.Loss {
		w.mu.Unlock()
		w.sendDrop.Add(1)
		return nil // dropped on purpose: reported as success like a real UDP send
	}
	dup := w.rngOut.Float64() < w.cfg.Dup
	w.mu.Unlock()
	if dup {
		w.sendDup.Add(1)
	}
	w.sendDelayed(to, data)
	if dup {
		w.sendDelayed(to, data)
	}
	return nil
}

func (w *wrapped) sendDelayed(to transport.Addr, data []byte) {
	delay := w.cfg.RTT / 2
	send := func() {
		if w.closed.Load() {
			return
		}
		// Copy: the caller may reuse the buffer after Send returns.
		clone := make([]byte, len(data))
		copy(clone, data)
		_ = w.inner.Send(to, clone)
	}
	if delay <= 0 {
		send()
		return
	}
	time.AfterFunc(delay, send)
}

func (w *wrapped) Close() error {
	if w.closed.Swap(true) {
		return nil
	}
	err := w.inner.Close()
	<-w.outDone
	return err
}

func (w *wrapped) Stats() transport.Stats {
	s := w.inner.Stats()
	return s
}

// ImpairStats exposes the impairment counters for assertions.
func (w *wrapped) ImpairStats() (dropped, duped, sendDrop, sendDup uint64) {
	return w.dropped.Load(), w.duped.Load(), w.sendDrop.Load(), w.sendDup.Load()
}

// AsImpaired narrows a wrapped transport for counter access in tests.
func AsImpaired(t transport.Transport) (dropped, duped, sendDrop, sendDup uint64, ok bool) {
	w, is := t.(*wrapped)
	if !is {
		return 0, 0, 0, 0, false
	}
	d, du, sd, su := w.ImpairStats()
	return d, du, sd, su, true
}
