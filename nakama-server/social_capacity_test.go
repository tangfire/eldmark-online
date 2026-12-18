package main

// M6-2A.1 §1 — the two independently reproduced capacity defects, as
// permanent regressions, plus the edge scenarios §1.3 requires. RED
// against77f8146 (evidence: test-results/m6-2a1/capacity_before.txt):
//
//	1. A at100 friends, B requests, A accepts -> A=101, B=1 (both nil).
//	2. A and B at99, C at0; B and C request A; two goroutines accept
//	   concurrently -> both nil, A=101.
//
// Invariants under test (§2): both SIDES of every accepted relation are
// checked against friendLimit at the moment of the commit, duplicate
// accepts of an existing relation stay idempotent even when full, a
// failed accept leaves the pending revocable (no one-way friend, no
// ghost), and concurrent operations never exceed the caps.

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// fillFriends gives owner exactly n accepted friends from fresh accounts
// (gate=nil: rate limiting is covered by TestInviteGateBurstAndRefill and
// must not slow the fixtures down).
func fillFriends(t *testing.T, ctx context.Context, store *fakeSocialStore,
	ownerUID, ownerRef string, n int, prefix string) {
	t.Helper()
	for i := 0; i < n; i++ {
		uid := fmt.Sprintf("%s-u%03d", prefix, i)
		other := makeChar(t, ctx, store, uid, fmt.Sprintf("%s-c%03d", prefix, i),
			fmt.Sprintf("%s%03d", prefix, i), 1)
		if err := socialRequest(ctx, store, nil, uid, other.CharRef, ownerRef); err != nil {
			t.Fatalf("fill %s request %d: %v", prefix, i, err)
		}
		if err := socialAccept(ctx, store, ownerUID, ownerRef, other.CharRef); err != nil {
			t.Fatalf("fill %s accept %d: %v", prefix, i, err)
		}
	}
}

// friendCount reads the authoritative accepted-friend count for a ref.
func friendCount(t *testing.T, ctx context.Context, store *fakeSocialStore, ref string) int {
	t.Helper()
	idx, err := readFriendIndex(ctx, store, ref)
	if err != nil {
		t.Fatal(err)
	}
	return len(idx.Friends)
}

// assertSymmetric checks both directions of every accepted relation.
func assertSymmetric(t *testing.T, ctx context.Context, store *fakeSocialStore, ref string) {
	t.Helper()
	idx, err := readFriendIndex(ctx, store, ref)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, f := range idx.Friends {
		if seen[f.Ref] {
			t.Fatalf("duplicate friend entry %s in %s", f.Ref, ref)
		}
		seen[f.Ref] = true
		other, err := readFriendIndex(ctx, store, f.Ref)
		if err != nil {
			t.Fatal(err)
		}
		if !entriesContain(other.Friends, ref) {
			t.Fatalf("asymmetric: %s lists %s but not vice versa", ref, f.Ref)
		}
	}
}

// --- defect1: request + accept blows past A's cap ------------------------------

