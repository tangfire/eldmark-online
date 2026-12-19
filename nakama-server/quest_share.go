package main

// Quest sharing (social.md §3.3, quests.md §2.5): any member may offer
// an ACTIVE quest to the rest of the party inside the same zone; the
// offer "reaches whoever meets the requirements and has not done it",
// and starting it is each target's own choice — on accepting, the quest
// starts at stage 0 with THEIR OWN fresh progress, never a copy of the
// sender's counters or rewards. One offer every 3 s per player.
//
// Pure rules, no IO and no clock reads (now is always a parameter, like
// the rest of the quest package): QuestShareBoard holds the pending
// offers and the per-sender cooldown; the caller (the future RPC layer,
// M6-2C.2) resolves the party roster, each member's zone instance and
// their quest state BEFORE every call and passes them in — the four
// response-time re-checks (party, character, instance, quest eligibility)
// therefore run against facts the caller just fetched.

import (
	"errors"
	"strconv"
	"sync"
)

// Share errors (mapped to RPC codes by the integration layer).
var (
	ErrShareOfferNotFound    = errors.New("share offer not found")
	ErrShareOfferExpired     = errors.New("share offer expired")
	ErrShareRateLimited      = errors.New("share offer rate limited")
	ErrShareWrongZone        = errors.New("share responder is not in the offer's zone")
	ErrShareNotInParty       = errors.New("share responder is not in the party")
	ErrShareAlreadyResponded = errors.New("share offer already answered")
)

const (
	// questShareTTLSeconds bounds one offer's life (slice choice: the
	// docs define the3 s rate but no offer lifetime;60 s matches the
	// invitation TTL so a stale prompt cannot linger).
	questShareTTLSeconds int64 = 60
	// questShareCooldownSeconds is the original "one offer every3 s per
	// player" (social.md §3.3).
	questShareCooldownSeconds int64 = 3
)

// ShareMember is one party member as the caller sees them AT THE TIME OF
// THE CALL: the global key, the zone instance they are currently in and
// their quest progress. The RPC layer resolves all three outside any
// critical section (M6-2C.2); a nil Quests is treated as an empty
// progress (never eligible, never active).
type ShareMember struct {
	Ref    string
	Zone   string
	Quests *QuestProgress
}

func progressOf(m ShareMember) *QuestProgress {
	if m.Quests == nil {
		return &QuestProgress{}
	}
	return m.Quests
}

// QuestShareOffer is one pending offer. Responded records who already
// accepted it (duplicate responses are refused with zero side effects).
type QuestShareOffer struct {
	OfferID   string `json:"offer_id"`
	From      string `json:"from"`
	QuestID   string `json:"quest_id"`
	Zone      string `json:"zone"`
	CreatedAt int64  `json:"created_at"`
	ExpiresAt int64  `json:"expires_at"`
	// Responded records who ANSWERED (accept or decline) — one response
	// per member, either way (M6-2C-NIGHT-02 N).
	Responded []string `json:"responded"`
	// Recipients are the members the offer was pushed to (expiry
	// cancellations go back to them plus the sender).
	Recipients []string `json:"recipients"`
}

// QuestShareBoard holds the live offers plus the per-sender cooldowns.
// One live offer per sender keeps the board bounded by the party size;
// a newer offer supersedes the sender's previous one (its id dies with
// it). No goroutine: Expire() is the periodic backstop, Respond also
// drops an expired offer lazily (same discipline as the party core).
type QuestShareBoard struct {
	// mu serializes every board operation: concurrent accepts of ONE
	// offer race here, never inside the caller's storage transaction
	// (M6-2C-NIGHT-02 N).
	mu        sync.Mutex
	offers    map[string]*QuestShareOffer
	bySender  map[string]string // sender ref → their live offer id
	lastOffer map[string]int64  // sender ref → last accepted offer time
	seq       uint64
}

// NewQuestShareBoard builds an empty board.
func NewQuestShareBoard() *QuestShareBoard {
	return &QuestShareBoard{
		offers:    map[string]*QuestShareOffer{},
		bySender:  map[string]string{},
		lastOffer: map[string]int64{},
	}
}

func shareMember(party []ShareMember, ref string) (ShareMember, bool) {
	for _, m := range party {
		if m.Ref == ref {
			return m, true
		}
	}
	return ShareMember{}, false
}

