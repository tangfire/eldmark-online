package main

// Quest share RPCs (M6-2C-NIGHT-02 N — social.md §3.3): an active
// member offers a quest to the eligible members of their party in the
// same zone; each recipient actively accepts (starting at stage0 on
// THEIR OWN progress, via the existing OCC character mutation) or
// declines. Requests carry only refs and the offer id — the session
// proves WHO (sessionUser + resolveOwnRef), the generation comes from
// the session registry, and no account id or internal state leaves the
// server.
//
// Independence from kill progress (proven in the tests): sharing a
// quest touches only the accept path — the kill/progress_event pipeline
// never sees an offer, and an offer never advances a kill counter.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"github.com/heroiclabs/nakama-project-template/internal/party"
	"github.com/heroiclabs/nakama-project-template/internal/partyapp"
	"github.com/heroiclabs/nakama-project-template/internal/partywire"
)

// RPC ids.
const (
	rpcIDQuestShareOffer   = "quest_share_offer"
	rpcIDQuestShareRespond = "quest_share_respond"
)

// Wire error codes (share range:90-99).
const (
	shareCodeNotFound     = 90
	shareCodeExpired      = 91
	shareCodeResponded    = 92
	shareCodeWrongZone    = 93
	shareCodeNotInParty   = 94
	shareCodeRateLimited  = 95
	shareCodeStaleSession = 96
	shareCodeFailed       = 99
)

// questShareDeps is what the two handlers share.
type questShareDeps struct {
	svc      *partyapp.Service
	sessions *sessionRegistry
	store    socialIO
	push     *streamPush
	board    *QuestShareBoard
}

type questShareOfferReq struct {
	ActorRef string `json:"actor_ref"`
	QuestID  string `json:"quest_id"`
}

type questShareRespondReq struct {
	ActorRef string `json:"actor_ref"`
	OfferID  string `json:"offer_id"`
	Accept   bool   `json:"accept"`
}

type questShareResp struct {
	OK      bool   `json:"ok"`
	OfferID string `json:"offer_id,omitempty"`
}

func questShareErr(err error) error {
	// Every message a player can see is Spanish (M6-2C-03 §3: the
	// share UI speaks Spanish end to end); the CODES are the contract.
	if errors.Is(err, partyapp.ErrWrongSession) {
		// M6-2C-06 §1.1: a connection that no longer holds the character
		// (reconnect/takeover) may never change share state
		return runtime.NewError("La conexión ha cambiado; vuelve a intentarlo.", shareCodeStaleSession)
	}
	switch err {
	case ErrQuestNotFound:
		return runtime.NewError("Misión no encontrada.", 5)
	case ErrQuestActive:
		return runtime.NewError("Esa misión ya está activa.", 9)
	case ErrQuestCompleted:
		return runtime.NewError("Esa misión ya está completada.", 9)
	case ErrQuestPrereq:
		return runtime.NewError("Misión bloqueada: completa antes la anterior.", 9)
	case ErrQuestNotActive:
		return runtime.NewError("No tienes ninguna misión activa.", 9)
	case ErrShareOfferNotFound:
		return runtime.NewError("La oferta de misión ya no existe.", shareCodeNotFound)
	case ErrShareOfferExpired:
		return runtime.NewError("La oferta de misión ha expirado.", shareCodeExpired)
	case ErrShareAlreadyResponded:
		return runtime.NewError("Ya has respondido a esta oferta.", shareCodeResponded)
	case ErrShareWrongZone:
		return runtime.NewError("No estás en la zona de esta oferta.", shareCodeWrongZone)
	case ErrShareNotInParty:
		return runtime.NewError("No estás en un grupo.", shareCodeNotInParty)
	case ErrShareRateLimited:
		return runtime.NewError("Espera un poco antes de ofrecer otra misión.", shareCodeRateLimited)
	default:
		return runtime.NewError("No se pudo compartir la misión; inténtalo de nuevo.", shareCodeFailed)
	}
}

