package main

// M6-2B — the chat control plane on Nakama: the zone presence table
// (in-world facts, CHAT_MIGRATION §5.1), the chat_bind contract (§4.2)
// and the stream helpers that carry deliveries (§3: nk.StreamSend with an
// EXPLICIT presence list — an empty list would broadcast to the whole
// stream, which this package never does: chatStreamSend rejects it).
//
// The chat stream is one Nakama channel-mode stream; every bound socket
// joins it with its char_ref as the presence STATUS, so:
//   - the stream membership IS the online directory (disconnect cleanup
//     is the tracker's), and a re-bind kicks the same character's older
//     session so stale connections can never receive;
//   - delivery targets are resolved by scanning statuses (≤64 entries,
//     no database round-trip per recipient).

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// RPC ids (registered in main.go).
const (
	rpcIdChatPresence = "chat_presence"
	rpcIdChatBind     = "chat_bind"
	rpcIdChatProbe    = "chat_probe"
	rpcIdChatSend     = "chat_send"
)

const (
	// chatStreamMode is Nakama's chat-channel stream mode ('2' per the
	// StreamUserJoin docs; modes0/1 are not chat). PROVEN by the
	// minimal integration probe (scripts/m6_chat_e2e.sh phase0).
	chatStreamMode uint8 = 2
	// The single chat stream's key. subject/subcontext must be UUIDs or
	// empty (Nakama validates with uuid.FromString) — the label is
	// free-form and carries "eldmark" so the client's topic filter
	// (room_name contains the prefix) matches whatever join shape the
	// server builds ("::eldmark").
	chatStreamSubject    = ""
	chatStreamSubcontext = ""
	chatStreamLabel      = "eldmark"
	// chatPresenceTTL: a character's in-world record expires without a
	// roster renewal (zone dead / network split); roster cadence is the
	// heartbeat's2 s, so15 s is7 missed beats of slack.
	chatPresenceTTL  = 15 * time.Second
	chatPresenceTick = 5 * time.Second
	// chatBindClockSkew mirrors the control-plane ±60 s window.
	chatBindClockSkew = 60 * time.Second
)

// errChatNoRecipients is returned instead of calling StreamSend with an
// empty presence list (the framework would broadcast — M6-2B §1.5).
var errChatNoRecipients = errChatError("chat: empty recipient set (refusing to broadcast)")

type errChatError string

func (e errChatError) Error() string { return string(e) }

// hmacEqual / strconvFormatInt: small shared primitives (hmacBase64
// already lives in quest.go; both mirror go-zone-server/internal/control).
func hmacEqual(a, b string) bool {
	return hmac.Equal([]byte(a), []byte(b))
}

func strconvFormatInt(v int64) string { return strconv.FormatInt(v, 10) }

// --- zone presence table (in-memory) ------------------------------------------

// chatPresenceRecord is one character's confirmed in-world state.
type chatPresenceRecord struct {
	ZoneID    string
	QueryAddr string
	Renewed   time.Time // last roster that carried the character
	UpdatedAt int64     // the reporter's timestamp (stale-report ordering)
}

// chatZoneInst is one zone's CONFIRMED instance state: the greatest
// instance generation seen (a restarted process has a greater one, an
// old zombie a smaller one) and the last applied roster sequence within
// it. Reports are rejected as a WHOLE before any record is touched.
type chatZoneInst struct {
	gen uint64
	seq uint64
}

// chatCharAuthEntry is the control plane's authorization for a
// character: the zone join_zone issued the character's latest ticket to
// (the intent). The formal takeover happens when THAT zone's roster
// first claims the character — a ticket alone never moves routing
// (签票 ≠ 已入区), but it does reserve the claim against stale reports
// from the previous zone.
type chatCharAuthEntry struct {
	zone string
	at   time.Time
}

var (
	chatPresenceMu sync.RWMutex
	chatPresence   = map[string]*chatPresenceRecord{}
	chatZoneInsts  = map[string]chatZoneInst{}
	chatCharAuth   = map[string]chatCharAuthEntry{}
)

