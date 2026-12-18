package main

// M6-2B §4.3 — chat_send: the ONLY way text leaves this server. The
// client submits {request_id, channel, text, target}; the sender, its
// position facts, the recipient list and the message id are ALL derived
// here from server-side state. The pipeline (CHT_MIGRATION §4.3):
//
//	token/admission → sanitize → request_id dedup → route (whisper by
//	CharRef/name with the unified offline/enemy answer, say/zone via the
//	zone's authoritative /chat_peers) → resolve bound sessions →
//	StreamSend to an explicit list (echo to the sender included).
//
// Rate limiting, repetition and block filtering land with the next
// commit (M6-2B §0.4 groups them as "屏蔽限流和切区恢复").

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// chatChannelIds — the delivered phase-4 set (ChatChannel.Id).
const (
	chatChannelSay     = 0
	chatChannelZone    = 1
	chatChannelWhisper = 2
	chatChannelParty   = 3 // reserved: answers "no está disponible" (§9)
)

// chatSendRequest is the client payload — no sender, position, realm or
// recipient list may come from it (M6-2B §0.2).
type chatSendRequest struct {
	RequestID string `json:"request_id"`
	ActorRef  string `json:"actor_ref"`
	Channel   int    `json:"channel"`
	Text      string `json:"text"`
	Target    string `json:"target"` // whisper: CharRef or typed name
}

// chatDeliver is the pushed message shape (CHAT_MIGRATION §4.4).
type chatDeliver struct {
	MessageID string `json:"message_id"`
	Channel   int    `json:"channel"`
	Sender    struct {
		CharRef string `json:"char_ref"`
		Name    string `json:"name"`
		Realm   int    `json:"realm"`
	} `json:"sender"`
	Target *struct {
		CharRef string `json:"char_ref"`
		Name    string `json:"name"`
	} `json:"target,omitempty"`
	Text string `json:"text"`
	TS   int64  `json:"ts"`
}

var chatMsgSeq atomic.Uint64

func nextChatMessageID() string {
	return fmt.Sprintf("%x-%d", time.Now().UnixNano(), chatMsgSeq.Add(1))
}

// --- request_id dedup (bounded) -------------------------------------------------

type chatDedupEntry struct {
	MessageID string
	At        time.Time
}

var (
	chatDedupMu    sync.Mutex
	chatDedup      = map[string]chatDedupEntry{}
	chatDedupLimit = 4096
)

// chatDedupKey scopes retries per account (a stolen request_id from
// another account must not short-circuit anything).
func chatDedupKey(uid, requestID string) string { return uid + "\x00" + requestID }

// chatDedupHit returns the FIRST delivery's message id for a replayed
// request (bounded: entries older than5 min or beyond the cap are
// dropped on insert).
func chatDedupHit(key string) (string, bool) {
	chatDedupMu.Lock()
	defer chatDedupMu.Unlock()
	e, ok := chatDedup[key]
	if !ok || time.Since(e.At) > 5*time.Minute {
		return "", false
	}
	return e.MessageID, true
}

func chatDedupStore(key, messageID string) {
	chatDedupMu.Lock()
	defer chatDedupMu.Unlock()
	if len(chatDedup) >= chatDedupLimit {
		cutoff := time.Now().Add(-5 * time.Minute)
		for k, e := range chatDedup {
			if e.At.Before(cutoff) {
				delete(chatDedup, k)
			}
		}
		// Still full (all fresh): drop an arbitrary fifth of the map so
		// the bound is hard, not advisory.
		if len(chatDedup) >= chatDedupLimit {
			dropped := 0
			for k := range chatDedup {
				delete(chatDedup, k)
				dropped++
				if dropped >= chatDedupLimit/5 {
					break
				}
			}
		}
	}
	chatDedup[key] = chatDedupEntry{MessageID: messageID, At: time.Now()}
}

// --- zone peers query --------------------------------------------------------------

