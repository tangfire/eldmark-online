package main

// Real Nakama RPC surface for parties (M6-2C-NIGHT-02 K): six handlers
// over the production Service — request decode → session auth →
// resolveOwnRef (the session's OWN character) → partyapp guard/core →
// JSON response — with the pushes flowing through the chat stream's
// targeted send and the receiver-side consumption proven by feeding the
// emitted payloads into partywire.Receiver in the tests.
//
// Contract:
//   - ids (party_id, invite_id, revision) travel as JSON STRINGS (no
//     float precision loss); no account ids, no tickets, no internal
//     routes ever leave the server;
//   - every gameplay command carries a request_id (idempotency) and the
//     server derives Actor.Gen from the session registry — never from
//     the payload;
//   - an explicit switch (ELDMARK_PARTY_RPC=off) removes the ids
//     entirely so old clients keep their flows;
//   - one expiry ticker (same lifecycle as the chat presence sweeper:
//     started with the module ctx, stopped when it is cancelled) drives
//     Manager.Expire through Service.Sweep — the SAME delivery path as
//     command results, no goroutine per invitation.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partyapp"
	"github.com/heroiclabs/nakama-project-template/internal/partywire"
)

// RPC ids (new — old clients never call them).
const (
	rpcIDPartyInvite   = "party_invite"
	rpcIDPartyRespond  = "party_respond"
	rpcIDPartyLeave    = "party_leave"
	rpcIDPartyKick     = "party_kick"
	rpcIDPartyTransfer = "party_transfer"
	rpcIDPartySnapshot = "party_snapshot"
)

// partyRPCEnabled is the explicit kill switch: ELDMARK_PARTY_RPC=off
// (also0/false/no) keeps the ids unregistered. Default: enabled on this
// integration branch; the release gate is the acceptance run, not this
// switch.
func partyRPCEnabled() bool {
	switch strings.ToLower(os.Getenv("ELDMARK_PARTY_RPC")) {
	case "off", "0", "false", "no":
		return false
	}
	return true
}

// --- error mapping -------------------------------------------------------------

// party adapter/core error codes on the wire (client maps them to copy;
// the original Spanish texts stay a client/integration concern).
const (
	partyCodeNotOwned     = 40
	partyCodeNotInWorld   = 41
	partyCodeWrongSession = 42
	partyCodeDirectory    = 43
	partyCodeNotInParty   = 44
	partyCodeInternal     = 49

	partyCodeRateLimited    = 51
	partyCodeUnavailable    = 52
	partyCodeSelfInvite     = 53
	partyCodeInviterFull    = 54
	partyCodeTargetOwnParty = 55
	partyCodeTargetParty    = 56
	partyCodeAlreadyInvited = 57
	partyCodeTooManyPending = 58
	partyCodeNoInvitation   = 59
	partyCodeInviteStale    = 60
	partyCodeAlreadyInParty = 61
	partyCodePartyFull      = 62
	partyCodeNotInPartyCore = 63
	partyCodeNotLeader      = 64
	partyCodeNotMember      = 65
	partyCodeKickSelf       = 66
	partyCodeAlreadyLeader  = 67
	partyCodeAlreadyOffline = 68
	partyCodeAlreadyOnline  = 69
	partyCodeStaleTicket    = 70
	partyCodeNotDue         = 71
	partyCodeConflict       = 72
	partyCodeStaleSession   = 73
	partyCodePartyMismatch  = 74
)

var partyCoreCodes = map[party.ErrorCode]struct {
	code int
	msg  string
}{
	party.ErrRateLimited:        {partyCodeRateLimited, "party: rate limited"},
	party.ErrTargetUnavailable:  {partyCodeUnavailable, "party: target unavailable"},
	party.ErrSelfInvite:         {partyCodeSelfInvite, "party: cannot invite yourself"},
	party.ErrInviterPartyFull:   {partyCodeInviterFull, "party: your party is full"},
	party.ErrTargetInOwnParty:   {partyCodeTargetOwnParty, "party: target already in your party"},
	party.ErrTargetInOtherParty: {partyCodeTargetParty, "party: target is in another party"},
	party.ErrAlreadyInvited:     {partyCodeAlreadyInvited, "party: already invited"},
	party.ErrTooManyPending:     {partyCodeTooManyPending, "party: too many pending invitations"},
	party.ErrNoInvitation:       {partyCodeNoInvitation, "party: no invitation"},
	party.ErrInviteStale:        {partyCodeInviteStale, "party: invitation no longer valid"},
	party.ErrAlreadyInParty:     {partyCodeAlreadyInParty, "party: already in a party"},
	party.ErrPartyFull:          {partyCodePartyFull, "party: party is full"},
	party.ErrNotInParty:         {partyCodeNotInPartyCore, "party: not in a party"},
	party.ErrNotLeader:          {partyCodeNotLeader, "party: only the leader can do that"},
	party.ErrNotMember:          {partyCodeNotMember, "party: target is not a member"},
	party.ErrKickSelf:           {partyCodeKickSelf, "party: leave instead of kicking yourself"},
	party.ErrAlreadyLeader:      {partyCodeAlreadyLeader, "party: already the leader"},
	party.ErrAlreadyOffline:     {partyCodeAlreadyOffline, "party: already offline"},
	party.ErrAlreadyOnline:      {partyCodeAlreadyOnline, "party: already online"},
	party.ErrStaleTicket:        {partyCodeStaleTicket, "party: stale timeout ticket"},
	party.ErrNotDue:             {partyCodeNotDue, "party: not due"},
	party.ErrRequestConflict:    {partyCodeConflict, "party: request id reused with different content"},
	party.ErrStaleSession:       {partyCodeStaleSession, "party: stale session"},
	party.ErrPartyMismatch:      {partyCodePartyMismatch, "party: that command belongs to another party"},
}

