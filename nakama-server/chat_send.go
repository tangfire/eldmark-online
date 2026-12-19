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
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partyapp"
)

// chatChannelIds — the delivered phase-4 set (ChatChannel.Id).
const (
	chatChannelSay     = 0
	chatChannelZone    = 1
	chatChannelWhisper = 2
	chatChannelParty   = 3 // /g · /grupo — the party channel (SOC-06, wired in M6-2C-NIGHT-02 L)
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

// --- request_id single-flight (bounded) ---------------------------------------
//
// M6-2B.1 §2.1: a request_id identifies ONE intent. The registry below
// merges "check" and "register" into one atomic step so a concurrent
// retry can never race past the first attempt's dedup store:
//
//   - owner: the first arrival for (account, CharRef, request_id) runs
//     the pipeline (rate, route, delivery) EXACTLY once and records the
//     outcome;
//   - waiter: concurrent retries block on the entry and REPLAY the
//     owner's outcome — same message id, no second token, no second
//     StreamSend, and never a re-resolution (a later name-index change
//     cannot re-address the same intent);
//   - known-not-delivered outcomes (a business rejection) are dropped
//     from the map after the waiters wake, so a later retry with the
//     same id may run again; successful and UNCERTAIN outcomes stay for
//     the replay window (uncertain must NEVER re-send: the first
//     StreamSend may have gone out);
//   - the map is hard-bounded: completed entries expire after5 min,
//     running entries are never evicted, and a saturated in-flight set
//     returns a retryable error.

type chatFlightState uint8

const (
	chatFlightRunning   chatFlightState = iota
	chatFlightDone                      // delivered (msgID) or known-failed (err, unlisted)
	chatFlightUncertain                 // StreamSend failed: outcome unknown, replays must not re-send
)

type chatFlight struct {
	done        chan struct{}
	fingerprint string
	state       chatFlightState
	msgID       string
	err         error
	at          time.Time
}

var (
	chatFlightMu            sync.Mutex
	chatFlights             = map[string]*chatFlight{}
	chatFlightLimit         = 4096
	chatFlightInflightLimit = 128
	chatFlightTTL           = 5 * time.Minute
)

// resetChatDedup clears the flight registry (tests start clean;
// production never calls this). Name kept for the existing fixtures.
func resetChatDedup() {
	chatFlightMu.Lock()
	chatFlights = map[string]*chatFlight{}
	chatFlightMu.Unlock()
}

// chatDedupKey scopes retries per account AND character (a stolen
// request_id from another account or character must not short-circuit
// anything) — M6-2B.1 §2.1.
func chatDedupKey(uid, charRef, requestID string) string {
	return uid + "\x00" + charRef + "\x00" + requestID
}

// chatFlightFingerprint pins the request's business content: the same
// id with a different channel/target/text is a client bug and gets an
// explicit conflict instead of a silent reuse.
func chatFlightFingerprint(req chatSendRequest) string {
	return strconv.Itoa(req.Channel) + "\x00" + req.Target + "\x00" + req.Text
}

// chatFlightBegin is the atomic check-and-register. owner=true means the
// caller MUST call chatFlightFinish exactly once; owner=false means the
// caller waits on entry.done and replays the recorded outcome.
func chatFlightBegin(key, fingerprint string) (entry *chatFlight, owner bool, err error) {
	chatFlightMu.Lock()
	defer chatFlightMu.Unlock()
	if f, ok := chatFlights[key]; ok {
		if time.Since(f.at) > chatFlightTTL && f.state != chatFlightRunning {
			delete(chatFlights, key) // expired: a fresh attempt may run
		} else {
			if f.fingerprint != fingerprint {
				return nil, false, runtime.NewError(
					"chat_send: request_id reused with different content", 3)
			}
			return f, false, nil // replay (running → wait, finished → reuse)
		}
	}
	inflight := 0
	for _, f := range chatFlights {
		if f.state == chatFlightRunning {
			inflight++
		}
	}
	if inflight >= chatFlightInflightLimit || len(chatFlights) >= chatFlightLimit {
		return nil, false, runtime.NewError(
			"chat_send: too many in-flight requests, retry", 8)
	}
	f := &chatFlight{done: make(chan struct{}), fingerprint: fingerprint, at: time.Now()}
	chatFlights[key] = f
	return f, true, nil
}

// chatFlightFinish records the owner's outcome FIRST, then closes the
// wait channel (waiters observe the fields through the close). Known
// failures leave the map so the same id may run again; successes and
// uncertain outcomes stay inside the bounded replay window.
func chatFlightFinish(key string, f *chatFlight, state chatFlightState, msgID string, callErr error) {
	chatFlightMu.Lock()
	f.state = state
	f.msgID = msgID
	f.err = callErr
	f.at = time.Now()
	if state == chatFlightDone && callErr != nil {
		if chatFlights[key] == f {
			delete(chatFlights, key)
		}
	}
	if len(chatFlights) > chatFlightLimit {
		cutoff := time.Now().Add(-chatFlightTTL)
		for k, e := range chatFlights {
			if e.state != chatFlightRunning && e.at.Before(cutoff) {
				delete(chatFlights, k)
			}
		}
	}
	chatFlightMu.Unlock()
	close(f.done)
}

// chatFlightReplay returns the owner's recorded outcome to a waiter.
func chatFlightReplay(f *chatFlight) (string, error) {
	<-f.done
	switch f.state {
	case chatFlightUncertain:
		return "", runtime.NewError(
			"chat_send: delivery result uncertain (retry with a new request_id)", 13)
	default: // chatFlightDone
		if f.err != nil {
			return "", f.err // known not delivered: the same answer
		}
		out, _ := json.Marshal(map[string]any{
			"accepted": true, "message_id": f.msgID, "dedup": true,
		})
		return string(out), nil
	}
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

// chatSendEnterHook is invoked at the very top of every chat_send call.
// nil in production; the consistency suite uses it as a deterministic
// "the second request has entered" signal (channel coordination, no
// sleeps — M6-2B.1 §1).
var chatSendEnterHook func()

// partyChatService is the party Service the party channel routes
// through (set in InitModule next to the party RPC registration; nil
// when ELDMARK_PARTY_RPC=off → channel3 keeps its old unavailable
// answer). Routing only: chat_send remains the single delivery path.
var partyChatService *partyapp.Service

// partyChatBeforeSendHook is a test seam (like chatSendWindowHook): it
// fires between the first membership resolution and the slow binding
// fetch, so a test can land a leave/kick/dissolve exactly during the
// query (M6-2C-NIGHT-02 L).
var partyChatBeforeSendHook func()

// chatSendWindowHook fires when a call passes the request_id check and
// enters the serialized section: in the baseline that is every
// non-replayed call (they race); with single-flight it is the owner
// before the pipeline AND the waiter before it blocks — so a test can
// wait for "the retry is inside the concurrency window" in BOTH
// implementations without sleeping.
var chatSendWindowHook func()

// rpcChatSend validates and delivers one chat intent (M6-2B §4.3).
// Order follows social.md §12.2: dedup first (a replayed retry is the
// same message — free and never re-delivered), THEN the channel's token
// is spent (before sanitizing: empty/over-long text still costs), then
// admission, sanitize, repetition, and the filtered route.
// ticketKey signs the zone peers query.
func rpcChatSend(io socialIO, stream chatStreamIO, ticketKey []byte) nakamaRpcFunc {
	return func(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (out string, err error) {
		if chatSendEnterHook != nil {
			chatSendEnterHook()
		}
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

		// M6-2B.1 §2.1 order: confirm the session's character FIRST
		// (the flight key carries the CharRef), THEN the request_id
		// single-flight — a concurrent retry waits here instead of
		// racing into a second delivery — and only the owner spends the
		// token and runs the pipeline.
		st, err := resolveOwnRef(ctx, io, uid, req.ActorRef)
		if err != nil {
			return "", mapSocialErr(err)
		}
		var flight *chatFlight
		flightKey := ""
		deliveredID := ""
		deliveryUncertain := false
		if req.RequestID != "" {
			flightKey = chatDedupKey(uid, st.CharRef, req.RequestID)
			f, owner, ferr := chatFlightBegin(flightKey, chatFlightFingerprint(req))
			if ferr != nil {
				return "", ferr
			}
			if !owner {
				if chatSendWindowHook != nil {
					chatSendWindowHook() // the waiter enters the window too
				}
				return chatFlightReplay(f)
			}
			flight = f
			defer func() {
				switch {
				case deliveryUncertain:
					chatFlightFinish(flightKey, flight, chatFlightUncertain, "", nil)
				case err != nil:
					// Known not delivered: recorded for the waiters,
					// then dropped so the same id may run again.
					chatFlightFinish(flightKey, flight, chatFlightDone, "", err)
				default:
					chatFlightFinish(flightKey, flight, chatFlightDone, deliveredID, nil)
				}
			}()
			if chatSendWindowHook != nil {
				chatSendWindowHook()
			}
		}

		rates := chatRates.forCharacter(st.CharRef)
		now := chatRates.now()
		isWhisper := req.Channel == chatChannelWhisper
		bucket := rates.talk
		if isWhisper {
			bucket = rates.whisper
		}
		if !bucket.allow(now) {
			return "", runtime.NewError(chatWarnLine(rates, "Hablas demasiado rápido."), 8)
		}

		// Admission: confirmed in-world, bound on THIS socket.
		if chatPresenceOf(st.CharRef) == nil {
			return "", runtime.NewError("chat_send: character is not in the world", 9)
		}
		binding, err := chatBindingFor(stream, st.CharRef)
		if err != nil || binding == nil || binding.GetSessionId() != sessionID {
			return "", runtime.NewError("chat_send: not bound on this connection (rebind)", 9)
		}
		if req.Channel != chatChannelSay && req.Channel != chatChannelZone &&
			req.Channel != chatChannelWhisper && req.Channel != chatChannelParty {
			// The talk token above was already spent (§12.2: no-service
			// channels cost their token before answering).
			return "", runtime.NewError("Ese canal aún no está disponible.", 9)
		}
		if req.Channel == chatChannelParty && partyChatService == nil {
			// The party feature switch is off: the old reserved answer.
			return "", runtime.NewError("Ese canal aún no está disponible.", 9)
		}

		// Sanitize (shared ChatText port) with the code point / byte caps.
		switch chatCheck(req.Text) {
		case chatEmpty:
			return "", runtime.NewError(chatProblemText(chatEmpty), 3)
		case chatTooLong:
			return "", runtime.NewError(chatProblemText(chatTooLong), 3)
		}
		cleaned := chatClean(req.Text)
		if !chatWithinBytes(cleaned) {
			return "", runtime.NewError(chatProblemText(chatTooLong), 3)
		}
		req.Text = cleaned
		// M6-2B.1 §2.3 / SOC-27: PUBLIC channels refuse links — the
		// check runs on the cleaned text inside the real RPC (it used
		// to exist only as an unused helper). Whispers keep the
		// original permissive rule.
		if req.Channel != chatChannelWhisper && chatHasLink(cleaned) {
			return "", runtime.NewError(
				"Los enlaces no están permitidos en los canales públicos.", 3)
		}

		deliver := chatDeliver{
			MessageID: nextChatMessageID(),
			Channel:   req.Channel,
			Text:      req.Text,
			TS:        time.Now().UnixMilli(),
		}
		deliver.Sender.CharRef = st.CharRef
		deliver.Sender.Name = st.Name
		deliver.Sender.Realm = st.Realm
		recipients := []runtime.Presence{}
		scope := "pub"

		switch req.Channel {
		case chatChannelWhisper:
			if req.Target == "" {
				return "", runtime.NewError("Uso: /s nombre [texto]", 3)
			}
			targetRef, _, err := resolveWhisperTarget(ctx, io, uid, st.Realm, req.Target)
			if err == errChatWhisperAmbiguous {
				// Same name, several LIVE candidates: zero delivery and
				// an explicit prompt (M6-2B.1 §2.3) — the player picks
				// the character code or whispers from the friends list,
				// where every entry carries its real CharRef.
				return "", runtime.NewError(
					fmt.Sprintf("Hay varios personajes llamados %q: usa el código de personaje o envía el susurro desde la lista de amigos.", req.Target), 3)
			}
			if err != nil {
				// The UNIFIED answer: offline, unknown, enemy and blocked
				// are indistinguishable (social.md §1/§10) — with what the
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

			// M6-2B.1 §2.2: the target must still be IN THE WORLD —
			// a character who left the zone (his roster dropped him)
			// while keeping the chat socket open must get the unified
			// refusal, never a body push.
			if chatPresenceOf(targetRef) == nil {
				return "", runtime.NewError(
					fmt.Sprintf("%q no está conectado.", req.Target), 9)
			}
			targetUID, err := chatUIDFor(ctx, io, targetRef)
			if err != nil {
				return "", runtime.NewError(
					fmt.Sprintf("%q no está conectado.", req.Target), 9)
			}
			blocked, err := chatWhisperBlocked(ctx, io, uid, targetUID)
			if err != nil {
				return "", err
			}
			if blocked {
				return "", runtime.NewError(
					fmt.Sprintf("%q no está conectado.", req.Target), 9)
			}
			// New-recipient bucket (5/min): a recent interlocutor (both
			// sides pruned on every delivered whisper) is exempt.
			if !rates.isRecentInterlocutor(targetRef, now) {
				if !rates.recipients.allow(now) {
					return "", runtime.NewError(chatWarnLine(rates, "Hablas demasiado rápido."), 8)
				}
			}
			// Repetition: the same text to the SAME recipient within10 s.
			if rates.isRepeat(cleaned, "w:"+targetRef, now) {
				return "", runtime.NewError(chatWarnLine(rates, "Ya has enviado ese mensaje."), 9)
			}
			targetBinding, err := chatBindingFor(stream, targetRef)
			if err != nil || targetBinding == nil {
				return "", runtime.NewError(
					fmt.Sprintf("%q no está conectado.", req.Target), 9)
			}
			deliver.Target = &struct {
				CharRef string `json:"char_ref"`
				Name    string `json:"name"`
			}{CharRef: targetRef, Name: targetSt.Name}
			recipients = []runtime.Presence{targetBinding}
			scope = "w:" + targetRef

		case chatChannelParty:
			// Party chat (SOC-06 /g): membership and account blocks come
			// from the party core (PartyChatRecipients — routing only, so
			// this is the ONE send path), the talk bucket, the request_id
			// single-flight, the sanitize/link rules and the unified
			// message id are the shared chat pipeline. The sender's echo
			// is explicit; blocked, offline, kicked and switched members
			// simply drop out of the fresh list.
			actor := partyapp.Actor{
				User: uid, Ref: party.CharRef(st.CharRef),
				Gen: partySessions.ActorGen(party.CharRef(st.CharRef), sessionID),
			}
			first, perr := partyChatService.PartyChatRecipients(actor)
			if perr != nil {
				return "", partyChatRouteErr(perr)
			}
			if partyChatBeforeSendHook != nil {
				partyChatBeforeSendHook() // the test race window
			}
			// The binding fetch is the slow step: membership is
			// re-resolved AFTER it, so a leave/kick/dissolve that raced
			// the query can never deliver to a departed session — the
			// fresh list is authoritative (L).
			idx, ierr := newChatBindingIndex(stream)
			if ierr != nil {
				return "", runtime.NewError("chat_send: binding list failed, retry", 13)
			}
			rebind := idx.forChar(st.CharRef)
			if rebind == nil || rebind.GetSessionId() != sessionID {
				return "", runtime.NewError("chat_send: not bound on this connection (rebind)", 9)
			}
			binding = rebind
			fresh, perr := partyChatService.PartyChatRecipients(actor)
			if perr != nil {
				return "", partyChatRouteErr(perr)
			}
			_ = first                                // the early resolve is the fast admission check only
			recipients = []runtime.Presence{binding} // echo once
			for _, ref := range fresh {
				p := idx.forChar(string(ref))
				if p == nil || p.GetSessionId() == "" {
					continue // offline / unbound / switched: no text
				}
				recipients = append(recipients, p)
			}
			recipients = dedupePresences(recipients)
			scope = "party"

		case chatChannelSay, chatChannelZone:
			if st2 := chatPresenceOf(st.CharRef); st2 == nil || st2.QueryAddr == "" {
				return "", runtime.NewError("chat_send: zone routing unavailable, retry", 10)
			} else {
				peers, senderFound, err := queryChatPeers(st2.QueryAddr, st.CharRef, req.Channel, ticketKey)
				if err != nil || !senderFound {
					return "", runtime.NewError("chat_send: zone routing unavailable, retry", 10)
				}
				// The zone query is slow: re-verify the sender's
				// binding before delivering — a character switch on
				// this socket during the query must not deliver under
				// the old identity (M6-2B.1 §2.2).
				//
				// ONE fresh binding list serves the re-check AND every
				// recipient (§2.3: a send fetches the list once and
				// indexes it by role — N recipients used to cost N full
				// StreamUserList scans).
				idx, ierr := newChatBindingIndex(stream)
				if ierr != nil {
					return "", runtime.NewError("chat_send: binding list failed, retry", 13)
				}
				rebind := idx.forChar(st.CharRef)
				if rebind == nil || rebind.GetSessionId() != sessionID {
					return "", runtime.NewError("chat_send: not bound on this connection (rebind)", 9)
				}
				binding = rebind
				filtered, err := chatFilterRecipients(ctx, io, uid, peers)
				if err != nil {
					return "", err
				}
				for _, peerRef := range filtered {
					// The zone roster is authoritative for POSITION,
					// the presence table for being in the world RIGHT
					// NOW: intersect both before resolving the socket.
					if chatPresenceOf(peerRef) == nil {
						continue
					}
					peerBinding := idx.forChar(peerRef)
					if peerBinding == nil {
						continue
					}
					recipients = append(recipients, peerBinding)
				}
			}
			// Repetition: the same text in any public channel within10 s.
			if rates.isRepeat(cleaned, "pub", now) {
				return "", runtime.NewError(chatWarnLine(rates, "Ya has enviado ese mensaje."), 9)
			}
		}

		// Deliver: echo to the sender + the resolved recipients, one
		// push with an EXPLICIT list (never empty — chatStreamSend
		// refuses that; the echo guarantees at least the sender).
		data, err := json.Marshal(deliver)
		if err != nil {
			return "", errMarshal
		}
		target := append([]runtime.Presence{}, recipients...)
		target = append(target, binding)
		target = dedupePresences(target)
		if err := chatStreamSend(stream, string(data), target); err != nil {
			logger.Error("chat_send delivery: %v", err)
			deliveryUncertain = true // the push may have gone out: never re-send this id
			return "", runtime.NewError("chat_send: delivery failed, retry with a new request_id", 13)
		}
		deliveredID = deliver.MessageID
		{
			sessions := make([]string, 0, len(target))
			for _, p := range target {
				sessions = append(sessions, p.GetSessionId())
			}
			logger.Debug("chat_send delivered msg=%s ch=%d sessions=%v",
				deliver.MessageID, req.Channel, sessions)
		}
		// Accept the message into the conversation state.
		rates.rememberAccepted(cleaned, scope, now)
		if isWhisper && deliver.Target != nil {
			rates.touchInterlocutor(deliver.Target.CharRef, now)
			if other := chatRates.forCharacter(deliver.Target.CharRef); other != nil {
				other.touchInterlocutor(st.CharRef, now)
			}
		}
		out = string(mustJSON(map[string]any{
			"accepted": true, "message_id": deliver.MessageID,
		}))
		return out, nil
	}
}

// chatWarnLine returns the system line for a drop, or "" when the
// one-per-second warning throttle swallows it (the client renders nothing
// for an empty line — §5 "at most one warning per second").
func chatWarnLine(st *chatTalkState, msg string) string {
	now := chatRates.now()
	if !st.shouldWarn(now) {
		return ""
	}
	return msg
}

// errChatWhisperAmbiguous marks "the name matches several live
// characters" — the caller answers with the explicit prompt instead of
// the unified offline refusal.
var errChatWhisperAmbiguous = errChatError("ambiguous name")

// chatRefFacts caches a character's immutable identity facts (name and
// realm fill exactly once — M6-2A), so scanning the online roster for
// a name costs ONE storage read per character ever, not per whisper.
type chatRefFacts struct {
	name  string
	realm int
	uid   string
}

var (
	chatRefFactsMu    sync.RWMutex
	chatRefFactsCache = map[string]chatRefFacts{}
)

func chatRefFactsFor(ctx context.Context, io socialIO, ref string) (chatRefFacts, error) {
	chatRefFactsMu.RLock()
	f, ok := chatRefFactsCache[ref]
	chatRefFactsMu.RUnlock()
	if ok {
		return f, nil
	}
	uid, st, err := resolveTargetRef(ctx, io, ref)
	if err != nil {
		return chatRefFacts{}, err
	}
	f = chatRefFacts{name: st.Name, realm: st.Realm, uid: uid}
	chatRefFactsMu.Lock()
	chatRefFactsCache[ref] = f
	chatRefFactsMu.Unlock()
	return f, nil
}

// resolveWhisperTarget maps a typed target to a CharRef (M6-2B.1 §2.3):
//
//   - an explicit cr_ reference is unambiguous by construction and is
//     what /r and the friends list send;
//   - a NAME resolves ONLY when the CURRENT online roster holds exactly
//     one matching character for the sender — same realm, not blocked
//     in either direction (the scope never leaks enemy or blocked
//     players: they are simply not candidates). Several matches →
//     errChatWhisperAmbiguous (zero delivery, explicit prompt), none →
//     errSocialNotFound (the unified offline refusal).
//
// The historical name index (last writer wins, SOC-13) is deliberately
// NOT consulted: a first whisper between same-name accounts must not
// silently land on whoever registered last.
func resolveWhisperTarget(ctx context.Context, io socialIO, uid string, senderRealm int, target string) (ref, name string, err error) {
	if len(target) > 3 && target[:3] == "cr_" {
		_, st, err := resolveTargetRef(ctx, io, target)
		if err != nil {
			return "", "", err
		}
		return st.CharRef, st.Name, nil
	}
	// Snapshot the live roster (fresh records only), outside the lock.
	chatPresenceMu.RLock()
	live := make([]string, 0, len(chatPresence))
	for r, rec := range chatPresence {
		if time.Since(rec.Renewed) <= chatPresenceTTL {
			live = append(live, r)
		}
	}
	chatPresenceMu.RUnlock()
	want := lowerName(target)
	var onlyRef, onlyName string
	matches := 0
	for _, r := range live {
		facts, err := chatRefFactsFor(ctx, io, r)
		if err != nil {
			continue // unresolvable → not a candidate (never deliver blind)
		}
		if lowerName(facts.name) != want || facts.realm != senderRealm {
			continue
		}
		blocked, err := chatWhisperBlocked(ctx, io, uid, facts.uid)
		if err != nil {
			return "", "", err
		}
		if blocked {
			continue
		}
		matches++
		onlyRef, onlyName = r, facts.name
	}
	switch matches {
	case 0:
		return "", "", errSocialNotFound
	case 1:
		return onlyRef, onlyName, nil
	default:
		return "", "", errChatWhisperAmbiguous
	}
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

// mustJSON marshals a response map (the result shape never fails for
// these literals; a failure still returns valid empty JSON so the RPC
// contract holds).
func mustJSON(v map[string]any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte(`{"accepted":false}`)
	}
	return b
}

// partyChatRouteErr maps the party routing faults to the chat wire
// (the original's nonexistent-party answer for M6-2C §3.3).
func partyChatRouteErr(err error) error {
	switch {
	case errors.Is(err, partyapp.ErrNotInParty):
		return runtime.NewError("No estás en un grupo.", 9)
	case errors.Is(err, partyapp.ErrWrongSession):
		return runtime.NewError("chat_send: stale session, rebind", 9)
	case errors.Is(err, partyapp.ErrDirectory):
		return runtime.NewError("chat_send: party lookup failed, retry", 10)
	case errors.Is(err, partyapp.ErrNotInWorld), errors.Is(err, partyapp.ErrNotOwned):
		return runtime.NewError("chat_send: character not available", 9)
	default:
		return runtime.NewError("chat_send: party routing failed, retry", 10)
	}
}
