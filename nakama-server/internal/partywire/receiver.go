package partywire

// The reference receiver (M6-2C.1d): the client-side state machine the
// Godot port will mirror. It is handed decoded payloads by the transport
// and applies them with the ordering rules:
//
//   - roster / party events: strictly contiguous revisions. An older or
//     repeated revision is dropped (state untouched); a GAP (version
//     jump) is not applied — the receiver asks for a PartySnapshot
//     instead. A roster whose revision equals the current one is the
//     idempotent echo of the change an event already reported (the
//     transport sends event first, roster second, same revision).
//   - party events additionally dedup by a composite key
//     (party, revision, kind, subject, invite, reason): ONE revision can
//     carry SEVERAL different events (a join emits cancellations plus
//     member_joined), so the revision alone must never dedup them, and a
//     redelivered event must not double-notify.
//   - status frames: per-party seq, latest wins. An older frame is
//     dropped; a gap is accepted (states are self-contained); a frame for
//     a party the receiver has no roster for requests a snapshot.
//   - invitations: keyed by invite_id; a cancellation for an unknown id
//     is a no-op. Party ids are strings on the wire and here.
//   - PartySnapshot is authoritative: it replaces the party view and
//     clears the pending resync, unless it is older than what we hold.
//
// A party the receiver left or that disbanded becomes a tombstone: late
// events are dropped by revision and late status frames are ignored
// (never a resync loop). Tombstones are bounded (tombstoneCap, oldest
// evicted first).

import "sort"

// Outcome of one Apply call.
type Outcome int

const (
	// Applied: the message changed (or refreshed) the receiver's state.
	Applied Outcome = iota
	// Dropped: old, duplicate, unknown or malformed-but-harmless — no
	// state change and no client action required.
	Dropped
	// Resync: a revision gap or a status for an unknown party — the
	// client must request a PartySnapshot for ResyncParty.
	Resync
	// Malformed: the payload is not decodable at all.
	Malformed
)

// tombstoneCap bounds the left/disbanded party tombstones (and, in the
// extreme, the whole table: a receiver belongs to one live party).
const tombstoneCap = 128

// eventDedupCap bounds the redelivered-event key set.
const eventDedupCap = 256

type partyView struct {
	revision  uint64
	leader    string
	members   []RosterMember
	left      bool // tombstone: disbanded or the receiver left
	statusSeq uint64
	status    []StatusMember
}

// Receiver is the reference client-side party state machine.
type Receiver struct {
	parties map[string]*partyView
	order   []string // insertion order for tombstone eviction
	invites map[uint64]PartyInvitation
	// pendingResync is the set of parties whose snapshot the client has
	// not pulled yet (cleared by an accepted snapshot).
	pendingResync map[string]bool
	eventKeys     map[string]bool
	eventOrder    []string
	// retired are invitation ids that were cancelled (or dropped by an
	// authoritative snapshot): a delayed duplicate of the create message
	// can never resurrect them (M6-2C-NIGHT-02 H3). Bounded FIFO.
	retired      map[uint64]bool
	retiredOrder []uint64
	// offers are transient share prompts keyed by offer id (a missed one
	// is simply re-offered by the sender; no snapshot carries them).
	offers map[string]QuestShareOfferMsg
	// resyncs counts Resync OUTCOMES (revision gaps, status-before-
	// roster) — the client-side "pull a snapshot" pressure gauge
	// (M6-2C-NIGHT-02 S). A counter, never a per-party label.
	resyncs uint64
}

// NewReceiver builds an empty receiver.
func NewReceiver() *Receiver {
	return &Receiver{
		parties:       map[string]*partyView{},
		invites:       map[uint64]PartyInvitation{},
		pendingResync: map[string]bool{},
		eventKeys:     map[string]bool{},
		retired:       map[uint64]bool{},
		offers:        map[string]QuestShareOfferMsg{},
	}
}

// Resyncs counts how often Apply demanded a snapshot (bounded counter,
// no party ids — M6-2C-NIGHT-02 S).
func (r *Receiver) Resyncs() uint64 { return r.resyncs }

// Apply feeds one wire payload into the state machine. partyID (the
// second result) names the party a Resync applies to ("" when none).
func (r *Receiver) Apply(data []byte) (Outcome, string) {
	out, pid := r.apply(data)
	if out == Resync {
		r.resyncs++
	}
	return out, pid
}