// markChatCharAuth records the zone a character was issued to
// (join_zone — the switch intent). Called outside the tick path.
func markChatCharAuth(charRef, zoneID string) {
	if charRef == "" || zoneID == "" {
		return
	}
	chatPresenceMu.Lock()
	chatCharAuth[charRef] = chatCharAuthEntry{zone: zoneID, at: time.Now()}
	chatPresenceMu.Unlock()
}

// upsertChatPresence applies one zone's full roster under the M6-2B.1
// §2.2 ordering rules. Returns false when the WHOLE report was rejected
// (old instance, duplicate or out-of-order sequence) — a stale report
// then neither adds, deletes nor renews anything.
//
//   - instance gate: gen < confirmed → reject (old process); gen ==
//     confirmed && seq <= applied → reject (duplicate/reordered/late —
//     including stale EMPTY rosters); a greater gen opens a fresh
//     sequence space (process restart).
//   - ownership: the current owner renews its own characters; a claim
//     on an absent record is free unless a pending join_zone reserves
//     it for another zone; taking a LIVE record from another zone
//     requires that zone to be the authorized one (the formal
//     takeover) — the previous zone's late report can never steal back.
//   - deletions only remove the reporter's own records, only from an
//     accepted report.
func upsertChatPresence(zoneID, queryAddr string, refs []string, ts int64, gen, seq uint64) bool {
	now := time.Now()
	// Departures and arrivals are notified AFTER chatPresenceMu is
	// released: this notify defer is registered FIRST, so LIFO runs the
	// unlock defer before it. The hooks re-read the LIVE table, so a
	// re-entry, a zone switch or a rollback between collection and
	// delivery is checked against reality, never applied blind
	// (M6-2C-03 §2.2 — full-roster removal now drives the same
	// lifecycle as a TTL expiry).
	var departed, arrived []string
	var expiryHook, arrivalHook func([]string)
	defer func() {
		if expiryHook != nil && len(departed) > 0 {
			expiryHook(departed)
		}
		if arrivalHook != nil && len(arrived) > 0 {
			arrivalHook(arrived)
		}
	}()
	chatPresenceMu.Lock()
	defer chatPresenceMu.Unlock()
	expiryHook = chatPresenceExpiredHook
	arrivalHook = chatPresenceArrivalHook

	inst := chatZoneInsts[zoneID]
	if gen < inst.gen {
		return false // old instance: its late reports are stale
	}
	if gen == inst.gen && seq <= inst.seq {
		return false // duplicate / out-of-order / replayed (empty included)
	}
	if gen > inst.gen {
		inst = chatZoneInst{gen: gen, seq: 0} // new instance, fresh sequence space
	}
	inst.seq = seq
	chatZoneInsts[zoneID] = inst

	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if ref == "" {
			continue
		}
		seen[ref] = true
		rec := chatPresence[ref]
		switch {
		case rec == nil:
			// First claim — a pending join_zone for ANOTHER zone
			// reserves the character (the previous zone's stale roster
			// must not re-seed an expired record mid-switch).
			if a, ok := chatCharAuth[ref]; ok && a.zone != zoneID {
				continue
			}
			chatPresence[ref] = &chatPresenceRecord{
				ZoneID: zoneID, QueryAddr: queryAddr,
				Renewed: now, UpdatedAt: ts,
			}
			chatCharAuth[ref] = chatCharAuthEntry{zone: zoneID, at: now}
			arrived = append(arrived, ref) // a true arrival from absence
		case rec.ZoneID == zoneID:
			rec.QueryAddr = queryAddr
			rec.Renewed = now
			rec.UpdatedAt = ts
		default:
			// Live record owned by another zone: only the authorized
			// zone (join_zone intent) may take it over.
			if a, ok := chatCharAuth[ref]; !ok || a.zone != zoneID {
				continue
			}
			chatPresence[ref] = &chatPresenceRecord{
				ZoneID: zoneID, QueryAddr: queryAddr,
				Renewed: now, UpdatedAt: ts,
			}
		}
	}
	for ref, rec := range chatPresence {
		if rec.ZoneID == zoneID && !seen[ref] {
			delete(chatPresence, ref)
			departed = append(departed, ref)
		}
	}
	return true
}

