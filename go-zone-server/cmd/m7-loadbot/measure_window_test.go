package main

import (
	"net"
	"testing"
	"time"

	"github.com/tangfire/tickfire/protocol"
	"github.com/tangfire/tickfire/transport"
)

func listenLoopback(t *testing.T) *net.UDPConn {
	t.Helper()
	pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	return pc
}

func dialLoopbackClient(t *testing.T, server *net.UDPConn, autoAck bool) *client {
	t.Helper()
	conn, err := net.DialUDP("udp4", nil, server.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	c := &client{
		conn: conn, autoAck: autoAck, closed: make(chan struct{}),
		asm: protocol.NewSnapshotAssembler(), sessionID: 1,
		version: protocol.VersionV4, wantedVersion: protocol.VersionV4,
		eventBatch: true, ackBatch: true,
	}
	t.Cleanup(func() { c.close() })
	return c
}

func readAckDatagram(t *testing.T, server *net.UDPConn) []byte {
	t.Helper()
	if err := server.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2048)
	n, _, err := server.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("server read ack: %v", err)
	}
	return append([]byte(nil), buf[:n]...)
}

// Real loopback UDP: one inbound datagram's receive accounting and ACK
// outcome are attributed to exactly one window, including cut points between
// deliver and ACK, single events, batches and duplicate arrivals.
func TestMeasurementWindowDatagramAttribution(t *testing.T) {
	server := listenLoopback(t)
	c := dialLoopbackClient(t, server, true)
	defer measurementEnd()
	measurementBegin()

	// Single event, window open: actual UDP ACK observed.
	c.mu.Lock()
	c.deliverEventLocked(protocol.Event{Kind: protocol.EventHit, Seq: 1, Tick: 1}, true)
	c.sendAcksLocked([]uint32{1}, false, true)
	c.mu.Unlock()
	ack := readAckDatagram(t, server)
	_, single, err := protocol.DecodeEventAck(ack)
	if err != nil || single.Seq != 1 {
		t.Fatalf("single ack decode: %+v %v", single, err)
	}

	// Batch of two, with a duplicate arrival inside the same window: one
	// MsgEventAckBatch carries both seqs; duplicates are counted and re-acked.
	c.mu.Lock()
	c.deliverEventLocked(protocol.Event{Kind: protocol.EventHit, Seq: 2, Tick: 2}, true)
	c.deliverEventLocked(protocol.Event{Kind: protocol.EventHit, Seq: 2, Tick: 2}, true)
	c.deliverEventLocked(protocol.Event{Kind: protocol.EventSpawn, Seq: 3, Tick: 2}, true)
	c.sendAcksLocked([]uint32{2, 2, 3}, true, true)
	c.mu.Unlock()
	ack = readAckDatagram(t, server)
	_, batch, err := protocol.DecodeEventAckBatch(ack)
	if err != nil || len(batch.Seqs) != 3 || batch.Seqs[0] != 2 || batch.Seqs[2] != 3 {
		t.Fatalf("batch ack decode: %+v %v", batch, err)
	}
	// Closed window: same operations must not touch any window counter.
	c.mu.Lock()
	c.deliverEventLocked(protocol.Event{Kind: protocol.EventHit, Seq: 4, Tick: 3}, false)
	c.sendAcksLocked([]uint32{4}, true, false)
	c.mu.Unlock()
	ack = readAckDatagram(t, server)
	if _, b4, err := protocol.DecodeEventAckBatch(ack); err != nil || len(b4.Seqs) != 1 || b4.Seqs[0] != 4 {
		t.Fatalf("closed-window ack decode: %+v %v", b4, err)
	}
	var winEvents uint64
	for k := 0; k < 7; k++ {
		winEvents += c.evWin[k].Load()
	}
	if winEvents != 4 || c.dupWin.Load() != 1 {
		t.Fatalf("window events=%d dup=%d, want 4/1", winEvents, c.dupWin.Load())
	}
	if c.acksWin.Load() != 2 || c.ackSingleWin.Load() != 1 || c.ackBatchWin.Load() != 1 ||
		c.ackItemWin.Load() != 4 || c.ackEncodeErrWin.Load() != 0 || c.ackWriteErrWin.Load() != 0 {
		t.Fatalf("window ack acks=%d single=%d batch=%d items=%d enc=%d write=%d",
			c.acksWin.Load(), c.ackSingleWin.Load(), c.ackBatchWin.Load(), c.ackItemWin.Load(),
			c.ackEncodeErrWin.Load(), c.ackWriteErrWin.Load())
	}
	if c.acksTotal.Load() != 3 || c.ackSingleTotal.Load() != 1 || c.ackBatchTotal.Load() != 2 || c.ackItemTotal.Load() != 5 {
		t.Fatalf("total ack acks=%d single=%d batch=%d items=%d",
			c.acksTotal.Load(), c.ackSingleTotal.Load(), c.ackBatchTotal.Load(), c.ackItemTotal.Load())
	}
}

