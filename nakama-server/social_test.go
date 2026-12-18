package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// M6-2A §6 — friends & blocks. The fake store mirrors the REAL Nakama
// storage write semantics the layer relies on: version from the read is
// a compare-and-swap, "*" is a conditional create (fails when the record
// exists — core_storage.go storagePrepBatch), "" is last-write-wins.
// Every concurrency test here would silently pass against a fake that
// overwrote on create, so the semantics are pinned explicitly.

type fakeSocialStore struct {
	*fakeStore
	social map[string]*fakeRecord
	seq    int
}

func newFakeSocialStore() *fakeSocialStore {
	return &fakeSocialStore{fakeStore: newFakeStore(), social: map[string]*fakeRecord{}}
}

func (f *fakeSocialStore) ReadSocial(_ context.Context, key string) (string, string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.social[key]
	if !ok {
		return "", "", false, nil
	}
	return rec.value, rec.version, true, nil
}

func (f *fakeSocialStore) WriteSocial(_ context.Context, key, value, version string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := requireJSONObject(value); err != nil {
		return err
	}
	rec, ok := f.social[key]
	switch {
	case version == "*":
		if ok {
			return errors.New("storage write failed: version mismatch")
		}
		f.seq++
		f.social[key] = &fakeRecord{value: value, version: strconv.Itoa(f.seq)}
		return nil
	case version == "":
		f.seq++
		if !ok {
			f.social[key] = &fakeRecord{value: value, version: strconv.Itoa(f.seq)}
		} else {
			rec.value = value
			rec.version = strconv.Itoa(f.seq)
		}
		return nil
	default:
		if !ok || rec.version != version {
			return errors.New("storage write failed: version mismatch")
		}
		f.seq++
		rec.value = value
		rec.version = strconv.Itoa(f.seq)
		return nil
	}
}

func (f *fakeSocialStore) DeleteSocial(_ context.Context, key, version string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.social[key]
	if !ok {
		return nil
	}
	if version != "" && rec.version != version {
		return errors.New("storage write failed: version mismatch")
	}
	delete(f.social, key)
	return nil
}

// --- fixtures -----------------------------------------------------------------

// socialCtx carries the session user id exactly like a Nakama RPC ctx.
func socialCtx(uid string) context.Context {
	return context.WithValue(context.Background(), runtime.RUNTIME_CTX_USER_ID, uid)
}

// makeChar creates a character through the REAL profile path (identity
// intent + charref/name index binding) and returns its ref.
func makeChar(t *testing.T, ctx context.Context, store *fakeSocialStore, uid, cid, name string, realm int) *CharacterState {
	t.Helper()
	st, err := mutateCharacter(ctx, store, uid, cid, true, func(s *CharacterState) error {
		return applyIdentityIntent(s, name, realm)
	})
	if err != nil {
		t.Fatalf("makeChar(%s/%s): %v", uid, cid, err)
	}
	if st.CharRef == "" {
		t.Fatalf("makeChar(%s/%s): charref not bound", uid, cid)
	}
	return st
}

// silentLogger satisfies runtime.Logger for RPC wiring tests.
type silentLogger struct{}

func (silentLogger) Debug(string, ...interface{})                     {}
func (silentLogger) Info(string, ...interface{})                      {}
func (silentLogger) Warn(string, ...interface{})                      {}
func (silentLogger) Error(string, ...interface{})                     {}
func (silentLogger) WithField(string, interface{}) runtime.Logger     { return silentLogger{} }
func (silentLogger) WithFields(map[string]interface{}) runtime.Logger { return silentLogger{} }
func (silentLogger) Fields() map[string]interface{}                   { return nil }

func mustFind(t *testing.T, ctx context.Context, store *fakeSocialStore, uid string, req findRequest) findResponse {
	t.Helper()
	out, err := socialFind(ctx, store, uid, req)
	if err != nil {
		t.Fatalf("socialFind(%+v): %v", req, err)
	}
	return out
}

// --- find ---------------------------------------------------------------------

