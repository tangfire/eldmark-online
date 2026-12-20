package game

import (
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

// M6-2A §1.6 (SOCIAL_MIGRATION §5 gap2) / M6-2C-05 item17: a SPAWN event
// must carry the spawned body's REALM. The client reads it at
// go_protocol.gd (SPAWN offset18) to build SocialTarget — with a zero
// realm every Go-zone player is untargetable, so the friend-menu party
// invite can never open for them. The self flag is NOT tested here: the
// tickfire actor sets SpawnFlagSelf per recipient in enqueueEvent.
func TestSpawnEventCarriesRealm(t *testing.T) {
	w := NewWorld(DefaultArena())
	ana := w.SpawnPlayer("ana", 1, Vec3{0, 0, 0}, 0, 7)
	if ana.Side != 1 {
		t.Fatalf("fixture side = %d, want1", ana.Side)
	}
	bodies := w.DrainEvents()
	var spawn *EventBody
	for i := range bodies {
		if bodies[i].Kind == protocol.EventSpawn && bodies[i].Target == ana.NetID {
			spawn = &bodies[i]
			break
		}
	}
	if spawn == nil {
		t.Fatalf("no SPAWN queued for the new player (bodies=%d)", len(bodies))
	}
	ev := eventFromBody(*spawn)
	if ev.Realm != 1 {
		t.Errorf("SPAWN event realm = %d, want1 (the verified side of the spawned body)", ev.Realm)
	}
}
