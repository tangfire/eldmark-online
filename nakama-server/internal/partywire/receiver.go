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
}

// NewReceiver builds an empty receiver.
func NewReceiver() *Receiver {
	return &Receiver{
		parties:       map[string]*partyView{},
		invites:       map[uint64]PartyInvitation{},
		pendingResync: map[string]bool{},
		eventKeys:     map[string]bool{},
	}
}

// Apply feeds one wire payload into the state machine. partyID (the
// second result) names the party a Resync applies to ("" when none).
func (r *Receiver) Apply(data []byte) (Outcome, string) {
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
		// Baseline: the first roster for this party fixes the revision
		// (a fresh receiver cannot distinguish "first" from "late").
		r.track(m.PartyID)
		r.parties[m.PartyID] = &partyView{
			revision: rev, leader: m.Leader, members: append([]RosterMember(nil), m.Members...),
		}
		return Applied
	}
	if v.left {
		// A tombstone: only a snapshot may bring the party back.
		return Dropped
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
	v.status = append([]StatusMember(nil), m.Members...)
	return Applied
}

func (r *Receiver) applySnapshot(m PartySnapshot) Outcome {
	rev, ok := ParseID(m.Revision)
	if !ok || m.PartyID == "" {
		return Dropped
	}
	v := r.parties[m.PartyID]
	if v != nil && !v.left && rev < v.revision {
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
	// receiver holds: authoritative replace
	if m.Invites != nil {
		r.invites = map[uint64]PartyInvitation{}
		for _, inv := range m.Invites {
			if id, ok := ParseID(inv.InviteID); ok {
				r.invites[id] = inv
			}
		}
	}
	return Applied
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