func TestSocialFindByNameAndRef(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	ana := makeChar(t, ctx, store, "u-ana", "char-ana", "Ana", 1)
	boris := makeChar(t, ctx, store, "u-boris", "char-boris", "Boris", 1)

	byName := mustFind(t, ctx, store, "u-ana", findRequest{Name: "boris"})
	if !byName.Found || byName.CharRef != boris.CharRef || byName.Realm != 1 {
		t.Fatalf("find by name: %+v", byName)
	}
	// Names resolve case/space-insensitively (normalization at index time).
	if got := mustFind(t, ctx, store, "u-ana", findRequest{Name: "  BORIS "}); !got.Found {
		t.Fatal("normalized name did not resolve")
	}
	byRef := mustFind(t, ctx, store, "u-ana", findRequest{CharRef: ana.CharRef})
	if !byRef.Found || byRef.Name != "Ana" {
		t.Fatalf("find by ref: %+v", byRef)
	}
	if got := mustFind(t, ctx, store, "u-ana", findRequest{Name: "nobody"}); got.Found {
		t.Fatalf("unknown name resolved: %+v", got)
	}
	if got := mustFind(t, ctx, store, "u-ana", findRequest{CharRef: "cr_bogus"}); got.Found {
		t.Fatalf("bogus ref resolved: %+v", got)
	}
	if got := mustFind(t, ctx, store, "u-ana", findRequest{}); got.Found {
		t.Fatalf("empty lookup resolved: %+v", got)
	}
}

// --- request / accept / lists ---------------------------------------------------

func TestFriendRequestAcceptAndIdempotency(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	ana := makeChar(t, ctx, store, "u-ana", "char-ana", "Ana", 1)
	boris := makeChar(t, ctx, store, "u-boris", "char-boris", "Boris", 1)
	gate := newInviteGate()

	if err := socialRequest(ctx, store, gate, "u-ana", ana.CharRef, boris.CharRef); err != nil {
		t.Fatalf("first request: %v", err)
	}
	// Duplicate request: idempotent, single entry.
	if err := socialRequest(ctx, store, gate, "u-ana", ana.CharRef, boris.CharRef); err != nil {
		t.Fatalf("duplicate request: %v", err)
	}
	aList, err := socialList(ctx, store, "u-ana", ana.CharRef)
	if err != nil {
		t.Fatal(err)
	}
	if len(aList.Outgoing) != 1 || aList.Outgoing[0].Ref != boris.CharRef {
		t.Fatalf("outgoing = %+v, want exactly Boris", aList.Outgoing)
	}
	bList, err := socialList(ctx, store, "u-boris", boris.CharRef)
	if err != nil {
		t.Fatal(err)
	}
	if len(bList.Incoming) != 1 || bList.Incoming[0].Ref != ana.CharRef || bList.Incoming[0].Name != "Ana" {
		t.Fatalf("incoming = %+v", bList.Incoming)
	}

	// Accept from the target; duplicate accept is an idempotent success.
	if err := socialAccept(ctx, store, "u-boris", boris.CharRef, ana.CharRef); err != nil {
		t.Fatalf("accept: %v", err)
	}
	if err := socialAccept(ctx, store, "u-boris", boris.CharRef, ana.CharRef); err != nil {
		t.Fatalf("duplicate accept: %v", err)
	}
	aList, _ = socialList(ctx, store, "u-ana", ana.CharRef)
	bList, _ = socialList(ctx, store, "u-boris", boris.CharRef)
	if len(aList.Friends) != 1 || aList.Friends[0].Ref != boris.CharRef {
		t.Fatalf("A friends = %+v", aList.Friends)
	}
	if len(bList.Friends) != 1 || bList.Friends[0].Ref != ana.CharRef {
		t.Fatalf("B friends = %+v", bList.Friends)
	}
	if len(aList.Outgoing) != 0 || len(bList.Incoming) != 0 {
		t.Fatalf("pending not cleared: out=%+v in=%+v", aList.Outgoing, bList.Incoming)
	}
	// Requesting an accepted pair again: idempotent, still one friend.
	if err := socialRequest(ctx, store, gate, "u-ana", ana.CharRef, boris.CharRef); err != nil {
		t.Fatalf("request after accepted: %v", err)
	}
	aList, _ = socialList(ctx, store, "u-ana", ana.CharRef)
	if len(aList.Friends) != 1 {
		t.Fatalf("friends after re-request = %+v", aList.Friends)
	}
}

func TestReverseRequestConvergesToAccepted(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	ana := makeChar(t, ctx, store, "u-ana", "char-ana", "Ana", 1)
	boris := makeChar(t, ctx, store, "u-boris", "char-boris", "Boris", 1)
	gate := newInviteGate()

	if err := socialRequest(ctx, store, gate, "u-ana", ana.CharRef, boris.CharRef); err != nil {
		t.Fatal(err)
	}
	// The target asks back instead of accepting: converges to accepted.
	if err := socialRequest(ctx, store, gate, "u-boris", boris.CharRef, ana.CharRef); err != nil {
		t.Fatalf("reverse request: %v", err)
	}
	aList, _ := socialList(ctx, store, "u-ana", ana.CharRef)
	if len(aList.Friends) != 1 || aList.Friends[0].Ref != boris.CharRef {
		t.Fatalf("A friends = %+v, want converged accepted", aList.Friends)
	}
	bList, _ := socialList(ctx, store, "u-boris", boris.CharRef)
	if len(bList.Friends) != 1 || bList.Friends[0].Ref != ana.CharRef {
		t.Fatalf("B friends = %+v", bList.Friends)
	}
}

