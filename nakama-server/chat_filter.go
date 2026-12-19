package main

// M6-2B §7.1 — chat rate limits, repetition and block filtering, the
// rules of social.md §5/§12.2 applied PER BOUND CHARACTER:
//
//	talk (say/zone/no-service channels) 1/s burst5
//	whisper                             1/s burst3
//	new whisper recipients               5/min burst5 (a recent
//	  interlocutor — someone you talked with in5 min, both directions —
//	  does not count, so replying to six strangers in a row is free)
//	repetition: the same text as the last ACCEPTED one within10 s in the
//	  same scope (public channels share the check; a whisper counts per
//	  recipient) is dropped
//
// The token is spent BEFORE sanitizing (an honest client sanitizes
// first, so empty/over-long text still costs its token — §12.2). Drops
// warn the player at most once per second. Block filtering runs at
// delivery time with fresh reads (a block committed before the NEXT
// message always applies) and one read per unique account per message —
// the charref→uid binding is immutable, so it is cached forever.

import (
	"context"
	"sync"
	"time"
)

// chatBucket is a token bucket (rate tokens/second, burst capacity).
type chatBucket struct {
	mu    sync.Mutex // M6-2B.1 §2.1: buckets are mutated by concurrent sends
	rate  float64
	burst float64
	tok   float64
	last  time.Time
}

func newChatBucket(rate float64, burst float64, now time.Time) *chatBucket {
	return &chatBucket{rate: rate, burst: burst, tok: burst, last: now}
}

// allow takes one token, refilling by elapsed time first.
// allow takes one token. tokensRefill must be called with b.mu held
// (it is only ever called from here).
func (b *chatBucket) allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.last.IsZero() {
		b.last = now
	}
	b.tokensRefill(now)
	if b.tok < 1 {
		return false
	}
	b.tok--
	return true
}

func (b *chatBucket) tokensRefill(now time.Time) {
	elapsed := now.Sub(b.last).Seconds()
	if elapsed <= 0 {
		return
	}
	b.tok += elapsed * b.rate
	if b.tok > b.burst {
		b.tok = b.burst
	}
	b.last = now
}

// chatTalkState is one bound character's conversation state.
type chatTalkState struct {
	mu         sync.Mutex  // M6-2B.1 §2.1: recent/lastText/lastWarn under contention
	talk       *chatBucket // say/zone/unsupported:1/s burst5
	whisper    *chatBucket //1/s burst3
	recipients *chatBucket // new whisper recipients:5/min burst5

	lastWarn time.Time // system-warning throttle (1/s)

	// Repetition (§5): the last ACCEPTED text and its scope.
	lastText   string
	lastTextAt time.Time
	lastScope  string // "pub" for say/zone, the target ref for whispers

	// Recent interlocutors (whisper,5 min): both directions of every
	// delivered whisper, pruned on write.
	recent map[string]time.Time
}

// chatRateRegistry holds per-character state (keyed by CharRef — the
// bound identity; a character switch gets its own buckets, matching the
// original per-character phase-5 rule).
type chatRateRegistry struct {
	mu     sync.Mutex
	states map[string]*chatTalkState
	now    func() time.Time
}

var chatRates = &chatRateRegistry{
	states: map[string]*chatTalkState{},
	now:    time.Now,
}

func (r *chatRateRegistry) forCharacter(charRef string) *chatTalkState {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.states[charRef]
	if !ok {
		now := r.now()
		st = &chatTalkState{
			talk:       newChatBucket(1, 5, now),
			whisper:    newChatBucket(1, 3, now),
			recipients: newChatBucket(5.0/60.0, 5, now), //5 per minute
			recent:     map[string]time.Time{},
		}
		r.states[charRef] = st
	}
	return st
}

// resetChatRates clears every character's buckets (tests start from a
// known token state; production never calls this).
func resetChatRates() {
	chatRates.mu.Lock()
	chatRates.states = map[string]*chatTalkState{}
	chatRates.mu.Unlock()
}

// chatPruneRates drops characters idle for10 minutes (bound on reconnect
// anyway) so the map cannot grow without bound.
// chatPruneRates drops characters idle for10 minutes. M6-2B.1 §2.1:
// the registry lock guards the MAP, each state' own lock guards its
// fields, and the lock order is always registry → state (no state
// method ever takes the registry lock), so pruning never races a
// concurrent send and never holds a lock across IO.
func chatPruneRates() {
	chatRates.mu.Lock()
	refs := make([]string, 0, len(chatRates.states))
	for ref := range chatRates.states {
		refs = append(refs, ref)
	}
	chatRates.mu.Unlock()
	cutoff := chatRates.now().Add(-10 * time.Minute)
	for _, ref := range refs {
		chatRates.mu.Lock()
		if st := chatRates.states[ref]; st != nil && st.isIdle(cutoff) {
			delete(chatRates.states, ref)
		}
		chatRates.mu.Unlock()
	}
}

// startChatRatePruner drops idle rate states until ctx ends (the map
// stays bounded; sends racing the prune are safe by the lock order).
func startChatRatePruner(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(chatPresenceTick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				chatPruneRates()
			}
		}
	}()
}

