package game

import (
	"testing"

	"github.com/tangfire/tickfire/zone"
)

// M6-2A §1: permanent regression for the realm-drift defect independently
// reproduced on ce12495. The SAME account's SAME character (user, cid and
// name all identical) joining two different zones with only the join order
// changed came out with different sides — zone A first → side1, zone B
// second (Boris first) → side2 — because SpawnPlayer assigns sides by
// join order (world.assignRealm). The desired invariant: one character has
// ONE side, whatever the zone and whoever joined first.

// anaIdentity is the fixture identity the E2E uses for the character Ana.
func anaIdentity(zoneID string) zone.Identity {
	return zone.Identity{
		UserID: "u-ana", CharacterID: "char-Ana",
		CharacterName: "Ana", ZoneID: zoneID,
	}
}

func borisIdentity(zoneID string) zone.Identity {
	return zone.Identity{
		UserID: "u-boris", CharacterID: "char-Boris",
		CharacterName: "Boris", ZoneID: zoneID,
	}
}

// joinSide runs the REAL Adapter.Join and returns the entity's side.
func joinSide(t *testing.T, w *World, a *Adapter, who zone.Identity, tick uint32) int {
	t.Helper()
	id, ok := a.Join(tick, who)
	if !ok {
		t.Fatalf("Join(%s) refused", who.CharacterName)
	}
	e := w.Entity(uint16(id))
	if e == nil {
		t.Fatalf("entity for %s not found", who.CharacterName)
	}
	return e.Side
}

func TestSameCharacterKeepsTheSameSideAcrossZonesAndJoinOrder(t *testing.T) {
	// Zone A: Ana is the FIRST joiner (the order that used to grant side1).
	wa := NewWorld(VadoCourtyard())
	aa := NewAdapter(wa, VadoSpawns())
	sideA := joinSide(t, wa, aa, anaIdentity("vado_gris_a"), 100)

	// Zone B: a fresh world (= a second process / restart) where Boris
	// joins first and the SAME Ana joins second — only the order differs.
	wb := NewWorld(VadoCourtyard())
	ab := NewAdapter(wb, VadoSpawns())
	joinSide(t, wb, ab, borisIdentity("vado_gris_b"), 100)
	sideB := joinSide(t, wb, ab, anaIdentity("vado_gris_b"), 101)

	if sideA != sideB {
		t.Fatalf("same character, different join order: zone A (first) side=%d, zone B (second) side=%d — one character must have one side",
			sideA, sideB)
	}

	// Reverse order in a third world: Ana second again must match as well.
	wc := NewWorld(VadoCourtyard())
	ac := NewAdapter(wc, VadoSpawns())
	joinSide(t, wc, ac, borisIdentity("vado_gris_c"), 100)
	sideC := joinSide(t, wc, ac, anaIdentity("vado_gris_c"), 101)
	if sideC != sideA {
		t.Fatalf("reverse order changed the side: first=%d second=%d", sideA, sideC)
	}

	// Restart analog: a brand-new world where Ana is alone again — still
	// the same side (a restart must not re-roll the faction).
	wd := NewWorld(VadoCourtyard())
	ad := NewAdapter(wd, VadoSpawns())
	sideD := joinSide(t, wd, ad, anaIdentity("vado_gris_d"), 100)
	if sideD != sideA {
		t.Fatalf("restart re-rolled the side: before=%d after=%d", sideA, sideD)
	}
}
