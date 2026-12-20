// Package partywire is the party sync protocol (M6-2C.1d): the
// application-layer JSON messages the Nakama realtime stream will carry
// in M6-2C.2, plus the reference receiver and the2 Hz status scheduler.
//
// Design notes (architecture/PARTY_MIGRATION §11):
//   - Keys are CharRef / PartyID / InviteID — never a net id. The old
//     binary PARTY_ROSTER/PARTY_STATUS of net_messages.gd keyed members
//     by zone-local net_id, which cannot survive a cross-zone party; the
//     Go receiver therefore never sees a net id and cannot misattribute
//     "the same net id in another zone".
//   - Identifiers, revisions and sequence numbers are JSON STRINGS:
//     party_id, invite_id, revision and seq are uint64 and must not pass
//     through a JSON float (precision loss above2^53).
//   - Every roster-changing message carries the party's monotonic
//     revision; the receiver applies strictly contiguous revisions and
//     asks for a full PartySnapshot on a gap ("version jump"). Status
//     frames carry their own per-party seq (latest-wins stream, gaps
//     tolerated, old frames dropped).
//   - Unknown JSON fields are ignored by encoding/json, so a newer
//     server can add fields without breaking an older receiver; unknown
//     "type" values are ignored the same way.
package partywire

import (
	"encoding/json"
	"strconv"
	"time"
)

// NoPartyID is the sentinel party id of an explicit PARTYLESS snapshot:
// the server tells a member-less receiver "you have no party" with a
// valid message (never a zero-value struct), so the client can drop an
// old roster (M6-2C-NIGHT-02 H2).
const NoPartyID = "0"

// Message type names on the wire.
const (
	TypeInvitation          = "party_invitation"
	TypeInvitationCancelled = "party_invitation_cancelled"
	TypeRoster              = "party_roster"
	TypeMemberJoined        = "party_member_joined"
	TypeMemberLeft          = "party_member_left"
	TypeLeaderChanged       = "party_leader_changed"
	TypeDisbanded           = "party_disbanded"
	TypeStatus              = "party_status"
	TypeSnapshot            = "party_snapshot"
)

// Status bit flags of a member frame (mirrors the original
// STATUS_IN_COMBAT / STATUS_PROTECTED / STATUS_DEAD / STATUS_DOWNED).
const (
	StatusInCombat = 1 << iota
	StatusProtected
	StatusDead
	StatusDowned
)

// ValidStatusMask is the set of bits a sender may set.
const ValidStatusMask = StatusInCombat | StatusProtected | StatusDead | StatusDowned

// ID stringifiers: uint64 identifiers travel as JSON strings (no float
// precision loss, no client-side float parsing of ids).
func U64(v uint64) string { return strconv.FormatUint(v, 10) }