// partyRPCFail converts an adapter fault or a refused core result into a
// runtime error with a stable numeric code.
func partyRPCFail(res party.Result, err error) error {
	switch {
	case errors.Is(err, partyapp.ErrNotOwned):
		return runtime.NewError("party: not your character", partyCodeNotOwned)
	case errors.Is(err, partyapp.ErrNotInWorld):
		return runtime.NewError("party: character not in the world", partyCodeNotInWorld)
	case errors.Is(err, partyapp.ErrWrongSession):
		return runtime.NewError("party: stale session", partyCodeWrongSession)
	case errors.Is(err, partyapp.ErrDirectory):
		return runtime.NewError("party: world lookup failed, retry", partyCodeDirectory)
	case errors.Is(err, partyapp.ErrNotInParty):
		return runtime.NewError("party: not in a party", partyCodeNotInParty)
	case err != nil:
		return runtime.NewError("party: internal error", partyCodeInternal)
	}
	if m, ok := partyCoreCodes[res.Code]; ok {
		return runtime.NewError(m.msg, m.code)
	}
	return runtime.NewError("party: refused", partyCodeInternal)
}

// --- targeted push over the chat stream ----------------------------------------

// streamPush is the production partyapp.PushSink: it resolves each
// recipient's chat binding and pushes with an EXPLICIT single-presence
// list (chatStreamSend refuses empty lists — a broadcast can never
// happen). A failed or unresolvable push increments the failure counter
// (observable; stage S) and is recovered by the client's snapshot pull —
// pushes are best-effort, the Manager state is authoritative.
type streamPush struct {
	nk       chatStreamIO
	failures atomic.Int64
}

func newStreamPush(nk chatStreamIO) *streamPush { return &streamPush{nk: nk} }

// FailureCount is the observability hook (party pushes that did not go
// out: offline recipients, missing bindings, stream errors).
func (p *streamPush) FailureCount() int64 { return p.failures.Load() }

// Send delivers payload to exactly these recipients. An empty list is a
// no-op (never a broadcast).
func (p *streamPush) Send(recips []party.CharRef, payload []byte) {
	if len(recips) == 0 || p.nk == nil {
		if len(recips) > 0 {
			p.failures.Add(int64(len(recips)))
		}
		return
	}
	for _, ref := range recips {
		pres, err := chatBindingFor(p.nk, string(ref))
		if err != nil || pres == nil {
			// offline / unbound: the recipient recovers via snapshot
			p.failures.Add(1)
			continue
		}
		if err := chatStreamSend(p.nk, string(payload), []runtime.Presence{pres}); err != nil {
			p.failures.Add(1)
		}
	}
}

// --- expiry ticker -------------------------------------------------------------

var (
	partyExpiryMu     sync.Mutex
	partyExpiryCancel context.CancelFunc
	// partyExpiryTickHook is a test seam (count ticks without starting
	// real timers in assertions); nil in production.
	partyExpiryTickHook func()
)

// startPartyExpiry drives Service.Sweep on ONE controlled ticker — the
// same lifecycle pattern as startChatPresenceSweeper (module ctx). A
// second start is refused while one runs; the returned stop func is
// idempotent and ends the goroutine (no goroutine per invitation).
func startPartyExpiry(ctx context.Context, svc *partyapp.Service, every time.Duration) (stop func(), started bool) {
	partyExpiryMu.Lock()
	defer partyExpiryMu.Unlock()
	if partyExpiryCancel != nil {
		return func() {}, false
	}
	runCtx, cancel := context.WithCancel(ctx)
	partyExpiryCancel = cancel
	go func() {
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				partyExpiryMu.Lock()
				hook := partyExpiryTickHook
				partyExpiryMu.Unlock()
				if hook != nil {
					hook()
				}
				svc.Sweep()
			}
		}
	}()
	return func() {
		partyExpiryMu.Lock()
		if partyExpiryCancel != nil {
			partyExpiryCancel()
			partyExpiryCancel = nil
		}
		partyExpiryMu.Unlock()
	}, true
}