func TestAcceptedRequestRespectsBothFriendCaps(t *testing.T) {
	ctx := context.Background()

	t.Run("request to an already-full target is refused", func(t *testing.T) {
		store := newFakeSocialStore()
		owner := makeChar(t, ctx, store, "u-a", "char-a", "A", 1)
		fillFriends(t, ctx, store, "u-a", owner.CharRef, friendLimit, "fa")
		boris := makeChar(t, ctx, store, "u-b", "char-b", "B", 1)

		err := socialRequest(ctx, store, nil, "u-b", boris.CharRef, owner.CharRef)
		if !errors.Is(err, errSocialFriendLimit) {
			t.Fatalf("request to full target: %v, want friend limit", err)
		}
		if got := friendCount(t, ctx, store, owner.CharRef); got != friendLimit {
			t.Fatalf("A friends = %d, want %d", got, friendLimit)
		}
		if got := friendCount(t, ctx, store, boris.CharRef); got != 0 {
			t.Fatalf("B friends = %d, want 0", got)
		}
		idx, err := readFriendIndex(ctx, store, boris.CharRef)
		if err != nil {
			t.Fatal(err)
		}
		if len(idx.Outgoing) != 0 {
			t.Fatalf("refused request left outgoing: %+v", idx.Outgoing)
		}
	})

	t.Run("accept after the target filled is refused and the pending survives", func(t *testing.T) {
		store := newFakeSocialStore()
		owner := makeChar(t, ctx, store, "u-a", "char-a", "A", 1)
		// A at friendLimit-1: the request below arrives legally...
		fillFriends(t, ctx, store, "u-a", owner.CharRef, friendLimit-1, "fa")
		boris := makeChar(t, ctx, store, "u-b", "char-b", "B", 1)
		if err := socialRequest(ctx, store, nil, "u-b", boris.CharRef, owner.CharRef); err != nil {
			t.Fatalf("request while target at99: %v", err)
		}
		// ...then A fills the last slot with someone else...
		last := makeChar(t, ctx, store, "u-x", "char-x", "X", 1)
		if err := socialRequest(ctx, store, nil, "u-x", last.CharRef, owner.CharRef); err != nil {
			t.Fatalf("last-slot request: %v", err)
		}
		if err := socialAccept(ctx, store, "u-a", owner.CharRef, last.CharRef); err != nil {
			t.Fatalf("last-slot accept: %v", err)
		}
		if got := friendCount(t, ctx, store, owner.CharRef); got != friendLimit {
			t.Fatalf("A friends = %d, want %d", got, friendLimit)
		}
		// ...and A's accept of Boris must now be refused: the pending is
		// kept revocable (§1.1), nothing one-way appears.
		err := socialAccept(ctx, store, "u-a", owner.CharRef, boris.CharRef)
		if !errors.Is(err, errSocialFriendLimit) {
			t.Fatalf("accept past cap: %v, want friend limit", err)
		}
		if got := friendCount(t, ctx, store, owner.CharRef); got != friendLimit {
			t.Fatalf("A friends after refused accept = %d, want %d", got, friendLimit)
		}
		if got := friendCount(t, ctx, store, boris.CharRef); got != 0 {
			t.Fatalf("B friends after refused accept = %d, want 0", got)
		}
		aIdx, err := readFriendIndex(ctx, store, owner.CharRef)
		if err != nil {
			t.Fatal(err)
		}
		if !entriesContain(aIdx.Incoming, boris.CharRef) {
			t.Fatalf("pending not kept for A: %+v", aIdx.Incoming)
		}
		bIdx, err := readFriendIndex(ctx, store, boris.CharRef)
		if err != nil {
			t.Fatal(err)
		}
		if !entriesContain(bIdx.Outgoing, owner.CharRef) {
			t.Fatalf("pending not kept for B: %+v", bIdx.Outgoing)
		}
		// The kept pending is revocable.
		if err := socialDecline(ctx, store, "u-a", owner.CharRef, boris.CharRef); err != nil {
			t.Fatalf("decline the kept pending: %v", err)
		}
		aIdx, _ = readFriendIndex(ctx, store, owner.CharRef)
		if entriesContain(aIdx.Incoming, boris.CharRef) {
			t.Fatal("decline did not clear the kept pending")
		}
	})
}

// --- defect2: two pairs race for the last slot --------------------------------

