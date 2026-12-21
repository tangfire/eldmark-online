package main

import (
	"context"
	"fmt"
	"testing"

	"github.com/heroiclabs/nakama-project-template/internal/party"
)

// M6-2C-06 §1.1 (independent review finding): a delayed command from the
// OLD socket must not replace or consume a share offer after the
// character has rebound to a NEW session — only the current binding may
// change share state (the same rule the party core's guard applies to
// every gameplay command). The current socket stays fully functional.
func TestReview06ShareRebind(t *testing.T) {
	for _, op := range []string{"offer", "accept", "decline"} {
		t.Run(op, func(t *testing.T) {
			f := newShareFixture(t)
			const q = "ford_captain_felled"
			f.holdQuest(t, "u-alice", "char-alice", q)
			send := func(sid string) (string, int) {
				return f.callShare(t, rpcIDQuestShareOffer, "u-alice", sid, fmt.Sprintf(`{"actor_ref":%q,"quest_id":%q}`, f.alice.CharRef, q))
			}
			if op == "offer" {
				f.sessions.Bind("u-alice", party.CharRef(f.alice.CharRef), "alice-new")
				_, oldCode := send("sock-alice")
				_, active := f.board.SenderOffer(f.alice.CharRef)
				n := f.stream.sendCalls()
				_, newCode := send("alice-new")
				if oldCode == 0 || active || n != 0 || newCode != 0 {
					t.Fatalf("late offer code=%d active=%v pushes=%d; current socket code=%d", oldCode, active, n, newCode)
				}
				return
			}
			out, code := send("sock-alice")
			if code != 0 {
				t.Fatal("setup", code)
			}
			offer := mustOffer(t, out)
			f.sessions.Bind("u-bob", party.CharRef(f.bob.CharRef), "bob-new")
			answer := func(sid string, accept bool) int {
				_, code := f.callShare(t, rpcIDQuestShareRespond, "u-bob", sid, fmt.Sprintf(`{"actor_ref":%q,"offer_id":%q,"accept":%t}`, f.bob.CharRef, offer.OfferID, accept))
				return code
			}
			oldCode := answer("sock-bob", op == "accept")
			state, ok, err := peekCharacter(context.Background(), f.store, "u-bob", "char-bob")
			if err != nil || !ok {
				t.Fatal("storage", err)
			}
			record, live := f.board.Live(offer.OfferID)
			active := state.Quests.IsActive(q)
			count := len(record.Responded)
			newCode := answer("bob-new", true)
			if oldCode == 0 || !live || count != 0 || active || newCode != 0 {
				t.Fatalf("late %s code=%d recorded=%d questActive=%v; current accept code=%d", op, oldCode, count, active, newCode)
			}
		})
	}
}
