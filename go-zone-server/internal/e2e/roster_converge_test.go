package e2e

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// rosterView is one client's NEWEST completed snapshot as the roster
// convergence check sees it: the net ids its frame carried, that frame's
// server tick and how many completed frames it has received so far.
type rosterView struct {
	SelfID   uint16
	IDs      []uint16
	Tick     uint32
	Arrivals uint64
}

// rosterStatus is the outcome of one convergence check across every
// client.
type rosterStatus struct {
	Converged  bool
	ReadyCount int
	DummyID    uint16
	WrongDummy bool
	// Missing maps each not-yet-ready client (by self net id) to the
	// player ids its full set (frame ∪ {self}) still lacks. An empty
	// slice marks a client that has every player but not the dummy.
	Missing map[uint16][]uint16
}

// checkRosterConvergence decides whether every client's newest completed
// frame already shows the FULL roster (M6-2C-06 §1.3). A frame carries
// the OTHER entities, so a client's full set is frame ∪ {self}: it must
// equal the clients' unique player ids plus exactly ONE non-player
// entity (the world dummy), and every client must see the SAME dummy.
// snapArrivals >= 2 alone is NOT convergence: a frame built before the
// last join can still be the newest frame a client holds.
func checkRosterConvergence(views []rosterView, players map[uint16]bool) rosterStatus {
	st := rosterStatus{Missing: make(map[uint16][]uint16)}
	if len(players) == 0 || len(views) == 0 {
		return st
	}
	var dummy uint16
	for _, v := range views {
		full := make(map[uint16]bool, len(v.IDs)+1)
		for _, id := range v.IDs {
			full[id] = true
		}
		full[v.SelfID] = true
		var missing []uint16
		for id := range players {
			if !full[id] {
				missing = append(missing, id)
			}
		}
		sort.Slice(missing, func(i, j int) bool { return missing[i] < missing[j] })
		extras := make([]uint16, 0, 1)
		for id := range full {
			if !players[id] {
				extras = append(extras, id)
			}
		}
		if len(missing) > 0 {
			st.Missing[v.SelfID] = missing
			continue
		}
		if len(extras) != 1 {
			// every player present but no dummy, or more than one
			// non-player entity: never the converged roster
			if len(extras) > 1 {
				st.WrongDummy = true
			}
			st.Missing[v.SelfID] = []uint16{}
			continue
		}
		if dummy == 0 {
			dummy = extras[0]
		} else if dummy != extras[0] {
			st.WrongDummy = true
			st.Missing[v.SelfID] = []uint16{}
			continue
		}
		st.ReadyCount++
	}
	st.DummyID = dummy
	st.Converged = st.ReadyCount == len(views) && dummy != 0 && !st.WrongDummy
	return st
}

// describeMissing renders the timeout diagnostics: for every client
// that is not ready, the missing player ids (or "no-dummy"), its newest
// frame's server tick and its completed-frame arrival count.
func (st rosterStatus) describeMissing(views []rosterView) string {
	parts := make([]string, 0, len(views))
	for _, v := range views {
		missing, notReady := st.Missing[v.SelfID]
		if !notReady {
			continue
		}
		what := fmt.Sprintf("missing=%v", missing)
		if len(missing) == 0 {
			what = "no-dummy"
		}
		parts = append(parts, fmt.Sprintf("bot=%d %s tick=%d arrivals=%d",
			v.SelfID, what, v.Tick, v.Arrivals))
	}
	if st.WrongDummy {
		parts = append(parts, "dummy-disagreement")
	}
	if len(parts) == 0 {
		return "no client diagnostics"
	}
	return strings.Join(parts, "; ")
}