// chatZoneGen returns the greatest instance generation the presence
// directory has confirmed for the zone (0 = never reported). The status
// pipeline compares samples against it, so a restarted zone's late data
// can never pose as the live instance — the directory, not the status
// table, is the instance authority (M6-2C-05 finding5).
func chatZoneGen(zoneID string) uint64 {
	chatPresenceMu.RLock()
	defer chatPresenceMu.RUnlock()
	return chatZoneInsts[zoneID].gen
}

// chatPresenceOf returns the FRESH in-world record for a character
// (nil when absent or expired) — the bind/send admission check.
func chatPresenceOf(ref string) *chatPresenceRecord {
	chatPresenceMu.RLock()
	defer chatPresenceMu.RUnlock()
	rec := chatPresence[ref]
	if rec == nil || time.Since(rec.Renewed) > chatPresenceTTL {
		return nil
	}
	return rec
}

// chatPresenceExpiredHook is notified with the refs whose presence record
// just expired (their zone session is gone). It is invoked OUTSIDE
// chatPresenceMu — the callback re-reads presence and drives the party
// core, so coupling the two locks here would risk deadlock and would hold
// the directory lock across the Manager lock (M6-2C-NIGHT-02 J). Set once
// before the sweeper starts; nil = off.
var chatPresenceExpiredHook func(refs []string)

// SetChatPresenceExpiredHook registers the expiry consumer (party wiring).
func SetChatPresenceExpiredHook(fn func(refs []string)) {
	chatPresenceMu.Lock()
	chatPresenceExpiredHook = fn
	chatPresenceMu.Unlock()
}

// chatPresenceArrivalHook is notified with the refs a full roster
// (re-)INTRODUCED — a true arrival from absence (first claim), not a
// renewal and not a cross-zone takeover (presence was continuous
// there). Invoked OUTSIDE chatPresenceMu like the expiry hook; the
// consumer re-reads the live table before acting. nil = off.
var chatPresenceArrivalHook func(refs []string)

// SetChatPresenceArrivalHook registers the arrival consumer (party
// wiring: a seat offlined by a presence gap comes back without waiting
// for a chat_bind — M6-2C-03 §2.2).
func SetChatPresenceArrivalHook(fn func(refs []string)) {
	chatPresenceMu.Lock()
	chatPresenceArrivalHook = fn
	chatPresenceMu.Unlock()
}

// startChatPresenceSweeper drops expired records until ctx ends.
func startChatPresenceSweeper(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(chatPresenceTick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				chatPresenceMu.Lock()
				var expired []string
				for ref, rec := range chatPresence {
					if time.Since(rec.Renewed) > chatPresenceTTL {
						delete(chatPresence, ref)
						expired = append(expired, ref)
					}
				}
				// An authorization with no live record and no recent
				// join is a leftover (the character left long ago):
				// drop it so the map stays bounded.
				for ref, a := range chatCharAuth {
					if _, live := chatPresence[ref]; !live && time.Since(a.at) > chatPresenceTTL {
						delete(chatCharAuth, ref)
					}
				}
				hook := chatPresenceExpiredHook
				chatPresenceMu.Unlock()
				// delivered AFTER the lock is released (see above)
				if hook != nil && len(expired) > 0 {
					hook(expired)
				}
			}
		}
	}()
}

// --- stream helpers -------------------------------------------------------------

// chatStreamIO is the slice of NakamaModule the chat layer needs (the
// unit tests fake exactly this).
type chatStreamIO interface {
	StreamUserList(mode uint8, subject, subcontext, label string, includeHidden, includeNotHidden bool) ([]runtime.Presence, error)
	StreamUserJoin(mode uint8, subject, subcontext, label, userID, sessionID string, hidden, persistence bool, status string) (bool, error)
	StreamUserUpdate(mode uint8, subject, subcontext, label, userID, sessionID string, hidden, persistence bool, status string) error
	StreamUserKick(mode uint8, subject, subcontext, label string, presence runtime.Presence) error
	StreamSend(mode uint8, subject, subcontext, label, data string, presences []runtime.Presence, reliable bool) error
}

