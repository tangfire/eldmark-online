#!/bin/bash
# M6-4 shortest reproducible demo (no Docker required).
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
echo "== 1/3 Nakama production handlers (in-memory OCC store) =="
(cd "$ROOT/nakama-server" && go test -count=1 -timeout 120s \
  -run 'TestStarterKit|TestInventory|TestZoneConsume|TestMerchant|TestChainK|TestDailyPeriod|TestQuestPrerequisite|TestQuestDaily|TestCombatSnapshot' .)
echo "== 2/3 Go Zone real UDP protocol + real cmd/go-zone process =="
(cd "$ROOT/go-zone-server" && go test -count=1 -timeout 180s \
  -run 'TestZoneProcessBowDemo|TestPartyBossProtocol|TestConsumeConfirmationProtocol|TestShieldBashProtocol|TestBowQuickAndChargedArrowProtocol|TestPlayerDodgeProtocol|TestCombatSnapshotProtocol' ./internal/e2e)
echo "== 3/3 Go Zone rules/status/fortress persistence/replay/perf =="
(cd "$ROOT/go-zone-server" && go test -count=1 -timeout 180s \
  -run 'TestDodge|TestPlayerCombat|TestDamageFormula|TestStatus|TestBowSlowing|TestShieldBash|TestBowVolley|TestBowEvasive|TestShieldRush|TestShieldWall|TestPotionHealth|TestFortressUnix|TestFortressRecord|TestFortressRestore|TestFortressPersistence|TestFortressConcurrent|TestWeakNetSeededReplay|TestLongLifecycleBowStatus|TestCombatPerfScenarios' ./internal/game)
echo "M6_4_DEMO_OK"