// shareActor resolves the session's character with its issued generation
// and returns the legacy character id (the OCC storage key).
func (d *questShareDeps) shareActor(ctx context.Context, uid, actorRef string) (partyapp.Actor, string, error) {
	st, err := resolveOwnRef(ctx, d.store, uid, actorRef)
	if err != nil {
		return partyapp.Actor{}, "", err
	}
	sessionID, _ := ctx.Value(runtime.RUNTIME_CTX_SESSION_ID).(string)
	ref := party.CharRef(st.CharRef)
	return partyapp.Actor{
		User: uid, Ref: ref,
		Gen: d.sessions.ActorGen(ref, sessionID),
	}, st.CharacterID, nil
}

// shareFromName resolves the sender's DISPLAY name for the prompt; the
// CharRef is only the fallback when the name cannot be resolved (the
// prompt prefers the name, identity stays the CharRef — M6-2C-06 §2.4).
func (d *questShareDeps) shareFromName(ctx context.Context, uid, charID string,
	ref party.CharRef) string {
	if st, found, err := peekCharacter(ctx, d.store, uid, charID); err == nil &&
		found && st != nil && st.Name != "" {
		return st.Name
	}
	return string(ref)
}

// currentSession refuses a command whose session generation is not the
// character's CURRENT one: after a reconnect or takeover the registry
// maps only the new binding to the current generation, so the old
// socket's ActorGen is 0 (or a stale number). The same rule the party
// core's guard applies to every gameplay command (M6-2C-06 §1.1).
func (d *questShareDeps) currentSession(a partyapp.Actor) error {
	if a.Gen == 0 || a.Gen != d.sessions.Gen(a.Ref) {
		return partyapp.ErrWrongSession
	}
	return nil
}

// sharePartyMembers loads the roster with each member's zone and quest
// state: the RESPONDER's state is the live OCC object (passed in as
// responderState, only non-nil for the responder); other members' states
// are read-only copies (the board only reads the responder's).
func (d *questShareDeps) sharePartyMembers(ctx context.Context, ps party.PartySnapshot,
	responderRef party.CharRef, responderState *QuestProgress) ([]ShareMember, error) {
	members := make([]ShareMember, 0, len(ps.Members))
	for _, m := range ps.Members {
		rec := chatPresenceOf(string(m.CharRef))
		zone := ""
		if rec != nil {
			zone = rec.ZoneID
		}
		sm := ShareMember{Ref: string(m.CharRef), Zone: zone}
		if m.CharRef == responderRef && responderState != nil {
			sm.Quests = responderState
		} else {
			// read-only view for everyone else (Offer's CanAccept reads
			// each member's state; Respond only ever reads the responder's)
			user, char, ok, err := ResolveCharRef(ctx, d.store, string(m.CharRef))
			if err != nil {
				return nil, err
			}
			if ok {
				st, found, err := peekCharacter(ctx, d.store, user, char)
				if err != nil {
					return nil, err
				}
				if found {
					sm.Quests = &st.Quests
				}
			}
		}
		members = append(members, sm)
	}
	return members, nil
}

// shareExpiryHook is the sweep callback that expires offers and pushes
// the cancellation to their recipients plus the sender (wired once onto
// Service.AddSweepHook — the ONE lifecycle driver).
func shareExpiryHook(push *streamPush, board *QuestShareBoard) func(now time.Time) {
	return func(now time.Time) {
		for _, o := range board.Expire(now.Unix()) {
			recips := make([]party.CharRef, 0, len(o.Recipients)+1)
			seen := map[party.CharRef]bool{}
			for _, r := range o.Recipients {
				ref := party.CharRef(r)
				if !seen[ref] {
					seen[ref] = true
					recips = append(recips, ref)
				}
			}
			if !seen[party.CharRef(o.From)] {
				recips = append(recips, party.CharRef(o.From))
			}
			wire, err := partywire.Marshal(partywire.QuestShareOfferCancelledMsg{
				Type:    partywire.TypeShareOfferCancelled,
				OfferID: o.OfferID, Reason: "expired",
			})
			if err == nil {
				push.Send(recips, wire)
			}
		}
	}
}