// A datagram read while the window is open holds the read lock; closing the
// window must wait for its receive + ACK accounting to complete even if the
// test pauses between deliver and ACK, so the ACK cannot fall in the next
// window.
func TestMeasurementEndWaitsForInFlightDatagram(t *testing.T) {
	server := listenLoopback(t)
	c := dialLoopbackClient(t, server, true)
	entered := make(chan struct{})
	release := make(chan struct{})
	c.afterDeliverHook = func() {
		close(entered)
		<-release
	}
	go c.recvLoop()
	defer measurementEnd()
	measurementBegin()
	// Build a real v4 batch datagram and send it from the server socket to
	// the connected client socket.
	pkt, err := protocol.EncodeEventBatch(protocol.Header{
		Magic: protocol.Magic, Version: protocol.VersionV4, Type: protocol.MsgEventBatch,
		SessionID: 1, Sequence: 1,
	}, []protocol.Event{{Seq: 1, Tick: 1, Kind: protocol.EventHit}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.WriteToUDP(pkt, c.conn.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("client never processed datagram")
	}
	closed := make(chan struct{})
	go func() {
		measurementEnd()
		close(closed)
	}()
	select {
	case <-closed:
		t.Fatal("measurementEnd returned while window-attributed datagram was still in flight")
	case <-time.After(80 * time.Millisecond):
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("measurementEnd did not return after in-flight processing finished")
	}
	ack := readAckDatagram(t, server)
	if _, b, err := protocol.DecodeEventAckBatch(ack); err != nil || len(b.Seqs) != 1 || b.Seqs[0] != 1 {
		t.Fatalf("ack=%+v err=%v", b, err)
	}
	if c.evWin[1].Load() != 1 || c.ackItemWin.Load() != 1 || c.ackBatchWin.Load() != 1 {
		t.Fatalf("post-close counts evWin=%d ackItems=%d ackBatch=%d, want 1/1/1",
			c.evWin[1].Load(), c.ackItemWin.Load(), c.ackBatchWin.Load())
	}
	// Next window must start clean from the previous datagram.
	measurementBegin()
	c.mu.Lock()
	c.deliverEventLocked(protocol.Event{Kind: protocol.EventHit, Seq: 2, Tick: 2}, true)
	c.sendAcksLocked([]uint32{2}, true, true)
	c.mu.Unlock()
	_ = readAckDatagram(t, server)
	if c.evWin[1].Load() != 2 || c.ackItemWin.Load() != 2 {
		t.Fatalf("second window cumulative ev=%d items=%d, want 2/2", c.evWin[1].Load(), c.ackItemWin.Load())
	}
}

// ACK write failures are recorded separately from successful datagrams and
// seq items, in both total and window counters.
func TestAckWriteFailureCounters(t *testing.T) {
	server := listenLoopback(t)
	c := dialLoopbackClient(t, server, true)
	if err := c.conn.Close(); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.sendAcksLocked([]uint32{1, 2}, true, true) // one failed batch datagram, 2 items
	c.sendAcksLocked([]uint32{3}, false, true)   // one failed single datagram, 1 item
	c.mu.Unlock()
	if c.ackWriteErrWin.Load() != 2 || c.ackWriteErrItemsWin.Load() != 3 ||
		c.ackWriteErrTotal.Load() != 2 || c.ackWriteErrItemsTotal.Load() != 3 {
		t.Fatalf("write failure counters win=%d/%d total=%d/%d",
			c.ackWriteErrWin.Load(), c.ackWriteErrItemsWin.Load(),
			c.ackWriteErrTotal.Load(), c.ackWriteErrItemsTotal.Load())
	}
	if c.acksWin.Load() != 0 || c.ackItemWin.Load() != 0 {
		t.Fatalf("failed writes were also counted as success: acks=%d items=%d", c.acksWin.Load(), c.ackItemWin.Load())
	}
}

var _ = transport.UDPAddr{}
