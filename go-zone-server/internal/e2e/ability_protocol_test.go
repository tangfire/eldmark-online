package e2e

import (
	"testing"
	"time"

	"github.com/tangfire/tickfire/protocol"
)

// M6-4 §H real-UDP acceptance for a melee ability: the default sword_shield
// bot presses ABILITY_1 (shield_bash) at its spawn next to the training
// dummy; the zone resolves the 6-tick active window and reports the 60 blunt
// unblockable HIT (ability attack id 16390) on the wire.
func TestShieldBashProtocol(t *testing.T) {
	fx := startZoneWith(t, nil)
	a, _, snapA, ownID := join(t, fx, "char-bash", "Basher")
	var dummyID uint16
	for _, e := range snapA.Entities {
		if e.Flags&protocol.EntFlagPlayer == 0 {
			dummyID = e.NetID
		}
	}
	if dummyID == 0 {
		t.Fatal("dummy missing from snapshot")
	}
	pressStart := uint32(0)
	var hit protocol.Event
	events, _ := driveRichBot(t, a, dummyID, 3*time.Second,
		func(snap protocol.Snapshot, _ protocol.EntityRecord, _ bool) botInput {
			if pressStart == 0 {
				pressStart = snap.ServerTick
			}
			btn := uint16(0)
			if snap.ServerTick <= pressStart+2 {
				btn = protocol.BtnAbility1
			}
			return botInput{buttons: btn}
		},
		func(_ protocol.Snapshot, evs []protocol.Event) bool {
			for _, ev := range evs {
				if ev.Kind == protocol.EventHit && ev.Attacker == ownID && ev.Target == dummyID {
					hit = ev
					return true
				}
			}
			return false
		})
	if hit.Kind == 0 {
		t.Fatalf("no shield_bash HIT observed; events=%+v", events)
	}
	if hit.AttackID != 16390 || hit.Amount != 60 || hit.DamageType != 2 || hit.HitFlags != 0 {
		t.Fatalf("shield_bash protocol hit = %+v, want 60 blunt attack 16390", hit)
	}
	t.Logf("shield_bash protocol: press=%d hitTick=%d amount=%d attack=%d", pressStart, hit.Tick, hit.Amount, hit.AttackID)
}