func TestConcurrentLastSlotAcceptsExactlyOne(t *testing.T) {
	//50 repetitions (§4): collect BOTH goroutine return values every
	// round and assert uniformly — exactly one nil, A at the cap, the
	// winner/loser friend sums =100 (B starts at99, C at0), no one-way
	// or ghost state, the loser's pending stays revocable.
	for round := 0; round < 50; round++ {
		ctx := context.Background()
		store := newFakeSocialStore()
		owner := makeChar(t, ctx, store, "u-a", "char-a", "A", 1)
		fillFriends(t, ctx, store, "u-a", owner.CharRef, friendLimit-1, fmt.Sprintf("r%da", round))
		boris := makeChar(t, ctx, store, "u-b", "char-b", "B", 1)
		fillFriends(t, ctx, store, "u-b", boris.CharRef, friendLimit-1, fmt.Sprintf("r%db", round))
		cyra := makeChar(t, ctx, store, "u-c", "char-c", "C", 1)

		if err := socialRequest(ctx, store, nil, "u-b", boris.CharRef, owner.CharRef); err != nil {
			t.Fatalf("round %d: B request: %v", round, err)
		}
		if err := socialRequest(ctx, store, nil, "u-c", cyra.CharRef, owner.CharRef); err != nil {
			t.Fatalf("round %d: C request: %v", round, err)
		}

		start := make(chan struct{})
		errs := make(chan error, 2)
		for _, target := range []string{boris.CharRef, cyra.CharRef} {
			target := target
			go func() {
				<-start
				errs <- socialAccept(ctx, store, "u-a", owner.CharRef, target)
			}()
		}
		close(start)
		got := []error{<-errs, <-errs}

		successes := 0
		for i, err := range got {
			if err == nil {
				successes++
				continue
			}
			if !errors.Is(err, errSocialFriendLimit) {
				t.Fatalf("round %d: accept %d: %v, want friend limit", round, i, err)
			}
		}
		if successes != 1 {
			t.Fatalf("round %d: successes = %d (errs=%v), want exactly 1", round, successes, got)
		}
		if a := friendCount(t, ctx, store, owner.CharRef); a != friendLimit {
			t.Fatalf("round %d: A friends = %d, want %d", round, a, friendLimit)
		}
		b, c := friendCount(t, ctx, store, boris.CharRef), friendCount(t, ctx, store, cyra.CharRef)
		if b+c != friendLimit {
			t.Fatalf("round %d: B(%d)+C(%d) = %d, want %d", round, b, c, b+c, friendLimit)
		}
		// No one-way friend: every accepted edge is symmetric. The
		// WINNER's request graduated into the friendship; the LOSER's
		// pending stays revocable on both sides (§1.1).
		assertSymmetric(t, ctx, store, owner.CharRef)
		aIdx, err := readFriendIndex(ctx, store, owner.CharRef)
		if err != nil {
			t.Fatal(err)
		}
		friendsB := entriesContain(aIdx.Friends, boris.CharRef)
		friendsC := entriesContain(aIdx.Friends, cyra.CharRef)
		if friendsB == friendsC {
			t.Fatalf("round %d: exactly one of B/C must be the friend (B=%v C=%v)", round, friendsB, friendsC)
		}
		pendingB := entriesContain(aIdx.Incoming, boris.CharRef)
		pendingC := entriesContain(aIdx.Incoming, cyra.CharRef)
		if pendingB == pendingC {
			t.Fatalf("round %d: exactly one loser pending must remain (B=%v C=%v)", round, pendingB, pendingC)
		}
		for _, p := range []struct {
			ref string
			won bool
		}{{boris.CharRef, friendsB}, {cyra.CharRef, friendsC}} {
			idx, err := readFriendIndex(ctx, store, p.ref)
			if err != nil {
				t.Fatal(err)
			}
			if p.won {
				if !entriesContain(idx.Friends, owner.CharRef) {
					t.Fatalf("round %d: winner's own index missing the friend: %+v", round, idx.Friends)
				}
			} else if !entriesContain(idx.Outgoing, owner.CharRef) {
				t.Fatalf("round %d: loser outgoing lost: %+v", round, idx.Outgoing)
			}
		}
	}
}

// --- §1.3 edge scenarios -------------------------------------------------------