func (r *Receiver) apply(data []byte) (Outcome, string) {
	env, err := DecodeEnvelope(data)
	if err != nil {
		return Malformed, ""
	}
	switch env.Type {
	case TypeRoster:
		var m PartyRoster
		if err := unmarshal(env.Raw, &m); err != nil {
			return Malformed, ""
		}
		return r.applyRoster(m), m.PartyID
	case TypeMemberJoined:
		var m PartyMemberJoined
		if err := unmarshal(env.Raw, &m); err != nil {
			return Malformed, ""
		}
		return r.applyEvent(m.PartyID, m.Revision, "joined:"+m.Subject+":"+m.SubjectName), m.PartyID
	case TypeMemberLeft:
		var m PartyMemberLeft
		if err := unmarshal(env.Raw, &m); err != nil {
			return Malformed, ""
		}
		return r.applyEvent(m.PartyID, m.Revision,
			"left:"+m.Subject+":"+m.Reason), m.PartyID
	case TypeLeaderChanged:
		var m PartyLeaderChanged
		if err := unmarshal(env.Raw, &m); err != nil {
			return Malformed, ""
		}
		return r.applyEvent(m.PartyID, m.Revision, "leader:"+m.Leader), m.PartyID
	case TypeDisbanded:
		var m PartyDisbanded
		if err := unmarshal(env.Raw, &m); err != nil {
			return Malformed, ""
		}
		return r.applyEvent(m.PartyID, m.Revision, "disbanded"), m.PartyID
	case TypeStatus:
		var m PartyStatus
		if err := unmarshal(env.Raw, &m); err != nil {
			return Malformed, ""
		}
		return r.applyStatus(m), m.PartyID
	case TypeInvitation:
		var m PartyInvitation
		if err := unmarshal(env.Raw, &m); err != nil {
			return Malformed, ""
		}
		id, ok := ParseID(m.InviteID)
		if !ok || m.From == "" {
			return Dropped, ""
		}
		if r.retired[id] {
			return Dropped, "" // cancelled before: a late create never resurrects it
		}
		if _, dup := r.invites[id]; dup {
			return Dropped, "" // redelivered invitation
		}
		r.invites[id] = m
		return Applied, ""
	case TypeInvitationCancelled:
		var m PartyInvitationCancelled
		if err := unmarshal(env.Raw, &m); err != nil {
			return Malformed, ""
		}
		id, ok := ParseID(m.InviteID)
		if !ok {
			return Dropped, ""
		}
		if _, live := r.invites[id]; !live {
			return Dropped, "" // unknown or already retired id: no-op
		}
		delete(r.invites, id)
		r.retireInvite(id)
		return Applied, ""
	case TypeShareOffer:
		var m QuestShareOfferMsg
		if err := unmarshal(env.Raw, &m); err != nil {
			return Malformed, ""
		}
		if m.OfferID == "" || m.QuestID == "" || m.From == "" {
			return Dropped, ""
		}
		r.offers[m.OfferID] = m
		return Applied, ""
	case TypeShareOfferCancelled:
		var m QuestShareOfferCancelledMsg
		if err := unmarshal(env.Raw, &m); err != nil {
			return Malformed, ""
		}
		if _, live := r.offers[m.OfferID]; !live {
			return Dropped, ""
		}
		delete(r.offers, m.OfferID)
		return Applied, ""
	case TypeSnapshot:
		var m PartySnapshot
		if err := unmarshal(env.Raw, &m); err != nil {
			return Malformed, ""
		}
		return r.applySnapshot(m), m.PartyID
	default:
		return Dropped, "" // forward compatible: unknown types are skipped
	}
}