// questShareRPCHandlers builds the two handlers over the shared deps.
func questShareRPCHandlers(d *questShareDeps) map[string]nakamaRpcFunc {
	return map[string]nakamaRpcFunc{
		rpcIDQuestShareOffer:   d.rpcOffer,
		rpcIDQuestShareRespond: d.rpcRespond,
	}
}

func (d *questShareDeps) rpcOffer(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	uid, err := sessionUser(ctx)
	if err != nil {
		return "", err
	}
	req := questShareOfferReq{}
	if payload == "" {
		return "", errUnmarshal
	}
	if err := json.Unmarshal([]byte(payload), &req); err != nil {
		return "", errUnmarshal
	}
	actor, charID, err := d.shareActor(ctx, uid, req.ActorRef)
	if err != nil {
		return "", mapSocialErr(err)
	}
	if err := d.currentSession(actor); err != nil {
		return "", questShareErr(err)
	}
	ps, ok := d.svc.PartyOf(actor.Ref)
	if !ok {
		return "", runtime.NewError("No estás en un grupo.", shareCodeNotInParty)
	}
	rec := chatPresenceOf(string(actor.Ref))
	if rec == nil {
		return "", runtime.NewError("No estás en el mundo.", 9)
	}
	members, err := d.sharePartyMembers(ctx, ps, actor.Ref, nil)
	if err != nil {
		return "", runtime.NewError("No se pudo consultar el grupo; inténtalo de nuevo.", shareCodeFailed)
	}
	// slow reads done: a takeover that landed meanwhile invalidates this
	// command before it can create an offer or spend the cooldown
	if err := d.currentSession(actor); err != nil {
		return "", questShareErr(err)
	}
	// Pre-read the sender's live offer: a NEW offer supersedes it, and
	// the old id must be CANCELLED for its recipients — the board
	// deletes it silently, which would leave their prompts lingering
	// until the local TTL (M6-2C-03 §3).
	old, hadOld := d.board.SenderOffer(string(actor.Ref))
	offer, recipients, err := d.board.Offer(string(actor.Ref), req.QuestID,
		rec.ZoneID, members, ps.ID, nowTick())
	if err != nil {
		return "", questShareErr(err)
	}
	// push the offer prompt to the eligible members (explicit list —
	// never a broadcast; an empty list simply pushes nothing)
	if len(recipients) > 0 {
		msg := partywire.QuestShareOfferMsg{
			Type: partywire.TypeShareOffer, OfferID: offer.OfferID,
			QuestID: offer.QuestID, From: string(actor.Ref),
			FromName: d.shareFromName(ctx, uid, charID, actor.Ref),
			TTL:      int(offer.ExpiresAt - nowTick()),
		}
		if def, ok := questDef(offer.QuestID); ok {
			msg.Title = def.Title // the prompt shows a title, never a raw id
		}
		if wire, err := partywire.Marshal(msg); err == nil {
			refs := make([]party.CharRef, 0, len(recipients))
			for _, r := range recipients {
				refs = append(refs, party.CharRef(r))
			}
			d.push.Send(refs, wire)
		}
	}
	// the superseded id dies with an explicit cancellation (reason
	// "superseded"): never a silent delete under a live prompt
	if hadOld && old.OfferID != offer.OfferID {
		if wire, werr := partywire.Marshal(partywire.QuestShareOfferCancelledMsg{
			Type:    partywire.TypeShareOfferCancelled,
			OfferID: old.OfferID, Reason: "superseded",
		}); werr == nil {
			seen := map[string]bool{}
			refs := make([]party.CharRef, 0, len(old.Recipients))
			for _, r := range old.Recipients {
				if r != "" && !seen[r] {
					seen[r] = true
					refs = append(refs, party.CharRef(r))
				}
			}
			if len(refs) > 0 {
				d.push.Send(refs, wire)
			}
		}
	}
	out, err := json.Marshal(questShareResp{OK: true, OfferID: offer.OfferID})
	if err != nil {
		return "", errMarshal
	}
	return string(out), nil
}