func TestFriendCapacityEdgeScenarios(t *testing.T) {
	ctx := context.Background()

	t.Run("reverse mutual-add cannot cross the cap", func(t *testing.T) {
		store := newFakeSocialStore()
		owner := makeChar(t, ctx, store, "u-a", "char-a", "A", 1)
		fillFriends(t, ctx, store, "u-a", owner.CharRef, friendLimit-1, "fa")
		boris := makeChar(t, ctx, store, "u-b", "char-b", "B", 1)
		// B asks while A has one slot left...
		if err := socialRequest(ctx, store, nil, "u-b", boris.CharRef, owner.CharRef); err != nil {
			t.Fatal(err)
		}
		// ...A fills it with someone else...
		last := makeChar(t, ctx, store, "u-x", "char-x", "X", 1)
		if err := socialRequest(ctx, store, nil, "u-x", last.CharRef, owner.CharRef); err != nil {
			t.Fatal(err)
		}
		if err := socialAccept(ctx, store, "u-a", owner.CharRef, last.CharRef); err != nil {
			t.Fatal(err)
		}
		// ...then A asks B back: the reverse convergence to accepted must
		// NOT bypass A's cap; B's original pending stays intact.
		err := socialRequest(ctx, store, nil, "u-a", owner.CharRef, boris.CharRef)
		if !errors.Is(err, errSocialFriendLimit) {
			t.Fatalf("reverse add at cap: %v, want friend limit", err)
		}
		if got := friendCount(t, ctx, store, owner.CharRef); got != friendLimit {
			t.Fatalf("A friends = %d, want %d", got, friendLimit)
		}
		bIdx, err := readFriendIndex(ctx, store, boris.CharRef)
		if err != nil {
			t.Fatal(err)
		}
		if !entriesContain(bIdx.Outgoing, owner.CharRef) || len(bIdx.Friends) != 0 {
			t.Fatalf("B state after refused reverse add: %+v", bIdx)
		}
	})

	t.Run("duplicate accept of an existing friendship stays idempotent when full", func(t *testing.T) {
		store := newFakeSocialStore()
		owner := makeChar(t, ctx, store, "u-a", "char-a", "A", 1)
		fillFriends(t, ctx, store, "u-a", owner.CharRef, friendLimit-1, "fa")
		boris := makeChar(t, ctx, store, "u-b", "char-b", "B", 1)
		if err := socialRequest(ctx, store, nil, "u-b", boris.CharRef, owner.CharRef); err != nil {
			t.Fatal(err)
		}
		if err := socialAccept(ctx, store, "u-a", owner.CharRef, boris.CharRef); err != nil {
			t.Fatal(err)
		}
		// A is now full; repeating the accept must succeed (idempotent)
		// and change nothing.
		for i := 0; i < 3; i++ {
			if err := socialAccept(ctx, store, "u-a", owner.CharRef, boris.CharRef); err != nil {
				t.Fatalf("duplicate accept #%d at cap: %v", i, err)
			}
			if err := socialRequest(ctx, store, nil, "u-b", boris.CharRef, owner.CharRef); err != nil {
				t.Fatalf("duplicate request #%d at cap: %v", i, err)
			}
		}
		if got := friendCount(t, ctx, store, owner.CharRef); got != friendLimit {
			t.Fatalf("A friends = %d, want %d", got, friendLimit)
		}
		assertSymmetric(t, ctx, store, owner.CharRef)
	})

	t.Run("remove one then accept one", func(t *testing.T) {
		store := newFakeSocialStore()
		owner := makeChar(t, ctx, store, "u-a", "char-a", "A", 1)
		fillFriends(t, ctx, store, "u-a", owner.CharRef, friendLimit, "fa")
		boris := makeChar(t, ctx, store, "u-b", "char-b", "B", 1)
		if err := socialRequest(ctx, store, nil, "u-b", boris.CharRef, owner.CharRef); !errors.Is(err, errSocialFriendLimit) {
			t.Fatalf("request at cap: %v", err)
		}
		// Free a slot by removing an existing friend (one at a time —
		// over-limit data must converge by steps, never auto-prune).
		victimRef := func() string {
			idx, err := readFriendIndex(ctx, store, owner.CharRef)
			if err != nil || len(idx.Friends) == 0 {
				t.Fatalf("fixture friends: %v %v", idx, err)
			}
			return idx.Friends[0].Ref
		}()
		if err := socialRemove(ctx, store, "u-a", owner.CharRef, victimRef); err != nil {
			t.Fatalf("remove: %v", err)
		}
		if got := friendCount(t, ctx, store, owner.CharRef); got != friendLimit-1 {
			t.Fatalf("after remove: %d, want %d", got, friendLimit-1)
		}
		// The refused request can now be re-sent and accepted.
		if err := socialRequest(ctx, store, nil, "u-b", boris.CharRef, owner.CharRef); err != nil {
			t.Fatalf("request after slot freed: %v", err)
		}
		if err := socialAccept(ctx, store, "u-a", owner.CharRef, boris.CharRef); err != nil {
			t.Fatalf("accept after slot freed: %v", err)
		}
		if got := friendCount(t, ctx, store, owner.CharRef); got != friendLimit {
			t.Fatalf("after accept: %d, want %d", got, friendLimit)
		}
		assertSymmetric(t, ctx, store, owner.CharRef)
	})

	t.Run("concurrent fifth and sixth outgoing requests", func(t *testing.T) {
		// Six fresh targets raced from one caller: the outgoing cap (5)
		// must hold under concurrency — distinct messages per §1.3.
		store := newFakeSocialStore()
		me := makeChar(t, ctx, store, "u-me", "char-me", "Me", 1)
		targets := make([]*CharacterState, 6)
		for i := range targets {
			targets[i] = makeChar(t, ctx, store, fmt.Sprintf("u-t%d", i),
				fmt.Sprintf("char-t%d", i), fmt.Sprintf("T%d", i), 1)
		}
		start := make(chan struct{})
		errs := make(chan error, len(targets))
		for _, target := range targets {
			target := target
			go func() {
				<-start
				errs <- socialRequest(ctx, store, nil, "u-me", me.CharRef, target.CharRef)
			}()
		}
		close(start)
		okCount := 0
		for range targets {
			if err := <-errs; err == nil {
				okCount++
			} else if !errors.Is(err, errSocialPendingCap) && !errors.Is(err, errSocialFriendLimit) {
				t.Fatalf("concurrent request: %v", err)
			}
		}
		idx, err := readFriendIndex(ctx, store, me.CharRef)
		if err != nil {
			t.Fatal(err)
		}
		if len(idx.Outgoing) > maxOutgoing {
			t.Fatalf("outgoing = %d, cap is %d (accepted=%d)", len(idx.Outgoing), maxOutgoing, okCount)
		}
		if len(idx.Outgoing) == 0 {
			t.Fatal("no outgoing survived — the cap must allow up to5")
		}
	})

	t.Run("concurrent block and accept settle in a legal state", func(t *testing.T) {
		// Both orders are legal (§2): accept-then-block keeps the
		// friendship (blocks silence, they do not dissolve), block-then-
		// accept refuses with the explicit blocked error. What must NEVER
		// appear is a half state (one-way friend or surviving pending
		// under an active block).
		for round := 0; round < 20; round++ {
			ctx := context.Background()
			store := newFakeSocialStore()
			owner := makeChar(t, ctx, store, "u-a", "char-a", "A", 1)
			boris := makeChar(t, ctx, store, "u-b", "char-b", "B", 1)
			if err := socialRequest(ctx, store, nil, "u-b", boris.CharRef, owner.CharRef); err != nil {
				t.Fatal(err)
			}
			start := make(chan struct{})
			errs := make(chan error, 2)
			go func() {
				<-start
				errs <- socialBlock(ctx, store, "u-a", owner.CharRef, boris.CharRef)
			}()
			go func() {
				<-start
				errs <- socialAccept(ctx, store, "u-a", owner.CharRef, boris.CharRef)
			}()
			close(start)
			blockErr, acceptErr := <-errs, <-errs
			if blockErr != nil {
				t.Fatalf("round %d: block: %v", round, blockErr)
			}
			blocks, err := readBlocks(ctx, store, "u-a")
			if err != nil {
				t.Fatal(err)
			}
			if !blocks.has("u-b") {
				t.Fatalf("round %d: block not recorded", round)
			}
			aCount := friendCount(t, ctx, store, owner.CharRef)
			bCount := friendCount(t, ctx, store, boris.CharRef)
			switch {
			case aCount == 1 && bCount == 1:
				// Accept landed first; the friendship survives the block.
				if acceptErr != nil {
					t.Fatalf("round %d: friends exist but accept errored: %v", round, acceptErr)
				}
				assertSymmetric(t, ctx, store, owner.CharRef)
			case aCount == 0 && bCount == 0:
				// Block landed first: the accept must have been refused
				// (blocked) and the pending must be gone (no ghost).
				if acceptErr == nil {
					t.Fatalf("round %d: accept succeeded after the block", round)
				}
				if !errors.Is(acceptErr, errSocialBlocked) &&
					!errors.Is(acceptErr, errSocialNotFound) &&
					!errors.Is(acceptErr, errSocialNotPending) {
					t.Fatalf("round %d: accept error = %v, want blocked/notfound/notpending", round, acceptErr)
				}
				aIdx, err := readFriendIndex(ctx, store, owner.CharRef)
				if err != nil {
					t.Fatal(err)
				}
				if len(aIdx.Incoming) != 0 {
					t.Fatalf("round %d: pending survived the block: %+v", round, aIdx.Incoming)
				}
			default:
				t.Fatalf("round %d: illegal state A=%d B=%d (accept=%v)", round, aCount, bCount, acceptErr)
			}
		}
	})

	t.Run("concurrent remove and accept settle with no relation", func(t *testing.T) {
		// Whichever order wins, BOTH operations completing must leave no
		// relation at all: remove-then-accept → notpending refusal;
		// accept-then-remove → the friendship is deleted. Never a
		// half-state (one-way friend, ghost pending).
		for round := 0; round < 20; round++ {
			ctx := context.Background()
			store := newFakeSocialStore()
			owner := makeChar(t, ctx, store, "u-a", "char-a", "A", 1)
			boris := makeChar(t, ctx, store, "u-b", "char-b", "B", 1)
			if err := socialRequest(ctx, store, nil, "u-b", boris.CharRef, owner.CharRef); err != nil {
				t.Fatal(err)
			}
			start := make(chan struct{})
			errs := make(chan error, 2)
			go func() {
				<-start
				errs <- socialRemove(ctx, store, "u-a", owner.CharRef, boris.CharRef)
			}()
			go func() {
				<-start
				errs <- socialAccept(ctx, store, "u-a", owner.CharRef, boris.CharRef)
			}()
			close(start)
			removeErr, acceptErr := <-errs, <-errs
			if removeErr != nil {
				t.Fatalf("round %d: remove: %v", round, removeErr)
			}
			if acceptErr != nil && !errors.Is(acceptErr, errSocialNotPending) {
				t.Fatalf("round %d: accept: %v", round, acceptErr)
			}
			if a := friendCount(t, ctx, store, owner.CharRef); a != 0 {
				t.Fatalf("round %d: A friends = %d, want 0", round, a)
			}
			if b := friendCount(t, ctx, store, boris.CharRef); b != 0 {
				t.Fatalf("round %d: B friends = %d, want 0", round, b)
			}
			aIdx, err := readFriendIndex(ctx, store, owner.CharRef)
			if err != nil {
				t.Fatal(err)
			}
			if len(aIdx.Incoming) != 0 || len(aIdx.Outgoing) != 0 || len(aIdx.Friends) != 0 {
				t.Fatalf("round %d: leftover state: %+v", round, aIdx)
			}
		}
	})
}