func (r *Receiver) applyRoster(m PartyRoster) Outcome {
	rev, ok := ParseID(m.Revision)
	if !ok || m.PartyID == "" {
		return Dropped
	}
	v := r.parties[m.PartyID]
	if v == nil {
		if len(m.Members) == 0 {
			return Dropped // nothing to clear (and a baseline is never empty)
		}
		// Baseline: the first roster for this party fixes the revision
		// (a fresh receiver cannot distinguish "first" from "late").
		r.track(m.PartyID)
		r.parties[m.PartyID] = &partyView{
			revision: rev, leader: m.Leader, members: append([]RosterMember(nil), m.Members...),
		}
		return Applied
	}
	if v.left {
		// A tombstone: only a snapshot may bring the party back — and a
		// snapshot for a disbanded id never does (party ids are never
		// reused; a rebuilt party has a NEW id).
		return Dropped
	}
	if len(m.Members) == 0 {
		// The authoritative clear for a leaver/kicked member: applies at
		// ANY revision (including the revision-0 clear message), because
		// "you have no party" is terminal for this receiver, not a
		// versioned update (M6-2C-NIGHT-02 H2).
		v.left = true
		v.members = nil
		v.leader = ""
		delete(r.pendingResync, m.PartyID)
		return Applied
	}
	switch {
	case rev < v.revision:
		return Dropped // old or reordered roster
	case rev == v.revision:
		// idempotent echo of the change an event already applied
		v.leader = m.Leader
		v.members = append([]RosterMember(nil), m.Members...)
		return Applied
	case rev == v.revision+1:
		v.revision = rev
		v.leader = m.Leader
		v.members = append([]RosterMember(nil), m.Members...)
		return Applied
	default: // rev > v.revision+1: a version jump — do not guess, resync
		r.pendingResync[m.PartyID] = true
		return Resync
	}
}

func (r *Receiver) applyEvent(partyID, revision, key string) Outcome {
	rev, ok := ParseID(revision)
	if !ok || partyID == "" {
		return Dropped
	}
	full := partyID + "|" + revision + "|" + key
	if r.eventKeys[full] {
		return Dropped // redelivered event: never double-notify
	}
	v := r.parties[partyID]
	if v == nil || v.left {
		// No live roster: either we missed it (resync) or the party is
		// gone (tombstone — a late event is simply stale).
		if v == nil {
			r.pendingResync[partyID] = true
			return Resync
		}
		return Dropped
	}
	switch {
	case rev < v.revision:
		return Dropped // stale: the roster already moved past it
	case rev == v.revision:
		// Either a redelivery (key seen → dropped below) or a SIBLING
		// event of the change this revision already names (a join emits
		// cancellations plus member_joined with ONE revision): both must
		// be distinguishable by the composite key alone — the revision
		// never dedups different events.
	case rev == v.revision+1:
		v.revision = rev
	default: // rev > v.revision+1: a version jump — do not guess, resync
		r.pendingResync[partyID] = true
		return Resync
	}
	r.rememberEvent(full)
	if key == "disbanded" {
		v.left = true
		v.members = nil
		v.leader = ""
		// no resync can ever revive this id (party ids are never
		// reused): drop any outstanding request for it
		delete(r.pendingResync, partyID)
	}
	return Applied
}

func (r *Receiver) applyStatus(m PartyStatus) Outcome {
	seq, ok := ParseID(m.Seq)
	if !ok || m.PartyID == "" {
		return Dropped
	}
	v := r.parties[m.PartyID]
	if v == nil {
		r.pendingResync[m.PartyID] = true
		return Resync // status before the roster: pull the snapshot
	}
	if v.left {
		return Dropped // a tombstone party has no live status
	}
	if seq <= v.statusSeq {
		return Dropped // old or duplicated frame (latest wins)
	}
	v.statusSeq = seq
	// Only members the CURRENT roster knows may appear: a frame that
	// still carries a departed character must not re-introduce them
	// (M6-2C-NIGHT-02 H5). The frame itself still advances the seq —
	// newer data for the remaining members wins.
	known := make(map[string]bool, len(v.members))
	for _, mem := range v.members {
		known[mem.Ref] = true
	}
	filtered := make([]StatusMember, 0, len(m.Members))
	for _, sm := range m.Members {
		if known[sm.Ref] {
			filtered = append(filtered, sm)
		}
	}
	v.status = filtered
	return Applied
}

func (r *Receiver) applySnapshot(m PartySnapshot) Outcome {
	rev, ok := ParseID(m.Revision)
	if !ok {
		return Dropped
	}
	if m.PartyID == NoPartyID {
		// The explicit partyless snapshot: drop every live party view
		// (an old roster must not survive), take the invitations as the
		// server's authoritative list and clear every resync request.
		for id, v := range r.parties {
			v.left = true
			v.members = nil
			v.leader = ""
			_ = id
		}
		r.pendingResync = map[string]bool{}
		r.replaceInvites(m.Invites)
		return Applied
	}
	v := r.parties[m.PartyID]
	if v != nil && v.left {
		// A disbanded/left party id is never reused: a late snapshot for
		// it can only be stale (M6-2C-NIGHT-02 H4).
		return Dropped
	}
	if v != nil && rev < v.revision {
		return Dropped // a snapshot older than what we hold
	}
	r.track(m.PartyID)
	nn := &partyView{
		revision: rev, leader: m.Leader,
		members: append([]RosterMember(nil), m.Members...),
	}
	// status: the snapshot wins only if its frame is not older
	statusSeq, _ := ParseID(m.StatusSeq)
	if v == nil || statusSeq >= v.statusSeq {
		nn.statusSeq = statusSeq
		nn.status = append([]StatusMember(nil), m.Status...)
	} else {
		nn.statusSeq = v.statusSeq
		nn.status = v.status
	}
	r.parties[m.PartyID] = nn
	delete(r.pendingResync, m.PartyID)

	// the snapshot's invitations are the server's view of what this
	// receiver holds: authoritative replace; everything it dropped is
	// retired so a delayed create cannot resurrect it (H3)
	r.replaceInvites(m.Invites)
	return Applied
}