// chatStreamSend delivers to an EXPLICIT list; an empty list is an error,
// never a broadcast (M6-2B §1.5 / CHAT_MIGRATION §3).
func chatStreamSend(nk chatStreamIO, data string, presences []runtime.Presence) error {
	if len(presences) == 0 {
		return errChatNoRecipients
	}
	return nk.StreamSend(chatStreamMode, chatStreamSubject, chatStreamSubcontext,
		chatStreamLabel, data, presences, true)
}

// chatBindings lists the stream's bound sessions (status = char_ref).
func chatBindings(nk chatStreamIO) ([]runtime.Presence, error) {
	return nk.StreamUserList(chatStreamMode, chatStreamSubject,
		chatStreamSubcontext, chatStreamLabel, false, true)
}

// chatBindingFor resolves ONE character's current bound session (nil
// when the character has no live chat connection).
func chatBindingFor(nk chatStreamIO, charRef string) (runtime.Presence, error) {
	all, err := chatBindings(nk)
	if err != nil {
		return nil, err
	}
	for _, p := range all {
		if p.GetStatus() == charRef {
			return p, nil
		}
	}
	return nil, nil
}

// chatBindingIndex is ONE snapshot of the chat stream's bindings keyed
// by char_ref (first occurrence wins — the chatBindingFor semantics).
// rpcChatSend fetches it ONCE per send after the slow zone query: the
// sender's re-check and every recipient resolve from the same list
// instead of one full StreamUserList per recipient (M6-2B.1 §2.3).
type chatBindingIndex map[string]runtime.Presence

func newChatBindingIndex(nk chatStreamIO) (chatBindingIndex, error) {
	all, err := chatBindings(nk)
	if err != nil {
		return nil, err
	}
	idx := make(chatBindingIndex, len(all))
	for _, p := range all {
		if _, ok := idx[p.GetStatus()]; !ok {
			idx[p.GetStatus()] = p
		}
	}
	return idx, nil
}

// forChar returns the character's bound session (nil when unbound).
func (idx chatBindingIndex) forChar(charRef string) runtime.Presence {
	return idx[charRef]
}

// chatBindSession joins the stream for this socket and kicks any OLDER
// session bound to the same character (relogin/reconnect must never
// leave a stale subscriber behind — M6-2B §0.2).
func chatBindSession(nk chatStreamIO, userID, sessionID, charRef string) error {
	all, err := chatBindings(nk)
	if err != nil {
		return err
	}
	for _, p := range all {
		if p.GetStatus() == charRef && p.GetSessionId() != sessionID {
			if err := nk.StreamUserKick(chatStreamMode, chatStreamSubject,
				chatStreamSubcontext, chatStreamLabel, p); err != nil {
				return err
			}
		}
	}
	if _, err = nk.StreamUserJoin(chatStreamMode, chatStreamSubject,
		chatStreamSubcontext, chatStreamLabel, userID, sessionID,
		false, false, charRef); err != nil {
		return err
	}
	// The client usually join_chat'd FIRST (its own subscription has an
	// empty status), and the tracker's Track NEVER updates an existing
	// presence's meta — so the join above can be a no-op for status.
	// StreamUserUpdate DOES update: the charref must be (re)applied here
	// or cross-session lookups (whisper by CharRef) can never resolve.
	return nk.StreamUserUpdate(chatStreamMode, chatStreamSubject,
		chatStreamSubcontext, chatStreamLabel, userID, sessionID,
		false, false, charRef)
}

// --- RPC payloads ---------------------------------------------------------------

// chatPresencePayload mirrors control.Presence (zone → Nakama); the
// canonical HMAC is pinned by golden vectors in BOTH repos. Gen is the
// zone process instance, Seq the monotonic roster sequence within it —
// the report ordering M6-2B.1 §2.2 needs (ts alone cannot order two
// switches inside the same second).
type chatPresencePayload struct {
	ZoneID    string   `json:"zone_id"`
	QueryAddr string   `json:"query_addr"`
	CharRefs  []string `json:"char_refs"`
	TS        int64    `json:"ts"`
	Gen       uint64   `json:"gen"`
	Seq       uint64   `json:"seq"`
	Sig       string   `json:"sig"`
}