// --- handlers -------------------------------------------------------------------

// partyRPCDeps is what the handlers share (one Service, one registry).
type partyRPCDeps struct {
	svc      *partyapp.Service
	sessions *sessionRegistry
	store    socialIO // resolveOwnRef's contract (socialIO ⊇ storageIO)
	push     *streamPush
}

// partyCommandReq is the shared request shape. Ids are strings; the
// session (not the payload) proves WHO is calling.
type partyCommandReq struct {
	ActorRef  string `json:"actor_ref"`
	TargetRef string `json:"target_ref,omitempty"`
	// TargetName is the /invitar path: a unique display name the server
	// resolves to a CharRef under the whisper rules (same realm, unique
	// live candidate) — the client never guesses refs from names.
	TargetName string `json:"target_name,omitempty"`
	InviteID   string `json:"invite_id,omitempty"`
	PartyID    string `json:"party_id,omitempty"`
	Accept     bool   `json:"accept,omitempty"`
	RequestID  string `json:"request_id"`
}

// partyCommandResp is the shared response: stable ids as strings.
type partyCommandResp struct {
	OK       bool   `json:"ok"`
	PartyID  string `json:"party_id,omitempty"`
	Revision string `json:"revision,omitempty"`
	InviteID string `json:"invite_id,omitempty"`
	Replayed bool   `json:"replayed,omitempty"`
}

func partyCommandOut(res party.Result) (string, error) {
	out, err := json.Marshal(partyCommandResp{
		OK:       res.Code == party.OK,
		PartyID:  partywire.U64(uint64(res.PartyID)),
		Revision: partywire.U64(res.Revision),
		InviteID: partywire.U64(uint64(res.InviteID)),
		Replayed: res.Replayed,
	})
	if err != nil {
		return "", errMarshal
	}
	return string(out), nil
}

// actor resolves the session's OWN character and builds the Actor with
// the registry's current generation (never a payload value).
func (d *partyRPCDeps) actor(ctx context.Context, uid, actorRef string) (partyapp.Actor, error) {
	st, err := resolveOwnRef(ctx, d.store, uid, actorRef)
	if err != nil {
		return partyapp.Actor{}, err
	}
	// The generation is the one ISSUED to the CALLING session for this
	// character — never a payload value and never the registry's current
	// number (an old connection's session maps to an older generation or
	// to none, and the guard refuses it).
	sessionID, _ := ctx.Value(runtime.RUNTIME_CTX_SESSION_ID).(string)
	ref := party.CharRef(st.CharRef)
	return partyapp.Actor{
		User: uid,
		Ref:  ref,
		Gen:  d.sessions.ActorGen(ref, sessionID),
	}, nil
}

func (d *partyRPCDeps) unmarshal(payload string, req *partyCommandReq) error {
	if payload == "" {
		return errUnmarshal
	}
	if err := json.Unmarshal([]byte(payload), req); err != nil {
		return errUnmarshal
	}
	if req.ActorRef == "" {
		return errUnmarshal
	}
	return nil
}

// partyRPCHandlers builds the six handlers over the shared deps.
func partyRPCHandlers(d *partyRPCDeps) map[string]nakamaRpcFunc {
	return map[string]nakamaRpcFunc{
		rpcIDPartyInvite:   d.rpcInvite,
		rpcIDPartyRespond:  d.rpcRespond,
		rpcIDPartyLeave:    d.rpcLeave,
		rpcIDPartyKick:     d.rpcKick,
		rpcIDPartyTransfer: d.rpcTransfer,
		rpcIDPartySnapshot: d.rpcSnapshot,
	}
}