func TestConcurrentBidirectionalRequestsConverge(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	ana := makeChar(t, ctx, store, "u-ana", "char-ana", "Ana", 1)
	boris := makeChar(t, ctx, store, "u-boris", "char-boris", "Boris", 1)

	// Both sides click "add friend" at the same instant. The conditional
	// create ("*") rejects the loser's pair record, whose retry then sees
	// the other request and converges — no lost request, no lost update.
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, 2)
	for _, job := range []struct{ uid, actor, ref string }{
		{"u-ana", ana.CharRef, boris.CharRef},
		{"u-boris", boris.CharRef, ana.CharRef},
	} {
		job := job
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- socialRequest(ctx, store, newInviteGate(), job.uid, job.actor, job.ref)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent request: %v", err)
		}
	}
	aList, _ := socialList(ctx, store, "u-ana", ana.CharRef)
	bList, _ := socialList(ctx, store, "u-boris", boris.CharRef)
	if len(aList.Friends) != 1 || aList.Friends[0].Ref != boris.CharRef {
		t.Fatalf("A friends = %+v, want accepted convergence", aList.Friends)
	}
	if len(bList.Friends) != 1 || bList.Friends[0].Ref != ana.CharRef {
		t.Fatalf("B friends = %+v", bList.Friends)
	}
}

func TestConcurrentDuplicateRequestsKeepOneEntry(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	ana := makeChar(t, ctx, store, "u-ana", "char-ana", "Ana", 1)
	boris := makeChar(t, ctx, store, "u-boris", "char-boris", "Boris", 1)

	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- socialRequest(ctx, store, newInviteGate(), "u-ana", ana.CharRef, boris.CharRef)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("duplicate concurrent request: %v", err)
		}
	}
	aList, _ := socialList(ctx, store, "u-ana", ana.CharRef)
	if len(aList.Outgoing) != 1 {
		t.Fatalf("outgoing = %+v, want exactly one entry", aList.Outgoing)
	}
}

func TestConcurrentAcceptIsIdempotent(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	ana := makeChar(t, ctx, store, "u-ana", "char-ana", "Ana", 1)
	boris := makeChar(t, ctx, store, "u-boris", "char-boris", "Boris", 1)
	if err := socialRequest(ctx, store, newInviteGate(), "u-ana", ana.CharRef, boris.CharRef); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- socialAccept(ctx, store, "u-boris", boris.CharRef, ana.CharRef)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent accept: %v", err)
		}
	}
	bList, _ := socialList(ctx, store, "u-boris", boris.CharRef)
	if len(bList.Friends) != 1 {
		t.Fatalf("friends = %+v, want one", bList.Friends)
	}
}

// --- validation rules -----------------------------------------------------------

func TestFriendRulesSelfRealmAndOwnership(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	ana := makeChar(t, ctx, store, "u-ana", "char-ana", "Ana", 1)
	boris := makeChar(t, ctx, store, "u-boris", "char-boris", "Boris", 1)
	varga := makeChar(t, ctx, store, "u-varga", "char-varga", "Varga", 2) // enemy realm
	// The rate gate is exercised by TestInviteGateBurstAndRefill and
	// TestRequestRateLimited; nil disables it here so limit tests do not
	// share a burst budget.
	var gate *inviteGate

	// Self-request is refused.
	if err := socialRequest(ctx, store, gate, "u-ana", ana.CharRef, ana.CharRef); !errors.Is(err, errSocialSelf) {
		t.Fatalf("self request: %v", err)
	}
	// Opposing realms: explicit refusal, error text must not leak target data.
	err := socialRequest(ctx, store, gate, "u-ana", ana.CharRef, varga.CharRef)
	if !errors.Is(err, errSocialRealm) {
		t.Fatalf("enemy realm request: %v", err)
	}
	if errors.Is(err, errSocialNotFound) {
		t.Fatal("realm refusal must not masquerade as not-found")
	}
	// A payload charref owned by ANOTHER account is rejected (ownership is
	// resolved against the session, never trusted from the payload).
	if err := socialRequest(ctx, store, gate, "u-ana", ana.CharRef, boris.CharRef); err != nil {
		t.Fatalf("legit request: %v", err)
	}
	if err := socialAccept(ctx, store, "u-ana", boris.CharRef, ana.CharRef); !errors.Is(err, ErrForbiddenUser) {
		t.Fatalf("foreign ownership accepted: %v", err)
	}
	// Unknown target ref.
	if err := socialRequest(ctx, store, gate, "u-ana", ana.CharRef, "cr_missing"); !errors.Is(err, errSocialNotFound) {
		t.Fatalf("missing target: %v", err)
	}
}