func (d *questShareDeps) rpcRespond(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	uid, err := sessionUser(ctx)
	if err != nil {
		return "", err
	}
	req := questShareRespondReq{}
	if payload == "" {
		return "", errUnmarshal
	}
	if err := json.Unmarshal([]byte(payload), &req); err != nil {
		return "", errUnmarshal
	}
	actor, charID, err := d.shareActor(ctx, uid, req.ActorRef)
	if err != nil {
		return "", mapSocialErr(err)
	}
	if err := d.currentSession(actor); err != nil {
		return "", questShareErr(err)
	}
	rec := chatPresenceOf(string(actor.Ref))
	if rec == nil {
		return "", runtime.NewError("No estás en el mundo.", 9)
	}
	ps, ok := d.svc.PartyOf(actor.Ref)
	if !ok {
		// the responder left their party: the membership check inside
		// Respond would fail anyway — answer with the original copy
		return "", runtime.NewError("No estás en un grupo.", shareCodeNotInParty)
	}
	if !req.Accept {
		// decline persists NOTHING: there is no write gap to bridge, so
		// Decline's own lock is the whole transaction (it refuses a
		// concurrent in-flight accept by the same responder). The
		// original-team relationship is checked first, against the
		// offer the board actually holds.
		if offer, ok := d.board.Live(req.OfferID); ok && ps.ID != offer.PartyID {
			return "", runtime.NewError("No estás en un grupo.", shareCodeNotInParty)
		}
		if _, derr := d.board.Decline(req.OfferID, string(actor.Ref), nowTick()); derr != nil {
			return "", questShareErr(derr)
		}
		out, err := json.Marshal(questShareResp{OK: true, OfferID: req.OfferID})
		if err != nil {
			return "", errMarshal
		}
		return string(out), nil
	}
	// accept: TWO-PHASE answer (M6-2C-03 §2.4) — the board CLAIM is
	// taken before the write and COMMITTED only after the character
	// write lands, so the retryable OCC closure never mutates board
	// state (a version conflict re-runs it cleanly) and a failed write
	// RELEASES the slot so a valid retry is not poisoned with "already
	// answered". The board lock never spans storage IO.
	offer, cerr := d.board.Claim(req.OfferID, string(actor.Ref), nowTick())
	if cerr != nil {
		return "", questShareErr(cerr)
	}
	// original-team relationship (accept): the answer is only valid
	// while the responder is still in the party the offer was made for
	// (leaving and re-forming another party can never consume the offer).
	if ps.ID != offer.PartyID {
		d.board.Release(req.OfferID, string(actor.Ref))
		return "", runtime.NewError("No estás en un grupo.", shareCodeNotInParty)
	}
	// accept: ONE OCC mutation — the quest start is the pure answer
	// computation; the board commit happens only after the write.
	var answerErr error
	_, err = mutateCharacter(ctx, d.store, uid, charID, false,
		func(s *CharacterState) error {
			// re-verify at the write window: a takeover that landed
			// after the entry check must not start the quest
			if cerr := d.currentSession(actor); cerr != nil {
				answerErr = cerr
				return cerr
			}
			members, merr := d.sharePartyMembers(ctx, ps, actor.Ref, &s.Quests)
			if merr != nil {
				answerErr = merr
				return merr
			}
			if aerr := applyAnswer(offer, string(actor.Ref), members, nowTick(), true); aerr != nil {
				answerErr = aerr
				return aerr
			}
			return nil
		})
	if err != nil {
		d.board.Release(req.OfferID, string(actor.Ref))
		if answerErr != nil {
			return "", questShareErr(answerErr)
		}
		// storage failure (version conflict after every attempt, hard
		// error): a retryable99 — the released claim lets it succeed
		return "", questShareErr(err)
	}
	d.board.Confirm(req.OfferID, string(actor.Ref))
	out, err := json.Marshal(questShareResp{OK: true, OfferID: req.OfferID})
	if err != nil {
		return "", errMarshal
	}
	return string(out), nil
}
