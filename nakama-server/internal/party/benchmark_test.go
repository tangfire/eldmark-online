package party

// Lightweight benchmarks (M6-2C.1f): invitation, acceptance, the expiry
// sweep over a large batch, snapshot copying and (in partywire) the5-
// member status assembly. Short benchtime, no long-running load tests.

import (
	"fmt"
	"testing"
	"time"
)

// BenchmarkInvite measures one invitation per fresh manager (a fresh
// bucket means no rate limiting pollutes the number).
func BenchmarkInvite(b *testing.B) {
	for i := 0; i < b.N; i++ {
		clk := &fakeClock{t: time.Unix(1700000000, 0)}
		m := NewManager(clk)
		_ = m.Invite("r0", CharRef(fmt.Sprintf("t%d", i)), inviteFacts(1), "bench")
	}
}

// BenchmarkAccept measures the full accept path (invite + atomic join).
func BenchmarkAccept(b *testing.B) {
	for i := 0; i < b.N; i++ {
		clk := &fakeClock{t: time.Unix(1700000000, 0)}
		m := NewManager(clk)
		inv := m.Invite("r0", "r1", inviteFacts(1), "bench")
		_ = m.Respond("r1", "r0", inv.InviteID, true, respondFacts(1), "bench")
	}
}

// BenchmarkExpireSweep1k times the sweep over1000 expired invitations
// (the batch is rebuilt with the timer stopped, so ns/op is the sweep
// itself — the amortized prefix walk, counters and event building).
func BenchmarkExpireSweep1k(b *testing.B) {
	const batch = 1000
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		clk := &fakeClock{t: time.Unix(1700000000, 0)}
		m := NewManager(clk)
		for k := 0; k < batch; k++ {
			m.Invite(CharRef(fmt.Sprintf("i%d", k)),
				CharRef(fmt.Sprintf("t%d", k)), inviteFacts(1), "bench")
		}
		clk.Advance(InviteTTL) // every invitation is now expired
		b.StartTimer()
		evs := m.Expire()
		b.StopTimer()
		if len(evs) != batch {
			b.Fatalf("swept %d, want %d", len(evs), batch)
		}
		b.StartTimer()
	}
}

// BenchmarkSnapshot5 measures copying a full five-member roster.
func BenchmarkSnapshot5(b *testing.B) {
	clk := &fakeClock{t: time.Unix(1700000000, 0)}
	m := NewManager(clk)
	// build a5-member party (the join helper steps the clock past the
	// rate bucket; here we drive the API directly)
	targets := []CharRef{"r1", "r2", "r3", "r4"}
	inviter := CharRef("r0")
	for _, tgt := range targets {
		clk.Advance(InviteRateInterval)
		req := "bench-" + string(tgt)
		inv := m.Invite(inviter, tgt, inviteFacts(1), req)
		if inv.Code != OK {
			b.Fatalf("invite: %s", inv.Code)
		}
		if res := m.Respond(tgt, inviter, inv.InviteID, true, respondFacts(1), req+"-a"); res.Code != OK {
			b.Fatalf("accept: %s", res.Code)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snap := m.Snapshot("r4")
		if !snap.InParty || len(snap.Party.Members) != MaxSize {
			b.Fatalf("snapshot = %+v", snap)
		}
	}
}