// --- blocks (account-level, silent) ----------------------------------------------

func TestBlockIsAccountLevelAndSilent(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	ana := makeChar(t, ctx, store, "u-ana", "char-ana", "Ana", 1)
	boris1 := makeChar(t, ctx, store, "u-boris", "char-boris-1", "Boris", 1)
	// Same account, SECOND character (the block must cover it too).
	boris2 := makeChar(t, ctx, store, "u-boris", "char-boris-2", "Borya", 1)
	gate := newInviteGate()

	// Ana blocks Boris's ACCOUNT via his first character.
	if err := socialBlock(ctx, store, "u-ana", ana.CharRef, boris1.CharRef); err != nil {
		t.Fatalf("block: %v", err)
	}
	// Idempotent re-block.
	if err := socialBlock(ctx, store, "u-ana", ana.CharRef, boris1.CharRef); err != nil {
		t.Fatalf("re-block: %v", err)
	}
	// Target-blocks-caller direction: Boris's request to Ana is refused
	// SILENTLY (generic not-found, no "blocked" wording)...
	err := socialRequest(ctx, store, gate, "u-boris", boris1.CharRef, ana.CharRef)
	if !errors.Is(err, errSocialNotFound) {
		t.Fatalf("blocked request must be silent not-found, got %v", err)
	}
	// ...and leaves NO visible trace on either side: the notification the
	// target must never receive does not exist (platform.md §9.3).
	aListTrace, lerr := socialList(ctx, store, "u-ana", ana.CharRef)
	if lerr != nil {
		t.Fatal(lerr)
	}
	if len(aListTrace.Incoming) != 0 {
		t.Fatalf("blocked request leaked into incoming: %+v", aListTrace.Incoming)
	}
	bListTrace, lerr := socialList(ctx, store, "u-boris", boris1.CharRef)
	if lerr != nil {
		t.Fatal(lerr)
	}
	if len(bListTrace.Outgoing) != 0 {
		t.Fatalf("blocked request left an outgoing entry: %+v", bListTrace.Outgoing)
	}
	// Same via the OTHER character of the blocked account: the acting
	// character differs, the blocked ACCOUNT does not.
	if err := socialRequest(ctx, store, gate, "u-boris", boris2.CharRef, ana.CharRef); !errors.Is(err, errSocialNotFound) {
		t.Fatalf("second character: %v", err)
	}
	// Caller-blocks-target direction: explicit "unblock first".
	err = socialRequest(ctx, store, gate, "u-ana", ana.CharRef, boris1.CharRef)
	if !errors.Is(err, errSocialBlocked) {
		t.Fatalf("own block: %v", err)
	}
	// The blocker is invisible to the blocked caller (silent not-found).
	if got := mustFind(t, ctx, store, "u-boris", findRequest{CharRef: ana.CharRef}); got.Found {
		t.Fatalf("blocked caller still finds the blocker: %+v", got)
	}
	// ...while the blocker still sees the target (their own list works).
	if got := mustFind(t, ctx, store, "u-ana", findRequest{CharRef: boris1.CharRef}); !got.Found {
		t.Fatalf("blocker lost visibility: %+v", got)
	}
	// Unblock restores requests.
	if err := socialUnblock(ctx, store, "u-ana", ana.CharRef, boris1.CharRef); err != nil {
		t.Fatalf("unblock: %v", err)
	}
	if err := socialUnblock(ctx, store, "u-ana", ana.CharRef, boris1.CharRef); !errors.Is(err, errSocialNotBlocked) {
		t.Fatalf("double unblock: %v", err)
	}
	if err := socialRequest(ctx, store, gate, "u-ana", ana.CharRef, boris1.CharRef); err != nil {
		t.Fatalf("after unblock: %v", err)
	}
	// Re-block via the SECOND character, then unblock via the FIRST: the
	// entry is keyed by ACCOUNT, so any owned ref reaches it.
	if err := socialBlock(ctx, store, "u-ana", ana.CharRef, boris2.CharRef); err != nil {
		t.Fatalf("re-block via char2: %v", err)
	}
	if err := socialUnblock(ctx, store, "u-ana", ana.CharRef, boris1.CharRef); err != nil {
		t.Fatalf("unblock via char1: %v", err)
	}
	if err := socialUnblock(ctx, store, "u-ana", ana.CharRef, boris1.CharRef); !errors.Is(err, errSocialNotBlocked) {
		t.Fatalf("double unblock: %v", err)
	}
}