// VerifyChatPresence mirrors control.VerifyPresence (constant-time HMAC
// over the shared canonical). The ±60 s window is checked by the caller.
func VerifyChatPresence(p *chatPresencePayload, key []byte) bool {
	want := SignChatPresence(p.ZoneID, p.QueryAddr, p.CharRefs, p.TS, p.Gen, p.Seq, key)
	return hmacEqual(want, p.Sig)
}

// SignChatPresence is the zone-side SignPresence twin — SAME canonical,
// golden-pinned against go-zone-server/internal/control/presence.go.
func SignChatPresence(zoneID, queryAddr string, refs []string, ts int64, gen, seq uint64, key []byte) string {
	sorted := append([]string(nil), refs...)
	sort.Strings(sorted)
	input := "chatpresence|" + zoneID + "|" + queryAddr + "|" +
		strconvFormatInt(ts) + "|" + strconv.FormatUint(gen, 10) + "|" +
		strconv.FormatUint(seq, 10) + "|" + strings.Join(sorted, ",")
	return hmacBase64(input, key)
}

// SignChatPeersQuery signs the /chat_peers call (Nakama → zone) — the
// zone-side twin is control.SignChatPeers, golden-pinned (the channel is
// part of the signed intent).
func SignChatPeersQuery(senderRef string, channel int, ts int64, key []byte) string {
	return hmacBase64("chatpeers|"+senderRef+"|"+strconv.Itoa(channel)+"|"+
		strconvFormatInt(ts), key)
}

// --- RPCs -----------------------------------------------------------------------

// rpcChatPresence ingests a zone roster (server-to-server, HMAC).
func rpcChatPresence(key []byte) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		var p chatPresencePayload
		if payload != "" {
			if err := json.Unmarshal([]byte(payload), &p); err != nil {
				return "", errUnmarshal
			}
		}
		if p.TS < time.Now().Unix()-int64(chatBindClockSkew.Seconds()) ||
			p.TS > time.Now().Unix()+int64(chatBindClockSkew.Seconds()) {
			return "", runtime.NewError("chat_presence: stale timestamp", 16)
		}
		if !VerifyChatPresence(&p, key) {
			logger.Error("chat_presence rejected: bad signature zone=%s", p.ZoneID)
			return "", runtime.NewError("chat_presence: bad signature", 16)
		}
		if !upsertChatPresence(p.ZoneID, p.QueryAddr, p.CharRefs, p.TS, p.Gen, p.Seq) {
			// Not an error: the report was stale (old instance or an
			// out-of-order sequence). Rejected as a WHOLE — nothing
			// added, deleted or renewed.
			logger.Debug("chat_presence stale zone=%s gen=%d seq=%d",
				p.ZoneID, p.Gen, p.Seq)
			return `{"ok":true,"applied":false}`, nil
		}
		logger.Debug("chat_presence ok zone=%s chars=%d gen=%d seq=%d",
			p.ZoneID, len(p.CharRefs), p.Gen, p.Seq)
		return `{"ok":true}`, nil
	}
}

// rpcChatBind validates the caller's character against the confirmed
// in-world presence (zone must match the bind payload — a mid-switch
// bind is refused until the new zone's roster lands) and binds this
// SOCKET session into the chat stream. The account comes from the
// session context; the socket session id from the same context (the
// minimal integration probe pins exactly what Nakama provides here).
func rpcChatBind(io socialIO, stream chatStreamIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		uid, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		sessionID, _ := ctx.Value(runtime.RUNTIME_CTX_SESSION_ID).(string)
		if sessionID == "" {
			// Not invoked from a realtime socket (or the context key is
			// absent): binding is a socket-only operation.
			return "", runtime.NewError("chat_bind requires a realtime socket session", 3)
		}
		req := struct {
			CharRef string `json:"char_ref"`
			ZoneID  string `json:"zone_id"`
		}{}
		if payload != "" {
			if err := json.Unmarshal([]byte(payload), &req); err != nil {
				return "", errUnmarshal
			}
		}
		st, err := resolveOwnRef(ctx, io, uid, req.CharRef)
		if err != nil {
			return "", mapSocialErr(err)
		}
		rec := chatPresenceOf(st.CharRef)
		if rec == nil {
			return "", runtime.NewError("chat_bind: character is not in the world", 9)
		}
		if req.ZoneID != "" && rec.ZoneID != req.ZoneID {
			// Zone switch not confirmed by the new zone's roster yet.
			return "", runtime.NewError("chat_bind: zone not confirmed (switch in progress)", 9)
		}
		if err := chatBindSession(stream, uid, sessionID, st.CharRef); err != nil {
			logger.Error("chat_bind stream: %v", err)
			return "", runtime.NewError("chat_bind: binding failed, retry", 13)
		}
		// Every successful bind is a session↔character activation: the
		// party session registry advances the generation here, so any
		// earlier connection's party Actor becomes stale (M6-2C-NIGHT-02
		// J/K — the takeover's single choke point).
		gen := bindPartySession(uid, st.CharRef, sessionID)
		// ... and the reconnect half of the lifecycle: a seat offlined
		// by a presence gap is restored by this same activation (nil
		// while ELDMARK_PARTY_RPC=off — no parties exist then either).
		if partyReconnectHook != nil {
			partyReconnectHook(uid, st.CharRef, sessionID, gen)
		}
		out, _ := json.Marshal(map[string]any{"ok": true, "zone": rec.ZoneID})
		return string(out), nil
	}
}