// waitRosterConvergence polls the clients' newest frames until every
// client's full set is the complete roster, or the deadline passes. A
// client that never sees a player fails the check with the missing ids,
// its newest tick and its arrival count.
func waitRosterConvergence(views func() []rosterView, players map[uint16]bool,
	timeout time.Duration, poll time.Duration) (dummy uint16, ok bool, diag string) {
	if poll <= 0 {
		poll = 5 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	for {
		v := views()
		st := checkRosterConvergence(v, players)
		if st.Converged {
			return st.DummyID, true, ""
		}
		if !time.Now().Before(deadline) {
			return 0, false, fmt.Sprintf("ready=%d/%d %s", st.ReadyCount,
				len(v), st.describeMissing(v))
		}
		time.Sleep(poll)
	}
}

// --- deterministic convergence tests (no network, no sleeps) ---------------------

// rosterFixture builds clients unique player ids (100..100+clients-1), one
// dummy (id 1) and converged views: each client's newest frame carries
// every other player plus the dummy.
func rosterFixture(clients int) (map[uint16]bool, uint16, []rosterView) {
	players := make(map[uint16]bool, clients)
	for i := 0; i < clients; i++ {
		players[uint16(100+i)] = true
	}
	const dummy = uint16(1)
	views := make([]rosterView, 0, clients)
	for i := 0; i < clients; i++ {
		self := uint16(100 + i)
		ids := make([]uint16, 0, clients)
		for id := range players {
			if id != self {
				ids = append(ids, id)
			}
		}
		ids = append(ids, dummy)
		views = append(views, rosterView{SelfID: self, IDs: ids,
			Tick: 1000 + uint32(i), Arrivals: 2})
	}
	return players, dummy, views
}

func dropID(ids []uint16, drop uint16) []uint16 {
	out := make([]uint16, 0, len(ids))
	for _, id := range ids {
		if id != drop {
			out = append(out, id)
		}
	}
	return out
}

func TestRosterConvergenceComplete(t *testing.T) {
	players, dummy, views := rosterFixture(56)
	st := checkRosterConvergence(views, players)
	if !st.Converged || st.DummyID != dummy || st.ReadyCount != 56 || st.WrongDummy {
		t.Fatalf("status = %+v, want converged on dummy %d", st, dummy)
	}
}

// A client whose newest frame predates the last join is NOT converged
// even though it already received two completed frames (the exact
// 56/57 failure the old snapArrivals>=2 check let through).
func TestRosterConvergenceStaleFrameIsNotReady(t *testing.T) {
	players, _, views := rosterFixture(56)
	const lastPlayer = uint16(155) // the last bot to join
	v := views[15]
	if v.SelfID != 115 {
		t.Fatalf("fixture: bot15 self = %d", v.SelfID)
	}
	v.IDs = dropID(v.IDs, lastPlayer)
	v.Tick = 1015
	views[15] = v
	st := checkRosterConvergence(views, players)
	if st.Converged {
		t.Fatal("a stale frame counted as converged")
	}
	if st.ReadyCount != 55 {
		t.Fatalf("ready = %d, want 55", st.ReadyCount)
	}
	got := st.Missing[115]
	if len(got) != 1 || got[0] != lastPlayer {
		t.Fatalf("missing = %v, want [%d]", got, lastPlayer)
	}
	diag := st.describeMissing(views)
	for _, want := range []string{"bot=115", fmt.Sprintf("missing=[%d]", lastPlayer),
		"tick=1015", "arrivals=2"} {
		if !strings.Contains(diag, want) {
			t.Fatalf("diag %q lacks %q", diag, want)
		}
	}
}

// A client that never sees one player must time out with the missing id,
// its newest tick and its arrival count — never converge.
func TestRosterConvergenceMissingOneForeverFails(t *testing.T) {
	players, _, views := rosterFixture(56)
	const lastPlayer = uint16(155)
	v := views[38]
	if v.SelfID != 138 {
		t.Fatalf("fixture: bot38 self = %d", v.SelfID)
	}
	v.IDs = dropID(v.IDs, lastPlayer)
	v.Tick = 1018
	v.Arrivals = 167
	views[38] = v
	calls := 0
	_, ok, diag := waitRosterConvergence(func() []rosterView {
		calls++
		return views
	}, players, 30*time.Millisecond, time.Millisecond)
	if ok {
		t.Fatal("converged with a player missing forever")
	}
	if calls < 2 {
		t.Fatalf("polled %d times, want at least 2", calls)
	}
	for _, want := range []string{"ready=55/56", "bot=138",
		fmt.Sprintf("missing=[%d]", lastPlayer), "tick=1018", "arrivals=167"} {
		if !strings.Contains(diag, want) {
			t.Fatalf("diag %q lacks %q", diag, want)
		}
	}
}

// A stale first poll followed by fresh frames converges on the next poll.
func TestRosterConvergenceStaleThenFresh(t *testing.T) {
	players, dummy, fresh := rosterFixture(56)
	const lastPlayer = uint16(155)
	stale := append([]rosterView(nil), fresh...)
	v := stale[15]
	v.IDs = dropID(v.IDs, lastPlayer)
	stale[15] = v
	poll := 0
	gotDummy, ok, diag := waitRosterConvergence(func() []rosterView {
		poll++
		if poll == 1 {
			return stale
		}
		return fresh
	}, players, time.Second, time.Millisecond)
	if !ok || gotDummy != dummy || poll != 2 {
		t.Fatalf("ok=%v dummy=%d polls=%d diag=%q", ok, gotDummy, poll, diag)
	}
}

// Clients that disagree on the non-player entity (or see several) never
// converge: everyone must see the SAME dummy.
func TestRosterConvergenceWrongDummy(t *testing.T) {
	players, _, views := rosterFixture(56)
	views[3].IDs = append(append([]uint16(nil), views[3].IDs...), 999)
	st := checkRosterConvergence(views, players)
	if st.Converged || !st.WrongDummy {
		t.Fatalf("status = %+v, want not converged with wrong dummy", st)
	}
	// two different dummies: bot0 sees 2 instead of 1
	players2, _, views2 := rosterFixture(4)
	views2[0].IDs = dropID(views2[0].IDs, 1)
	views2[0].IDs = append(views2[0].IDs, 2)
	st2 := checkRosterConvergence(views2, players2)
	if st2.Converged || !st2.WrongDummy {
		t.Fatalf("status = %+v, want dummy disagreement", st2)
	}
}

// A client that has every player but has not seen the dummy is not
// ready, and the timeout diagnostics say so.
func TestRosterConvergenceMissingDummyIsNotReady(t *testing.T) {
	players, _, views := rosterFixture(56)
	views[7].IDs = dropID(views[7].IDs, 1)
	views[7].Tick = 1007
	views[7].Arrivals = 4
	st := checkRosterConvergence(views, players)
	if st.Converged {
		t.Fatal("converged without the dummy")
	}
	if missing, notReady := st.Missing[107]; !notReady || len(missing) != 0 {
		t.Fatalf("bot107 status = (%v, %v), want not-ready with no missing players", missing, notReady)
	}
	diag := st.describeMissing(views)
	for _, want := range []string{"bot=107", "no-dummy", "tick=1007", "arrivals=4"} {
		if !strings.Contains(diag, want) {
			t.Fatalf("diag %q lacks %q", diag, want)
		}
	}
}