func TestBlockKillsPendingButKeepsFriendship(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	ana := makeChar(t, ctx, store, "u-ana", "char-ana", "Ana", 1)
	boris := makeChar(t, ctx, store, "u-boris", "char-boris", "Boris", 1)
	cyra := makeChar(t, ctx, store, "u-cyra", "char-cyra", "Cyra", 1)
	gate := newInviteGate()

	// Ana and Boris are friends.
	if err := socialRequest(ctx, store, gate, "u-ana", ana.CharRef, boris.CharRef); err != nil {
		t.Fatal(err)
	}
	if err := socialAccept(ctx, store, "u-boris", boris.CharRef, ana.CharRef); err != nil {
		t.Fatal(err)
	}
	// Cyra asked Ana; Ana blocks Cyra's account.
	if err := socialRequest(ctx, store, gate, "u-cyra", cyra.CharRef, ana.CharRef); err != nil {
		t.Fatal(err)
	}
	if err := socialBlock(ctx, store, "u-ana", ana.CharRef, cyra.CharRef); err != nil {
		t.Fatal(err)
	}
	// Pending is gone on both sides...
	aList, _ := socialList(ctx, store, "u-ana", ana.CharRef)
	if len(aList.Incoming) != 0 {
		t.Fatalf("incoming survived block: %+v", aList.Incoming)
	}
	cList, _ := socialList(ctx, store, "u-cyra", cyra.CharRef)
	if len(cList.Outgoing) != 0 {
		t.Fatalf("outgoing survived block: %+v", cList.Outgoing)
	}
	// ...the accept is refused (block wins the race)...
	if err := socialAccept(ctx, store, "u-cyra", cyra.CharRef, ana.CharRef); !errors.Is(err, errSocialNotFound) {
		t.Fatalf("accept after block: %v", err)
	}
	// ...and the EXISTING friendship survives (blocks silence contact,
	// they do not dissolve relations — is_blocked gates M6-2B filtering).
	aList, _ = socialList(ctx, store, "u-ana", ana.CharRef)
	if len(aList.Friends) != 1 || aList.Friends[0].Ref != boris.CharRef {
		t.Fatalf("friendship lost on block: %+v", aList.Friends)
	}
}

func TestSameRealmQuery(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	ana := makeChar(t, ctx, store, "u-ana", "char-ana", "Ana", 1)
	boris := makeChar(t, ctx, store, "u-boris", "char-boris", "Boris", 1)
	varga := makeChar(t, ctx, store, "u-varga", "char-varga", "Varga", 2)

	if ok, err := sameRealm(ctx, store, ana.CharRef, boris.CharRef); err != nil || !ok {
		t.Fatalf("same realm: ok=%v err=%v", ok, err)
	}
	if ok, err := sameRealm(ctx, store, ana.CharRef, varga.CharRef); err != nil || ok {
		t.Fatalf("enemy realms must not match: ok=%v err=%v", ok, err)
	}
	if ok, _ := sameRealm(ctx, store, ana.CharRef, "cr_missing"); ok {
		t.Fatal("unknown ref resolved as same-realm")
	}
	if ok, _ := sameRealm(ctx, store, "", boris.CharRef); ok {
		t.Fatal("empty ref resolved as same-realm")
	}
}

// --- decline / remove -------------------------------------------------------------

