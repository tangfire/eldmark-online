package control

// M6-2B §5.1 — chat presence: the zone pushes its in-world character
// roster (global CharRefs) to Nakama's chat_presence RPC on the SAME
// cadence as the heartbeat (renewal for free) and immediately whenever a
// READY/LEAVE happens (Reporter.Notify from the adapter's hook).
//
// Nakama keeps one record per character: {zone, query_addr, renewed}.
// M6-2B.1 §2.2 — ordering is NOT timestamps (two switches inside the
// same Unix second cannot be ordered by ts):
//   - every report carries the zone's instance generation (process
//     start, monotonic across restarts) and a per-instance monotonic
//     roster sequence; Nakama rejects old-instance, duplicate and
//     out-of-order WHOLE reports before touching any record — stale
//     empty rosters can neither delete nor renew;
//   - cross-zone ownership follows the control plane: join_zone marks
//     the character's authorized zone, only that zone may take a LIVE
//     record over (the formal takeover), and a late report from the
//     previous zone can never steal the record back;
//   - staleness is renewal-based (TTL sweep on the Nakama side), so a
//     dead zone's characters expire on their own.
//
// The HMAC canonical is pinned by golden vectors on BOTH repos
// (heartbeat pattern): control.PresenceSigInput vs the copy in
// nakama-server.

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"time"
)

// Presence is the signed roster payload (one zone → Nakama).
type Presence struct {
	ZoneID    string   `json:"zone_id"`
	QueryAddr string   `json:"query_addr"` // where /chat_peers answers
	CharRefs  []string `json:"char_refs"`
	TS        int64    `json:"ts"`
	// Gen is the zone PROCESS instance (UnixMilli at start — a restarted
	// process has a greater gen, an old zombie a smaller one); Seq is the
	// monotonic roster sequence WITHIN the instance. Together they let
	// Nakama order reports without trusting wall-clock seconds.
	Gen uint64 `json:"gen"`
	Seq uint64 `json:"seq"`
	Sig string `json:"sig"`
}

// PresenceSigInput is the canonical HMAC string. Golden vectors pin this
// byte-for-byte against nakama-server's copy.
func PresenceSigInput(zoneID, queryAddr string, refs []string, ts int64, gen, seq uint64) string {
	sorted := append([]string(nil), refs...)
	sort.Strings(sorted)
	return "chatpresence|" + zoneID + "|" + queryAddr + "|" +
		strconv.FormatInt(ts, 10) + "|" + strconv.FormatUint(gen, 10) + "|" +
		strconv.FormatUint(seq, 10) + "|" + joinCommas(sorted)
}

// ChatPeersSigInput is the canonical string for the /chat_peers QUERY
// (Nakama → zone), also golden-pinned across the two repos. The channel
// (0 say /1 zone) is part of the signed intent so a captured query
// cannot be replayed as a different one.
func ChatPeersSigInput(senderRef string, channel int, ts int64) string {
	return "chatpeers|" + senderRef + "|" + strconv.Itoa(channel) + "|" +
		strconv.FormatInt(ts, 10)
}

// SignPresence HMACs a roster payload with the shared ticket key.
func SignPresence(zoneID, queryAddr string, refs []string, ts int64, gen, seq uint64, key []byte) string {
	return hmacBase64(PresenceSigInput(zoneID, queryAddr, refs, ts, gen, seq), key)
}

// VerifyPresence checks a roster's signature in constant time.
func VerifyPresence(p *Presence, key []byte) bool {
	want := SignPresence(p.ZoneID, p.QueryAddr, p.CharRefs, p.TS, p.Gen, p.Seq, key)
	return hmac.Equal([]byte(want), []byte(p.Sig))
}

// PartystatusSigInput is the canonical string for the /party_status
// QUERY (Nakama → zone, M6-2C-NIGHT-02 M). A distinct intent prefix so
// a captured chat_peers query can never be replayed against this
// endpoint or vice versa.
func PartystatusSigInput(ts int64) string {
	return "partystatus|" + strconv.FormatInt(ts, 10)
}

// SignPartystatus HMACs the status query with the shared ticket key.
func SignPartystatus(ts int64, key []byte) string {
	return hmacBase64(PartystatusSigInput(ts), key)
}