// replaceInvites adopts the server's list as authoritative and retires
// every invitation that was live locally but absent from it.
func (r *Receiver) replaceInvites(list []PartyInvitation) {
	keep := make(map[uint64]bool, len(list))
	for _, inv := range list {
		if id, ok := ParseID(inv.InviteID); ok && !r.retired[id] {
			keep[id] = true
		}
	}
	for id := range r.invites {
		if !keep[id] {
			r.retireInvite(id)
		}
	}
	r.invites = map[uint64]PartyInvitation{}
	for _, inv := range list {
		if id, ok := ParseID(inv.InviteID); ok && !r.retired[id] {
			r.invites[id] = inv
		}
	}
}

// retireInvite marks an invitation id as dead forever (bounded FIFO).
func (r *Receiver) retireInvite(id uint64) {
	if r.retired[id] {
		return
	}
	r.retired[id] = true
	r.retiredOrder = append(r.retiredOrder, id)
	for len(r.retiredOrder) > eventDedupCap {
		delete(r.retired, r.retiredOrder[0])
		r.retiredOrder = r.retiredOrder[1:]
	}
}

// Roster returns the receiver's mirror of one party.
func (r *Receiver) Roster(partyID string) (PartyRoster, bool) {
	v := r.parties[partyID]
	if v == nil || v.left {
		return PartyRoster{}, false
	}
	return PartyRoster{
		Type: TypeRoster, PartyID: partyID, Revision: U64(v.revision),
		Leader: v.leader, Members: append([]RosterMember(nil), v.members...),
	}, true
}

// Status returns the freshest accepted status frame of one party.
func (r *Receiver) Status(partyID string) ([]StatusMember, uint64, bool) {
	v := r.parties[partyID]
	if v == nil || v.left {
		return nil, 0, false
	}
	return append([]StatusMember(nil), v.status...), v.statusSeq, true
}

// Invites returns the pending invitations the receiver holds.
func (r *Receiver) Invites() []PartyInvitation {
	out := make([]PartyInvitation, 0, len(r.invites))
	for _, inv := range r.invites {
		out = append(out, inv)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].InviteID < out[j].InviteID })
	return out
}

// Offers returns the live share offers (sorted by id).
func (r *Receiver) Offers() []QuestShareOfferMsg {
	out := make([]QuestShareOfferMsg, 0, len(r.offers))
	for _, o := range r.offers {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OfferID < out[j].OfferID })
	return out
}

// ResyncPending lists the parties whose snapshot the client should pull
// (sorted, deterministic).
func (r *Receiver) ResyncPending() []string {
	out := make([]string, 0, len(r.pendingResync))
	for id := range r.pendingResync {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// track registers a party id for bounded tombstone eviction.
func (r *Receiver) track(partyID string) {
	if _, ok := r.parties[partyID]; ok {
		return
	}
	r.order = append(r.order, partyID)
	for len(r.order) > tombstoneCap {
		// evict the oldest entry (a live party would be re-baselined by
		// its next roster; tombstones are what normally accumulate)
		oldest := r.order[0]
		r.order = r.order[1:]
		delete(r.parties, oldest)
		delete(r.pendingResync, oldest)
	}
}

func (r *Receiver) rememberEvent(key string) {
	if r.eventKeys[key] {
		return
	}
	r.eventKeys[key] = true
	r.eventOrder = append(r.eventOrder, key)
	for len(r.eventOrder) > eventDedupCap {
		delete(r.eventKeys, r.eventOrder[0])
		r.eventOrder = r.eventOrder[1:]
	}
}