func TestDeclineAndRemove(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	ana := makeChar(t, ctx, store, "u-ana", "char-ana", "Ana", 1)
	boris := makeChar(t, ctx, store, "u-boris", "char-boris", "Boris", 1)
	gate := newInviteGate()

	// Decline an incoming request: both sides empty, no error after.
	if err := socialRequest(ctx, store, gate, "u-ana", ana.CharRef, boris.CharRef); err != nil {
		t.Fatal(err)
	}
	if err := socialDecline(ctx, store, "u-boris", boris.CharRef, ana.CharRef); err != nil {
		t.Fatalf("decline: %v", err)
	}
	if err := socialDecline(ctx, store, "u-boris", boris.CharRef, ana.CharRef); !errors.Is(err, errSocialNotPending) {
		t.Fatalf("double decline: %v", err)
	}
	aList, _ := socialList(ctx, store, "u-ana", ana.CharRef)
	if len(aList.Outgoing) != 0 {
		t.Fatalf("outgoing after decline: %+v", aList.Outgoing)
	}

	// Remove a friendship.
	if err := socialRequest(ctx, store, gate, "u-ana", ana.CharRef, boris.CharRef); err != nil {
		t.Fatal(err)
	}
	if err := socialAccept(ctx, store, "u-boris", boris.CharRef, ana.CharRef); err != nil {
		t.Fatal(err)
	}
	if err := socialRemove(ctx, store, "u-ana", ana.CharRef, boris.CharRef); err != nil {
		t.Fatalf("remove: %v", err)
	}
	// Idempotent: removing nothing is success, not an error.
	if err := socialRemove(ctx, store, "u-ana", ana.CharRef, boris.CharRef); err != nil {
		t.Fatalf("double remove: %v", err)
	}
	aList, _ = socialList(ctx, store, "u-ana", ana.CharRef)
	bList, _ := socialList(ctx, store, "u-boris", boris.CharRef)
	if len(aList.Friends) != 0 || len(bList.Friends) != 0 {
		t.Fatalf("friends after remove: a=%+v b=%+v", aList.Friends, bList.Friends)
	}
}

// --- limits and rate ---------------------------------------------------------------

func TestFriendAndBlockLimits(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	me := makeChar(t, ctx, store, "u-me", "char-me", "Hero", 1)
	var gate *inviteGate // rate-limited separately; see comment above

	// Fill the friend list to the cap (100 accepted friends).
	for i := 0; i < friendLimit; i++ {
		other := makeChar(t, ctx, store, "u-f"+strconv.Itoa(i), "char-f"+strconv.Itoa(i),
			"Friend"+strconv.Itoa(i), 1)
		if err := socialRequest(ctx, store, gate, "u-me", me.CharRef, other.CharRef); err != nil {
			t.Fatalf("friend %d request: %v", i, err)
		}
		if err := socialAccept(ctx, store, "u-f"+strconv.Itoa(i), other.CharRef, me.CharRef); err != nil {
			t.Fatalf("friend %d accept: %v", i, err)
		}
	}
	extra := makeChar(t, ctx, store, "u-extra", "char-extra", "Extra", 1)
	if err := socialRequest(ctx, store, gate, "u-me", me.CharRef, extra.CharRef); !errors.Is(err, errSocialFriendLimit) {
		t.Fatalf("101st friend: %v", err)
	}
	// The block list has its own cap.
	for i := 0; i < blockLimit; i++ {
		other := makeChar(t, ctx, store, "u-b"+strconv.Itoa(i), "char-b"+strconv.Itoa(i),
			"Blocked"+strconv.Itoa(i), 1)
		if err := socialBlock(ctx, store, "u-me", me.CharRef, other.CharRef); err != nil {
			t.Fatalf("block %d: %v", i, err)
		}
	}
	blocked := makeChar(t, ctx, store, "u-bx", "char-bx", "BlockedX", 1)
	if err := socialBlock(ctx, store, "u-me", me.CharRef, blocked.CharRef); !errors.Is(err, errSocialBlockLimit) {
		t.Fatalf("101st block: %v", err)
	}
}

func TestOutgoingPendingCap(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	me := makeChar(t, ctx, store, "u-me", "char-me", "Hero", 1)
	var gate *inviteGate
	for i := 0; i < maxOutgoing; i++ {
		other := makeChar(t, ctx, store, "u-t"+strconv.Itoa(i), "char-t"+strconv.Itoa(i),
			"Target"+strconv.Itoa(i), 1)
		if err := socialRequest(ctx, store, gate, "u-me", me.CharRef, other.CharRef); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	sixth := makeChar(t, ctx, store, "u-t5", "char-t5", "Target5", 1)
	if err := socialRequest(ctx, store, gate, "u-me", me.CharRef, sixth.CharRef); !errors.Is(err, errSocialPendingCap) {
		t.Fatalf("6th pending: %v", err)
	}
	list, err := socialList(ctx, store, "u-me", me.CharRef)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Outgoing) != maxOutgoing {
		t.Fatalf("outgoing = %d, want %d", len(list.Outgoing), maxOutgoing)
	}
}

func TestInviteGateBurstAndRefill(t *testing.T) {
	gate := newInviteGate()
	clock := time.Now()
	gate.now = func() time.Time { return clock }

	for i := 0; i < 3; i++ {
		if !gate.allow("u-a") {
			t.Fatalf("burst token %d denied", i)
		}
	}
	if gate.allow("u-a") {
		t.Fatal("4th immediate invite must be denied (burst 3)")
	}
	// One token every 2 s: after 1 s still denied, after 2 s allowed.
	clock = clock.Add(time.Second)
	if gate.allow("u-a") {
		t.Fatal("refill after 1 s must not be enough")
	}
	clock = clock.Add(time.Second)
	if !gate.allow("u-a") {
		t.Fatal("refill after 2 s must allow one invite")
	}
	if gate.allow("u-a") {
		t.Fatal("only one token refills per window")
	}
	// Other actors are independent.
	if !gate.allow("u-b") {
		t.Fatal("second actor has its own bucket")
	}
}