// Offer publishes from's ACTIVE quest to the eligible members of their
// party. party is the roster AT OFFER TIME (it must contain the sender);
// zone is the sender's current instance. Returns the stored offer and
// the members the RPC should push it to: everyone except the sender who
// is in the SAME zone and for whom CanAccept passes right now ("reaches
// whoever meets the requirements and has not done it").
//
// Validation order: definition → sender in party → sender holds the quest
// active → cooldown. A refused attempt does not consume the3 s cooldown;
// a new offer supersedes the sender's previous one.
func (b *QuestShareBoard) Offer(from, questID, zone string, party []ShareMember,
	now int64) (QuestShareOffer, []string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	def, ok := questDef(questID)
	if !ok {
		return QuestShareOffer{}, nil, ErrQuestNotFound
	}
	sender, ok := shareMember(party, from)
	if !ok {
		return QuestShareOffer{}, nil, ErrShareNotInParty
	}
	senderQ := progressOf(sender)
	senderQ.resetExpiredDaily(now)
	if !senderQ.IsActive(questID) {
		// an offer is of a quest the sender HOLDS (active, unfinished)
		return QuestShareOffer{}, nil, ErrQuestNotActive
	}
	if last, seen := b.lastOffer[from]; seen && now-last < questShareCooldownSeconds {
		return QuestShareOffer{}, nil, ErrShareRateLimited
	}

	if oldID, live := b.bySender[from]; live {
		delete(b.offers, oldID) // supersede: the old id dies
	}
	b.seq++
	offer := &QuestShareOffer{
		OfferID:   "share:" + from + ":" + strconv.FormatUint(b.seq, 10),
		From:      from,
		QuestID:   questID,
		Zone:      zone,
		CreatedAt: now,
		ExpiresAt: now + questShareTTLSeconds,
	}
	b.bySender[from] = offer.OfferID
	b.lastOffer[from] = now

	var recipients []string
	for _, m := range party {
		if m.Ref == from || m.Zone != zone {
			continue // never the sender; only the same instance (§3.3)
		}
		q := progressOf(m)
		q.resetExpiredDaily(now)
		if q.CanAccept(def, now) == nil {
			recipients = append(recipients, m.Ref)
		}
	}
	offer.Recipients = recipients
	b.offers[offer.OfferID] = offer
	return *offer, recipients, nil
}

// Respond is the target's active consent: the quest starts at stage 0 on
// THEIR progress. Everything is re-checked against the roster passed in
// RIGHT NOW — the offer is live, the responder is still in the party,
// still in the offer's zone instance, has not answered this offer before,
// and the quest is still acceptable for them (not active, not completed,
// prerequisites done). Any failure is zero-side-effect; success records
// the response so a duplicate can never double-accept.
func (b *QuestShareBoard) Respond(offerID, responder string, party []ShareMember,
	now int64) (QuestShareOffer, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	offer, ok := b.offers[offerID]
	if !ok {
		return QuestShareOffer{}, ErrShareOfferNotFound
	}
	if now > offer.ExpiresAt {
		b.removeOffer(offerID)
		return QuestShareOffer{}, ErrShareOfferExpired
	}
	for _, ref := range offer.Responded {
		if ref == responder {
			return QuestShareOffer{}, ErrShareAlreadyResponded
		}
	}
	member, ok := shareMember(party, responder)
	if !ok {
		return QuestShareOffer{}, ErrShareNotInParty // left the party since the offer
	}
	if member.Zone != offer.Zone {
		return QuestShareOffer{}, ErrShareWrongZone // switched zone since the offer
	}
	def, ok := questDef(offer.QuestID)
	if !ok {
		return QuestShareOffer{}, ErrQuestNotFound
	}
	q := progressOf(member)
	q.resetExpiredDaily(now) // same daily reset the accept RPC does
	if err := q.Accept(def, now); err != nil {
		return QuestShareOffer{}, err // active / completed / prereq — re-validated
	}
	offer.Responded = append(offer.Responded, responder)
	return *offer, nil
}

// Expire drops every offer past its deadline and RETURNS them so the
// caller can push the cancellation to their recipients (the notices are
// addressed; nothing here sends). Bounded, no per-offer goroutine.
func (b *QuestShareBoard) Expire(now int64) []QuestShareOffer {
	b.mu.Lock()
	defer b.mu.Unlock()
	var expired []QuestShareOffer
	for id, o := range b.offers {
		if now > o.ExpiresAt {
			expired = append(expired, *o)
			b.removeOffer(id)
		}
	}
	return expired
}

// Decline is the target's refusal: it records the answer (one response
// per member either way) without touching any quest state — and without
// consuming the responder's eligibility for anything else.
func (b *QuestShareBoard) Decline(offerID, responder string, now int64) (QuestShareOffer, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	offer, ok := b.offers[offerID]
	if !ok {
		return QuestShareOffer{}, ErrShareOfferNotFound
	}
	if now > offer.ExpiresAt {
		b.removeOffer(offerID)
		return QuestShareOffer{}, ErrShareOfferExpired
	}
	for _, ref := range offer.Responded {
		if ref == responder {
			return QuestShareOffer{}, ErrShareAlreadyResponded
		}
	}
	offer.Responded = append(offer.Responded, responder)
	return *offer, nil
}

// Live returns the offer of its id for reads/tests (nil when absent).
func (b *QuestShareBoard) Live(offerID string) (QuestShareOffer, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	o, ok := b.offers[offerID]
	if !ok {
		return QuestShareOffer{}, false
	}
	return *o, true
}

func (b *QuestShareBoard) removeOffer(id string) {
	if o, ok := b.offers[id]; ok {
		if b.bySender[o.From] == id {
			delete(b.bySender, o.From)
		}
		delete(b.offers, id)
	}
}