// isIdle reports whether nothing happened since the cutoff (called
// with the state lock; also used under the registry lock — the
// documented registry → state order).
func (st *chatTalkState) isIdle(cutoff time.Time) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.lastWarn.Before(cutoff) && st.lastTextAt.Before(cutoff)
}

// chatRecentInterlocutor reports a whisper target counted as RECENT
// (exempt from the new-recipient bucket) — and refreshes the window.
func (st *chatTalkState) touchInterlocutor(other string, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.recent[other] = now
	for k, t := range st.recent {
		if now.Sub(t) > 5*time.Minute {
			delete(st.recent, k)
		}
	}
}

func (st *chatTalkState) isRecentInterlocutor(other string, now time.Time) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	t, ok := st.recent[other]
	return ok && now.Sub(t) <= 5*time.Minute
}

// chatShouldWarn reports whether a drop may show its system line right
// now (at most one warning per second, §5).
func (st *chatTalkState) shouldWarn(now time.Time) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if now.Sub(st.lastWarn) < time.Second {
		return false
	}
	st.lastWarn = now
	return true
}

// chatIsRepeat reports the repetition drop: the same cleaned text as the
// last ACCEPTED one within10 s in the same scope.
func (st *chatTalkState) isRepeat(text, scope string, now time.Time) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.lastText != "" && st.lastText == text && st.lastScope == scope &&
		now.Sub(st.lastTextAt) <= 10*time.Second
}

func (st *chatTalkState) rememberAccepted(text, scope string, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.lastText = text
	st.lastScope = scope
	st.lastTextAt = now
}

// --- charref → account cache (immutable binding) ---------------------------------

var (
	chatUIDMu    sync.RWMutex
	chatUIDCache = map[string]string{} // CharRef → account id (permanent)
)

// chatUIDFor resolves (and caches) the ACCOUNT behind a character ref.
func chatUIDFor(ctx context.Context, io socialIO, charRef string) (string, error) {
	chatUIDMu.RLock()
	uid, ok := chatUIDCache[charRef]
	chatUIDMu.RUnlock()
	if ok {
		return uid, nil
	}
	resolved, _, found, err := ResolveCharRef(ctx, io, charRef)
	if err != nil {
		return "", err
	}
	if !found || resolved == "" {
		return "", errSocialNotFound
	}
	chatUIDMu.Lock()
	chatUIDCache[charRef] = resolved
	chatUIDMu.Unlock()
	return resolved, nil
}

// --- delivery-time block filtering ------------------------------------------------

// chatWhisperBlocked applies BOTH block directions to a whisper with the
// unified silent answer: either side having blocked the other makes the
// target "not connected" (platform.md §9.3 — the blocker's own list and
// the target's list are both consulted, freshly, every message).
func chatWhisperBlocked(ctx context.Context, io socialIO, callerUID, targetUID string) (bool, error) {
	if callerUID == targetUID {
		return false, nil
	}
	// Fresh reads per message: a block committed before THIS message
	// always applies (no cross-message cache).
	blocks, err := blocksContain(ctx, io, targetUID, callerUID)
	if err != nil {
		return false, err
	}
	if blocks {
		return true, nil
	}
	return blocksContain(ctx, io, callerUID, targetUID)
}

// chatFilterRecipients drops candidates the caller and the candidate
// have blocked (either direction, account-level). One block-list read
// per UNIQUE account per message; charref→uid lookups come from the
// permanent cache. Returns the surviving refs in input order.
func chatFilterRecipients(ctx context.Context, io socialIO, callerUID string, candidates []string) ([]string, error) {
	if len(candidates) == 0 {
		return candidates, nil
	}
	// Resolve the candidates' accounts first (cached charref→uid), then
	// read EVERY block list — the caller's and all candidates' — in ONE
	// storage round trip (M6-2B.1 §2.3: N recipients used to cost N+1
	// reads; one batch keeps the "committed block applies to THIS
	// message" semantics with fresh reads).
	uids := make([]string, 0, len(candidates)+1)
	uidOf := make(map[string]string, len(candidates))
	seen := map[string]bool{callerUID: true}
	uids = append(uids, callerUID)
	for _, ref := range candidates {
		uid, err := chatUIDFor(ctx, io, ref)
		if err != nil {
			continue // unresolvable candidate: drop, never deliver blind
		}
		uidOf[ref] = uid
		if !seen[uid] {
			seen[uid] = true
			uids = append(uids, uid)
		}
	}
	blocksOf, err := readBlocksBatch(ctx, io, uids)
	if err != nil {
		return nil, err
	}
	callerBlocks := blocksOf[callerUID]
	if callerBlocks == nil {
		callerBlocks = &blockIndex{}
	}
	out := make([]string, 0, len(candidates))
	for _, ref := range candidates {
		uid, ok := uidOf[ref]
		if !ok {
			continue // dropped above: unresolvable
		}
		if callerBlocks.has(uid) {
			continue // caller blocked this account
		}
		list := blocksOf[uid]
		if list == nil {
			list = &blockIndex{}
		}
		if list.has(callerUID) {
			continue // this account blocked the caller (covers char switches)
		}
		out = append(out, ref)
	}
	return out, nil
}