func TestRequestRateLimited(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	ana := makeChar(t, ctx, store, "u-ana", "char-ana", "Ana", 1)
	boris := makeChar(t, ctx, store, "u-boris", "char-boris", "Boris", 1)
	gate := newInviteGate()
	clock := time.Now()
	gate.now = func() time.Time { return clock }

	// Drain the burst with requests to other characters, then the next
	// one is refused by the gate BEFORE any storage work.
	for i := 0; i < 3; i++ {
		other := makeChar(t, ctx, store, "u-x"+strconv.Itoa(i), "char-x"+strconv.Itoa(i),
			"X"+strconv.Itoa(i), 1)
		if err := socialRequest(ctx, store, gate, "u-ana", ana.CharRef, other.CharRef); err != nil {
			t.Fatalf("burst %d: %v", i, err)
		}
	}
	err := socialRequest(ctx, store, gate, "u-ana", ana.CharRef, boris.CharRef)
	if !errors.Is(err, errSocialRate) {
		t.Fatalf("4th immediate request: %v", err)
	}
	// The refused request left no trace.
	list, lerr := socialList(ctx, store, "u-ana", ana.CharRef)
	if lerr != nil {
		t.Fatal(lerr)
	}
	if len(list.Outgoing) != 3 {
		t.Fatalf("outgoing after rate refusal = %d, want 3", len(list.Outgoing))
	}
	// After the refill window the request goes through.
	clock = clock.Add(2 * time.Second)
	if err := socialRequest(ctx, store, gate, "u-ana", ana.CharRef, boris.CharRef); err != nil {
		t.Fatalf("after refill: %v", err)
	}
}

// --- error codes (RPC contract) -----------------------------------------------------

func TestSocialErrorCodes(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
	}{
		{errSocialNotFound, 5},
		{errSocialBlocked, 9},
		{errSocialRealm, 9},
		{errSocialNotPending, 9},
		{errSocialNotBlocked, 9},
		{errSocialFriendLimit, 8},
		{errSocialBlockLimit, 8},
		{errSocialPendingCap, 8},
		{errSocialRate, 8},
		{errSocialSelf, 3},
		{errSocialNoIdentity, 3},
		{ErrForbiddenUser, 7},
		{ErrVersionConflict, 10},
	} {
		mapped := mapSocialErr(tc.err)
		re, ok := mapped.(*runtime.Error)
		if !ok {
			t.Fatalf("%v: not a runtime.Error: %T", tc.err, mapped)
		}
		if re.Code != tc.code {
			t.Fatalf("%v: code = %d, want %d", tc.err, re.Code, tc.code)
		}
	}
}

// --- RPC wiring ---------------------------------------------------------------------

