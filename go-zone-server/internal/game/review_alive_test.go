package game

import "testing"

func TestReviewAliveAccounting(t *testing.T) {
	w := npcTestWorld()
	def := BanditSwordsman()
	def.RespawnTicks = 240
	npc := w.SpawnNpc("Bandit", def, onPlateau(0, 0), 0, 100)
	player := w.SpawnPlayer("P1", 1, onPlateau(0, -10), 0, 101)
	w.Step(499, map[uint16]Input{})
	if w.LiveNpcs() != 1 {
		t.Fatal("expected one NPC before death")
	}
	npc.Health = 1
	w.applyHit(player, npc, LightCombo[0], 500)
	if !npc.Dead {
		t.Fatal("setup failed")
	}
	for tick := uint32(500); tick <= 740; tick++ {
		w.Step(tick, map[uint16]Input{})
		if tick == 500 || tick == 739 || tick == 740 {
			t.Logf("tick=%d dead=%v live_npcs=%d engaged=%d", tick, npc.Dead, w.LiveNpcs(), w.LiveNpcsEngaged())
			if npc.Dead && w.LiveNpcs() != 0 {
				t.Error("corpse counted as alive")
			}
			if tick == 740 && (npc.Dead || w.LiveNpcs() != 1) {
				t.Error("respawn not reflected")
			}
		}
	}
}