// queryChatPeers asks the sender's zone for the routed candidates
// (authoritative snapshot; failure ⇒ retryable, NEVER a cached list).
// The address comes from the HMAC-verified presence record (written only
// by zones holding the shared ticket key) — never from client payload,
// so this server-side fetch is not a user-controlled destination.
func queryChatPeers(zoneAddr, senderRef string, channel int, key []byte) (peers []string, senderFound bool, err error) {
	ts := time.Now().Unix()
	body, err := json.Marshal(map[string]any{
		"sender_ref": senderRef,
		"channel":    channel,
		"ts":         ts,
		"sig":        SignChatPeersQuery(senderRef, channel, ts, key),
	})
	if err != nil {
		return nil, false, err
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Post("http://"+zoneAddr+"/chat_peers", "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("chat_peers status %d", resp.StatusCode)
	}
	var out struct {
		Tick        uint32   `json:"tick"`
		SenderFound bool     `json:"sender_found"`
		Peers       []string `json:"peers"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, false, err
	}
	return out.Peers, out.SenderFound, nil
}

// --- the RPC ----------------------------------------------------------------------

// rpcChatSend validates and delivers one chat intent (M6-2B §4.3).
// ticketKey signs the zone peers query.
func rpcChatSend(io socialIO, stream chatStreamIO, ticketKey []byte) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
		uid, err := sessionUser(ctx)
		if err != nil {
			return "", err
		}
		sessionID, _ := ctx.Value(runtime.RUNTIME_CTX_SESSION_ID).(string)
		if sessionID == "" {
			return "", runtime.NewError("chat_send requires a realtime socket session", 3)
		}
		var req chatSendRequest
		if payload != "" {
			if err := json.Unmarshal([]byte(payload), &req); err != nil {
				return "", errUnmarshal
			}
		}
		if req.Channel != chatChannelSay && req.Channel != chatChannelZone &&
			req.Channel != chatChannelWhisper {
			return "", runtime.NewError("Ese canal aún no está disponible.", 9)
		}

		// Admission: a confirmed, in-world character bound on THIS socket.
		st, err := resolveOwnRef(ctx, io, uid, req.ActorRef)
		if err != nil {
			return "", mapSocialErr(err)
		}
		if chatPresenceOf(st.CharRef) == nil {
			return "", runtime.NewError("chat_send: character is not in the world", 9)
		}
		binding, err := chatBindingFor(stream, st.CharRef)
		if err != nil || binding == nil || binding.GetSessionId() != sessionID {
			return "", runtime.NewError("chat_send: not bound on this connection (rebind)", 9)
		}

		// Sanitize BEFORE anything else costs nothing extra here — the
		// rate gate comes with the next commit (§0.4); the limits hold.
		cleaned := chatClean(req.Text)
		switch chatCheck(req.Text) {
		case chatEmpty:
			return "", runtime.NewError(chatProblemText(chatEmpty), 3)
		case chatTooLong:
			return "", runtime.NewError(chatProblemText(chatTooLong), 3)
		}
		if !chatWithinBytes(cleaned) {
			return "", runtime.NewError(chatProblemText(chatTooLong), 3)
		}
		req.Text = cleaned

		// Bounded request_id dedup: a replay returns the FIRST delivery.
		dedupKey := ""
		if req.RequestID != "" {
			dedupKey = chatDedupKey(uid, req.RequestID)
			if msgID, ok := chatDedupHit(dedupKey); ok {
				out, _ := json.Marshal(map[string]any{
					"accepted": true, "message_id": msgID, "dedup": true,
				})
				return string(out), nil
			}
		}

		// Route.
		deliver := chatDeliver{
			MessageID: nextChatMessageID(),
			Channel:   req.Channel,
			Text:      req.Text,
			TS:        time.Now().UnixMilli(),
		}
		deliver.Sender.CharRef = st.CharRef
		deliver.Sender.Name = st.Name
		deliver.Sender.Realm = st.Realm

		recipients := []runtime.Presence{} // explicit, never empty (echo below)
		echo := []runtime.Presence{binding}
		switch req.Channel {
		case chatChannelWhisper:
			if req.Target == "" {
				return "", runtime.NewError("Uso: /s nombre [texto]", 3)
			}
			targetRef, _, err := resolveWhisperTarget(ctx, io, req.Target)
			if err != nil {
				// The UNIFIED answer: offline, unknown and enemy are
				// indistinguishable (social.md §1) — with what the
				// player typed, not the canonical name.
				return "", runtime.NewError(
					fmt.Sprintf("%q no está conectado.", req.Target), 9)
			}
			if targetRef == st.CharRef {
				return "", runtime.NewError("No puedes susurrarte a ti mismo.", 3)
			}
			_, targetSt, err := resolveTargetRef(ctx, io, targetRef)
			if err != nil || targetSt.Realm != st.Realm {
				return "", runtime.NewError(
					fmt.Sprintf("%q no está conectado.", req.Target), 9)
			}
			targetBinding, err := chatBindingFor(stream, targetRef)
			if err != nil || targetBinding == nil {
				return "", runtime.NewError(
					fmt.Sprintf("%q no está conectado.", req.Target), 9)
			}
			// (Block filtering lands with the next commit — §0.4.)
			deliver.Target = &struct {
				CharRef string `json:"char_ref"`
				Name    string `json:"name"`
			}{CharRef: targetRef, Name: targetSt.Name}
			recipients = []runtime.Presence{targetBinding}

		case chatChannelSay, chatChannelZone:
			// The zone answers from its authoritative snapshot (same
			// realm enforced there; say adds the30 m rule).
			rec := chatPresenceOf(st.CharRef)
			if rec == nil || rec.QueryAddr == "" {
				return "", runtime.NewError("chat_send: zone routing unavailable, retry", 10)
			}
			peers, senderFound, err := queryChatPeers(rec.QueryAddr, st.CharRef, req.Channel, ticketKey)
			if err != nil || !senderFound {
				// Query failure or a transition instant: retryable, and
				// NEVER a cached/stale list (CHAT_MIGRATION §6).
				return "", runtime.NewError("chat_send: zone routing unavailable, retry", 10)
			}
			for _, peerRef := range peers {
				peerBinding, err := chatBindingFor(stream, peerRef)
				if err != nil || peerBinding == nil {
					continue // candidate without a chat connection: skip
				}
				recipients = append(recipients, peerBinding)
			}
		}

		// Deliver: echo to the sender + the resolved recipients, one
		// transactional push with an EXPLICIT list (never empty — the
		// echo guarantees at least the sender; chatStreamSend would
		// refuse an empty list anyway).
		data, err := json.Marshal(deliver)
		if err != nil {
			return "", errMarshal
		}
		target := append([]runtime.Presence{}, recipients...)
		target = append(target, echo...)
		target = dedupePresences(target)
		if err := chatStreamSend(stream, string(data), target); err != nil {
			logger.Error("chat_send delivery: %v", err)
			return "", runtime.NewError("chat_send: delivery failed, retry", 13)
		}
		if dedupKey != "" {
			chatDedupStore(dedupKey, deliver.MessageID)
		}
		out, _ := json.Marshal(map[string]any{
			"accepted": true, "message_id": deliver.MessageID,
		})
		return string(out), nil
	}
}

// resolveWhisperTarget maps a typed target to a CharRef: an explicit
// cr_ reference, otherwise the global name index (SOC-13's uniqueness
// is carried by CharRef; ambiguous names resolve to the indexed
// character — CHAT_MIGRATION §6).
func resolveWhisperTarget(ctx context.Context, io socialIO, target string) (ref, name string, err error) {
	if len(target) > 3 && target[:3] == "cr_" {
		uid, st, err := resolveTargetRef(ctx, io, target)
		if err != nil {
			return "", "", err
		}
		_ = uid
		return st.CharRef, st.Name, nil
	}
	resolved, ok, err := io.ReadNameIndex(ctx, lowerName(target))
	if err != nil {
		return "", "", err
	}
	if !ok || resolved == "" {
		return "", "", errSocialNotFound
	}
	_, st, err := resolveTargetRef(ctx, io, resolved)
	if err != nil {
		return "", "", err
	}
	return st.CharRef, st.Name, nil
}

// dedupePresences removes duplicate sessions (a whisper to someone who is
// also in range would otherwise receive it twice).
func dedupePresences(in []runtime.Presence) []runtime.Presence {
	seen := make(map[string]bool, len(in))
	out := make([]runtime.Presence, 0, len(in))
	for _, p := range in {
		sid := p.GetSessionId()
		if seen[sid] {
			continue
		}
		seen[sid] = true
		out = append(out, p)
	}
	return out
}