func TestSocialRPCWiring(t *testing.T) {
	ctx := context.Background()
	store := newFakeSocialStore()
	ana := makeChar(t, ctx, store, "u-ana", "char-ana", "Ana", 1)
	boris := makeChar(t, ctx, store, "u-boris", "char-boris", "Boris", 1)
	gate := newInviteGate()

	// social_find over the wire.
	out, err := rpcSocialFind(store)(socialCtx("u-ana"), silentLogger{}, nil, nil,
		`{"name":"boris"}`)
	if err != nil {
		t.Fatalf("rpc find: %v", err)
	}
	if out == "" || !containsAll(out, `"found":true`, boris.CharRef) {
		t.Fatalf("rpc find output: %s", out)
	}

	// social_request + social_list over the wire.
	if _, err := rpcSocialRequest(store, gate)(socialCtx("u-ana"), silentLogger{}, nil, nil,
		`{"actor_ref":"`+ana.CharRef+`","char_ref":"`+boris.CharRef+`"}`); err != nil {
		t.Fatalf("rpc request: %v", err)
	}
	out, err = rpcSocialList(store)(socialCtx("u-boris"), silentLogger{}, nil, nil,
		`{"actor_ref":"`+boris.CharRef+`"}`)
	if err != nil {
		t.Fatalf("rpc list: %v", err)
	}
	if !containsAll(out, `"incoming"`, ana.CharRef) {
		t.Fatalf("rpc list output: %s", out)
	}

	// A payload charref from another account maps to PERMISSION_DENIED.
	_, err = socialRPC(store, socialAccept)(socialCtx("u-ana"), silentLogger{}, nil, nil,
		`{"actor_ref":"`+boris.CharRef+`","char_ref":"`+ana.CharRef+`"}`)
	re, ok := err.(*runtime.Error)
	if !ok || re.Code != 7 {
		t.Fatalf("foreign accept: %v", err)
	}
	// Missing session user maps to INVALID_ARGUMENT (sessionUser error).
	_, err = rpcSocialList(store)(context.Background(), silentLogger{}, nil, nil,
		`{"actor_ref":"x"}`)
	re, ok = err.(*runtime.Error)
	if !ok || re.Code != 3 {
		t.Fatalf("no session: %v", err)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

// --- projection stability (the live race, made deterministic) ------------------

// hookStore fires a callback AFTER each social write — the test uses it to
// slip a racing transition in between the projection's reads and writes.
type hookStore struct {
	*fakeSocialStore
	onWrite func(key string)
}

func (h *hookStore) WriteSocial(ctx context.Context, key, value, version string) error {
	if err := h.fakeSocialStore.WriteSocial(ctx, key, value, version); err != nil {
		return err
	}
	if h.onWrite != nil {
		h.onWrite(key)
	}
	return nil
}

// TestProjectionSurvivesRacingTransition reproduces the live matrix
// failure: the pair converges to accepted while a STALE projection (from
// a read taken before the accept) lands last and clobbers the indexes
// back to pending. projectPairIndexes must notice the drift and
// re-project — the final read model has to match the pair truth.
func TestProjectionSurvivesRacingTransition(t *testing.T) {
	ctx := context.Background()
	base := newFakeSocialStore()
	ana := makeChar(t, ctx, base, "u-ana", "char-ana", "Ana", 1)
	boris := makeChar(t, ctx, base, "u-boris", "char-boris", "Boris", 1)
	sumA := summarize(ana)
	sumB := summarize(boris)
	key := pairKey(ana.CharRef, boris.CharRef)

	// The stale read this projection computes from: B alone requested.
	stale := `{"req":["` + boris.CharRef + `"],"rev":1}`
	if err := base.WriteSocial(ctx, key, stale, ""); err != nil {
		t.Fatal(err)
	}

	raced := false
	store := &hookStore{fakeSocialStore: base}
	store.onWrite = func(written string) {
		// Exactly once — right after the FIRST index write — the racing
		// writer commits the accept and its own (correct) projection.
		if raced || written == key {
			return
		}
		raced = true
		accepted := `{"req":["` + boris.CharRef + `","` + ana.CharRef +
			`"],"rev":2,"accepted":true}`
		if err := base.WriteSocial(ctx, key, accepted, ""); err != nil {
			t.Fatal(err)
		}
		projA := `{"friends":[{"ref":"` + boris.CharRef + `","name":"Boris","realm":1}]}`
		projB := `{"friends":[{"ref":"` + ana.CharRef + `","name":"Ana","realm":1}]}`
		if err := base.WriteSocial(ctx, friendIndexKey(ana.CharRef), projA, ""); err != nil {
			t.Fatal(err)
		}
		if err := base.WriteSocial(ctx, friendIndexKey(boris.CharRef), projB, ""); err != nil {
			t.Fatal(err)
		}
	}

	// The stale projector runs against the raced store: its own writes
	// would leave pending entries; the verify loop must re-project.
	if err := projectPairIndexes(ctx, store, ana.CharRef, boris.CharRef, sumA, sumB); err != nil {
		t.Fatalf("projectPairIndexes: %v", err)
	}
	if !raced {
		t.Fatal("race hook never fired")
	}
	idxA, err := readFriendIndex(ctx, base, ana.CharRef)
	if err != nil {
		t.Fatal(err)
	}
	idxB, err := readFriendIndex(ctx, base, boris.CharRef)
	if err != nil {
		t.Fatal(err)
	}
	if len(idxA.Friends) != 1 || idxA.Friends[0].Ref != boris.CharRef {
		t.Fatalf("A index = %+v, want friends=[Boris] (pair truth)", idxA)
	}
	if len(idxB.Friends) != 1 || idxB.Friends[0].Ref != ana.CharRef {
		t.Fatalf("B index = %+v, want friends=[Ana] (pair truth)", idxB)
	}
	if len(idxA.Outgoing)+len(idxA.Incoming)+len(idxB.Outgoing)+len(idxB.Incoming) != 0 {
		t.Fatalf("pending entries survived: A=%+v B=%+v", idxA, idxB)
	}
}