func (d *partyRPCDeps) rpcInvite(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	uid, err := sessionUser(ctx)
	if err != nil {
		return "", err
	}
	var req partyCommandReq
	if err := d.unmarshal(payload, &req); err != nil {
		return "", err
	}
	actor, err := d.actor(ctx, uid, req.ActorRef)
	if err != nil {
		return "", mapSocialErr(err)
	}
	target := party.CharRef(req.TargetRef)
	if target == "" && req.TargetName != "" {
		// name → ref under the whisper rules (unique live candidate of
		// the actor's realm; ambiguity and absence are one refusal)
		st, err := resolveOwnRef(ctx, d.store, uid, req.ActorRef)
		if err != nil {
			return "", mapSocialErr(err)
		}
		ref, _, rerr := resolveWhisperTarget(ctx, d.store, uid, st.Realm, req.TargetName)
		if rerr != nil {
			return "", runtime.NewError("party: target not found or ambiguous", partyCodeUnavailable)
		}
		target = party.CharRef(ref)
	}
	if target == "" {
		return "", runtime.NewError("party: target required", partyCodeUnavailable)
	}
	res, err := d.svc.Invite(actor, target, req.RequestID)
	if err != nil || res.Code != party.OK {
		return "", partyRPCFail(res, err)
	}
	return partyCommandOut(res)
}

func (d *partyRPCDeps) rpcRespond(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	uid, err := sessionUser(ctx)
	if err != nil {
		return "", err
	}
	var req partyCommandReq
	if err := d.unmarshal(payload, &req); err != nil {
		return "", err
	}
	actor, err := d.actor(ctx, uid, req.ActorRef)
	if err != nil {
		return "", mapSocialErr(err)
	}
	inviteID, ok := partywire.ParseID(req.InviteID)
	if !ok {
		return "", runtime.NewError("party: invite_id required", partyCodeNoInvitation)
	}
	res, err := d.svc.Respond(actor, party.CharRef(req.TargetRef), party.InviteID(inviteID), req.Accept, req.RequestID)
	if err != nil || res.Code != party.OK {
		return "", partyRPCFail(res, err)
	}
	return partyCommandOut(res)
}

func (d *partyRPCDeps) rpcLeave(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	uid, err := sessionUser(ctx)
	if err != nil {
		return "", err
	}
	var req partyCommandReq
	if err := d.unmarshal(payload, &req); err != nil {
		return "", err
	}
	actor, err := d.actor(ctx, uid, req.ActorRef)
	if err != nil {
		return "", mapSocialErr(err)
	}
	res, err := d.svc.Leave(actor, partyBoundID(req.PartyID), req.RequestID)
	if err != nil || res.Code != party.OK {
		return "", partyRPCFail(res, err)
	}
	return partyCommandOut(res)
}

func (d *partyRPCDeps) rpcKick(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	uid, err := sessionUser(ctx)
	if err != nil {
		return "", err
	}
	var req partyCommandReq
	if err := d.unmarshal(payload, &req); err != nil {
		return "", err
	}
	actor, err := d.actor(ctx, uid, req.ActorRef)
	if err != nil {
		return "", mapSocialErr(err)
	}
	res, err := d.svc.Kick(actor, party.CharRef(req.TargetRef), partyBoundID(req.PartyID), req.RequestID)
	if err != nil || res.Code != party.OK {
		return "", partyRPCFail(res, err)
	}
	return partyCommandOut(res)
}

func (d *partyRPCDeps) rpcTransfer(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	uid, err := sessionUser(ctx)
	if err != nil {
		return "", err
	}
	var req partyCommandReq
	if err := d.unmarshal(payload, &req); err != nil {
		return "", err
	}
	actor, err := d.actor(ctx, uid, req.ActorRef)
	if err != nil {
		return "", mapSocialErr(err)
	}
	res, err := d.svc.TransferLeader(actor, party.CharRef(req.TargetRef), partyBoundID(req.PartyID), req.RequestID)
	if err != nil || res.Code != party.OK {
		return "", partyRPCFail(res, err)
	}
	return partyCommandOut(res)
}

// rpcSnapshot returns the wire snapshot for the reconnect pull: the full
// roster + pending invitations (or the explicit partless snapshot with
// the NoPartyID sentinel — never a zero-value message).
func (d *partyRPCDeps) rpcSnapshot(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	uid, err := sessionUser(ctx)
	if err != nil {
		return "", err
	}
	req := struct {
		ActorRef string `json:"actor_ref"`
	}{}
	if payload != "" {
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", errUnmarshal
		}
	}
	if req.ActorRef == "" {
		return "", errUnmarshal
	}
	actor, err := d.actor(ctx, uid, req.ActorRef)
	if err != nil {
		return "", mapSocialErr(err)
	}
	_, wire, err := d.svc.Snapshot(actor)
	if err != nil {
		return "", partyRPCFail(party.Result{}, err)
	}
	out, err := json.Marshal(wire)
	if err != nil {
		return "", errMarshal
	}
	return string(out), nil
}

// partyBoundID parses the optional bound party id ("" or "0" = unbound).
func partyBoundID(s string) party.PartyID {
	id, ok := partywire.ParseID(s)
	if !ok || s == partywire.U64(0) {
		return 0
	}
	return party.PartyID(id)
}