// VerifyPartystatus checks the query signature AND the ±60 s window.
func VerifyPartystatus(ts int64, sig string, key []byte) bool {
	if ts < time.Now().Unix()-60 || ts > time.Now().Unix()+60 {
		return false
	}
	return hmac.Equal([]byte(SignPartystatus(ts, key)), []byte(sig))
}

// InstanceGen is this process's presence/status instance generation
// (stamped once per process — a restart gets a greater one, so an old
// process's late report is rejected wholesale).
func (r *Reporter) InstanceGen() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.presenceGen
}

// SignChatPeers / VerifyChatPeers sign and check the peer QUERY.
func SignChatPeers(senderRef string, channel int, ts int64, key []byte) string {
	return hmacBase64(ChatPeersSigInput(senderRef, channel, ts), key)
}

// VerifyChatPeers checks the query signature AND the ±60 s clock window.
func VerifyChatPeers(senderRef string, channel int, ts int64, sig string, key []byte) bool {
	if ts < time.Now().Unix()-60 || ts > time.Now().Unix()+60 {
		return false
	}
	return hmac.Equal([]byte(SignChatPeers(senderRef, channel, ts, key)), []byte(sig))
}

// hmacBase64 is base64url (RawURLEncoding) — the SAME alphabet the
// zone heartbeat Sign uses and the nakama-server side expects.
func hmacBase64(input string, key []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(input))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func joinCommas(in []string) string {
	if len(in) == 0 {
		return ""
	}
	var buf bytes.Buffer
	buf.WriteString(in[0])
	for _, s := range in[1:] {
		buf.WriteByte(',')
		buf.WriteString(s)
	}
	return buf.String()
}

// --- Reporter extension ---------------------------------------------------------

// ConfigurePresence arms the roster pushes: queryAddr is where Nakama
// calls /chat_peers, roster reads the zone's latest CharRef list (the
// adapter's snapshot — never the world directly). Call before Start.
// The instance generation is stamped here (once per process).
func (r *Reporter) ConfigurePresence(queryAddr string, roster func() []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.presenceAddr = queryAddr
	r.presenceRoster = roster
	if r.presenceGen == 0 {
		r.presenceGen = uint64(time.Now().UnixMilli())
	}
}

// Notify triggers an IMMEDIATE presence push (READY/LEAVE events).
// Non-blocking: a beat already queued is enough (rosters are full-state).
func (r *Reporter) Notify() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// beatPresence posts the current roster (renewal + event propagation).
func (r *Reporter) beatPresence() {
	r.mu.Lock()
	addr := r.presenceAddr
	roster := r.presenceRoster
	r.mu.Unlock()
	if addr == "" || roster == nil {
		return
	}
	refs := roster()
	r.mu.Lock()
	r.presenceSeq++
	seq := r.presenceSeq
	gen := r.presenceGen
	r.mu.Unlock()
	payload := Presence{
		ZoneID:    r.hb.ZoneID,
		QueryAddr: addr,
		CharRefs:  refs,
		TS:        time.Now().Unix(),
		Gen:       gen,
		Seq:       seq,
	}
	payload.Sig = SignPresence(payload.ZoneID, payload.QueryAddr, payload.CharRefs,
		payload.TS, payload.Gen, payload.Seq, r.key)
	inner, err := json.Marshal(payload)
	if err != nil {
		r.log.Error("chat_presence marshal failed", "err", err)
		return
	}
	body, err := json.Marshal(string(inner))
	if err != nil {
		r.log.Error("chat_presence wrap failed", "err", err)
		return
	}
	status, raw, err := r.post("chat_presence", body)
	if err != nil {
		r.log.Debug("chat_presence failed", "err", err)
		return
	}
	if status == http.StatusUnauthorized {
		r.mu.Lock()
		r.token = ""
		r.mu.Unlock()
		if status, raw, err = r.post("chat_presence", body); err != nil || status != http.StatusOK {
			r.log.Debug("chat_presence retry failed", "status", status, "err", err)
			return
		}
	} else if status != http.StatusOK {
		r.log.Debug("chat_presence rejected", "status", status, "body", truncate(raw, 200))
		return
	}
	r.log.Debug("chat_presence ok", "zone", payload.ZoneID, "chars", len(payload.CharRefs))
}