// rpcChatProbe is the minimal integration aid (M6-2B §1.5): it echoes
// exactly which identity keys the RPC context carries, so the socket
// context contract is proven empirically before the business binds to
// it. With {"echo":true} it additionally joins the caller into the chat
// stream (status "probe:<uid>" — never a real charref) and delivers a
// system line TO THAT SESSION: the full ctx → join → directed
// StreamSend → client-receive loop, proven before chat_bind depends on
// it. It reveals nothing the caller does not already own.
func rpcChatProbe(stream chatStreamIO) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		uid, _ := ctx.Value(runtime.RUNTIME_CTX_USER_ID).(string)
		sid, _ := ctx.Value(runtime.RUNTIME_CTX_SESSION_ID).(string)
		out := map[string]any{
			"has_user":    uid != "",
			"has_session": sid != "",
			"session_id":  sid,
		}
		req := struct {
			Echo bool `json:"echo"`
		}{}
		if payload != "" {
			_ = json.Unmarshal([]byte(payload), &req)
		}
		if req.Echo && uid != "" && sid != "" {
			status := "probe:" + uid
			if err := chatBindSession(stream, uid, sid, status); err != nil {
				out["echo_error"] = "join failed: " + err.Error()
			} else {
				presence, err := chatBindingForStatus(stream, status, sid)
				if err != nil || presence == nil {
					// Diagnostic: what the stream actually holds (the
					// probe report shows it; harmless meta, no message
					// content ever passes through here).
					all, listErr := chatBindings(stream)
					seen := []string{}
					if listErr == nil {
						for _, p := range all {
							seen = append(seen, p.GetStatus()+"/"+p.GetSessionId())
						}
					}
					out["echo_error"] = fmt.Sprintf("presence not found (want %s/%s): %v %v",
						status, sid, err, seen)
				} else {
					deliver := map[string]any{
						"message_id": nextChatMessageID(),
						"channel":    7, // system (S→C only, ChatChannel.Id.SYSTEM)
						"sender":     map[string]any{"char_ref": "", "name": "servidor", "realm": 0},
						"text":       "chat probe ok",
						"ts":         time.Now().UnixMilli(),
					}
					data, _ := json.Marshal(deliver)
					if err := chatStreamSend(stream, string(data), []runtime.Presence{presence}); err != nil {
						out["echo_error"] = "send failed: " + err.Error()
					} else {
						out["echoed"] = true
					}
				}
			}
		}
		raw, _ := json.Marshal(out)
		return string(raw), nil
	}
}

// chatBindingForStatus finds the presence with a specific status AND
// session (the probe's own, so a stale same-status session is skipped).
func chatBindingForStatus(nk chatStreamIO, status, sessionID string) (runtime.Presence, error) {
	all, err := chatBindings(nk)
	if err != nil {
		return nil, err
	}
	for _, p := range all {
		if p.GetStatus() == status && p.GetSessionId() == sessionID {
			return p, nil
		}
	}
	return nil, nil
}