// ParseID parses a string identifier; "" or a non-number is invalid.
func ParseID(s string) (uint64, bool) {
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// PartyInvitation is one visible invitation addressed to the receiver
// (hidden invitations never produce this message — the party core only
// emits InviteCreated for visible ones).
type PartyInvitation struct {
	Type string `json:"type"`
	// InviteID is the stable invitation identity the client must echo
	// back on accept/decline (M6-2C1A B): the sender name alone cannot
	// identify which invitation a click belongs to.
	InviteID string `json:"invite_id"`
	From     string `json:"from"`      // CharRef of the inviter
	FromName string `json:"from_name"` // display name, resolved by the server
	TTL      int    `json:"ttl_seconds"`
}

// PartyInvitationCancelled retires an invitation (declined, expired,
// joined, left, kicked, disbanded…). An id the receiver does not know is
// ignored — cancellations are idempotent.
type PartyInvitationCancelled struct {
	Type     string `json:"type"`
	InviteID string `json:"invite_id"`
	Reason   string `json:"reason"` // party.Reason string
}

// RosterMember is one entry of a roster/snapshot.
type RosterMember struct {
	Ref    string `json:"ref"` // CharRef
	Name   string `json:"name"`
	Online bool   `json:"online"`
}

// PartyRoster is the full membership after a change (also sent with an
// empty members list when the receiver left the party).
type PartyRoster struct {
	Type     string         `json:"type"`
	PartyID  string         `json:"party_id"`
	Revision string         `json:"revision"`
	Leader   string         `json:"leader"` // CharRef, "" when disbanded
	Members  []RosterMember `json:"members"`
}

// PartyMemberJoined / PartyMemberLeft are the incremental notices (the
// roster message follows them; both carry the same revision so the
// receiver can order them).
type PartyMemberJoined struct {
	Type        string `json:"type"`
	PartyID     string `json:"party_id"`
	Revision    string `json:"revision"`
	Subject     string `json:"subject"` // CharRef of the joiner
	SubjectName string `json:"subject_name"`
}

// PartyMemberLeft is the counterpart of PartyMemberJoined.
type PartyMemberLeft struct {
	Type     string `json:"type"`
	PartyID  string `json:"party_id"`
	Revision string `json:"revision"`
	Subject  string `json:"subject"`
	Reason   string `json:"reason"`
}

// PartyLeaderChanged carries the new captain.
type PartyLeaderChanged struct {
	Type     string `json:"type"`
	PartyID  string `json:"party_id"`
	Revision string `json:"revision"`
	Leader   string `json:"leader"`
}

// PartyDisbanded ends the party (the receiver's roster becomes empty).
type PartyDisbanded struct {
	Type     string `json:"type"`
	PartyID  string `json:"party_id"`
	Revision string `json:"revision"`
}

// StatusMember is one member's2 Hz state. Positions are plain floats
// (no precision requirement); ids are strings.
type StatusMember struct {
	Ref string `json:"ref"`
	// HealthQ is the quantized health0..255 (0 dead,1..255 alive),
	// the original EntityRecord.quantize_health scale.
	HealthQ int `json:"health_q"`
	// Stamina is the quantized stamina0..255, or NULL when the server
	// has no authoritative value yet — "unknown" is explicit, never a
	// fabricated0 (M6-2C.1d).
	Stamina *int `json:"stamina"`
	// Status is the bitmask of the Status* constants.
	Status int     `json:"status"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Z      float64 `json:"z"`
	// Zone is the zone instance the position belongs to (a cross-zone
	// party mixes instances; the receiver must not assume one).
	Zone string `json:"zone"`
	// Online is the session state (an offline seat keeps its roster
	// entry during the grace period).
	Online bool `json:"online"`
	// Stale marks data the sender could not refresh (offline, zone
	// switching): the client must not present it as a live position.
	Stale bool `json:"stale"`
}

// PartyStatus is one2 Hz frame for ONE party.
type PartyStatus struct {
	Type    string         `json:"type"`
	PartyID string         `json:"party_id"`
	Seq     string         `json:"seq"` // per-party monotonic frame number
	Members []StatusMember `json:"members"`
}

// PartySnapshot is the complete reconnect payload: roster + pending
// invitations + the freshest status frame known to the sender.
type PartySnapshot struct {
	Type      string            `json:"type"`
	PartyID   string            `json:"party_id"`
	Revision  string            `json:"revision"`
	Leader    string            `json:"leader"`
	Members   []RosterMember    `json:"members"`
	Invites   []PartyInvitation `json:"invites"`
	StatusSeq string            `json:"status_seq"` // "" when no status yet
	Status    []StatusMember    `json:"status"`
}

// Quest share offers (M6-2C-NIGHT-02 N — social.md §3.3): a member
// offers an ACTIVE quest to the eligible members of their party; each
// recipient chooses (accept starts at stage0 on THEIR progress) or the
// offer expires. The offer id is the round-trip token (duplicate
// responses are refused server-side).
const (
	TypeShareOffer          = "quest_share_offer"
	TypeShareOfferCancelled = "quest_share_offer_cancelled"
)

// QuestShareOfferMsg is the pushed offer prompt.
type QuestShareOfferMsg struct {
	Type    string `json:"type"`
	OfferID string `json:"offer_id"`
	QuestID string `json:"quest_id"`
	// Title is the quest's display title (empty on older servers — the
	// prompt falls back to the id): a player reads a title, not an id.
	Title    string `json:"title,omitempty"`
	From     string `json:"from"` // CharRef of the offering member
	FromName string `json:"from_name"`
	TTL      int    `json:"ttl_seconds"`
}

// QuestShareOfferCancelledMsg retires an offer (expired or superseded).
type QuestShareOfferCancelledMsg struct {
	Type    string `json:"type"`
	OfferID string `json:"offer_id"`
	Reason  string `json:"reason"` // "expired"
}

// Envelope is what the receiver unmarshals before switching on Type:
// only the type field is read here, everything else stays raw so unknown
// fields survive (forward compatibility).
type Envelope struct {
	Type string          `json:"type"`
	Raw  json.RawMessage `json:"-"`
}

// DecodeEnvelope splits a wire payload into its type and raw body.
func DecodeEnvelope(data []byte) (Envelope, error) {
	var env struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return Envelope{}, err
	}
	return Envelope{Type: env.Type, Raw: append(json.RawMessage(nil), data...)}, nil
}

// Marshal encodes one message for the realtime stream (compact JSON —
// the wire form the bandwidth numbers are measured on).
func Marshal(msg any) ([]byte, error) {
	return json.Marshal(msg)
}

// TTLSeconds converts an absolute deadline to the invitation countdown.
func TTLSeconds(expiresAt, now time.Time) int {
	d := int((expiresAt.Sub(now) + time.Second - 1) / time.Second) // ceil
	if d < 0 {
		return 0
	}
	return d
}

// unmarshal is the receiver's decode helper (kept tiny so every message
// path reports Malformed identically).
func unmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }
