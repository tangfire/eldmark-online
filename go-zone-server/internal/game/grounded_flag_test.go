package game

import (
	"testing"

	"github.com/tangfire/tickfire/protocol"
)

// TestEntityRecordGroundedFlag pins M6-1C §2's server half: the shared
// record flags byte carries Eldmark's bit2 = grounded, driven by the real
// simulation — standing sets it, a jump clears it while airborne, landing
// sets it again. The Godot transport maps the bit to FLAG_GROUNDED
// (tests/test_go_transport_snapshot_path.gd), replacing the hardcoded
// standing state that made remote jumps invisible.
func TestEntityRecordGroundedFlag(t *testing.T) {
	arena, err := VadoArena()
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorld(arena)
	// Two players: EntityRecords excludes the RECIPIENT, so a second body
	// must watch the jumper to see its remote record.
	watcher := w.SpawnPlayer("Watcher", 1, Vec3{12, 10.2, -2}, 0, 1)
	p := w.SpawnPlayer("Jumper", 2, Vec3{10, 10.2, -2}, 0, 2)
	id := p.NetID
	_ = watcher

	grounded := func(tick uint32, buttons uint16) bool {
		w.Step(tick, map[uint16]Input{id: {Tick: tick, Buttons: buttons}})
		for _, rec := range w.EntityRecords(watcher.NetID) {
			if rec.NetID == id {
				return rec.Flags&EntFlagGrounded != 0
			}
		}
		t.Fatalf("record for %d missing", id)
		return false
	}

	// Standing: the first step computes the floor contact.
	if !grounded(1, 0) {
		t.Fatal("standing record has no grounded bit")
	}
	// Take off: the bit must clear while airborne...
	airborneSeen := false
	for tick := uint32(2); tick <= 30; tick++ {
		buttons := uint16(0)
		if tick <= 4 {
			buttons = protocol.BtnJump
		}
		if !grounded(tick, buttons) {
			airborneSeen = true
			break
		}
	}
	if !airborneSeen {
		t.Fatal("jump never cleared the grounded bit (remote could not see the takeoff)")
	}
	// ...and be restored after the landing.
	landed := false
	for tick := uint32(31); tick <= 180; tick++ {
		if grounded(tick, 0) {
			landed = true
			break
		}
	}
	if !landed {
		t.Fatal("grounded bit never came back after landing")
	}
}
