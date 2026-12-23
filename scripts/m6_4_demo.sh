#!/usr/bin/env bash
# M6-4 / M7 shortest reproducible demo (no Docker required).
# Verifies that every required test actually ran and passed: a zero-match
# `go test -run` filter, a missing fixture or a failing subcommand is fatal.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/m6_4_demo.XXXXXX")"
trap 'rm -rf "$TMP_DIR"' EXIT

if ! command -v go >/dev/null 2>&1; then
  echo "ERROR: go not found in PATH (Go 1.23+ is required)" >&2
  exit 2
fi
echo "Go: $(go version)"
echo "LAYER 1: Nakama RPC production handlers on an IN-MEMORY OCC store (NOT real Nakama/PostgreSQL)."
echo "LAYER 2: real UDP sockets + in-process actor/real cmd/go-zone; party boss settlement uses an HTTP CONTRACT FAKE (NOT real Nakama/PostgreSQL)."
echo "LAYER 3: Go rules/simulation only (no network, no database)."

# run_stage <title> <dir> <logfile> <timeout> <run-regex> <pkg> <required test>...
run_stage() {
  local title="$1" dir="$2" log="$3" timeout="$4" pattern="$5" pkg="$6"
  shift 6
  local required=("$@")
  echo "== $title =="
  local rc=0
  (cd "$ROOT/$dir" && go test -v -count=1 -timeout "$timeout" -run "$pattern" "$pkg") >"$log" 2>&1 || rc=$?
  if [ "$rc" -ne 0 ]; then
    echo "FAILED: $title (go test rc=$rc); full log follows:" >&2
    cat "$log" >&2
    exit "$rc"
  fi
  if grep -Fq "testing: warning: no tests to run" "$log"; then
    echo "FAILED: $title selected zero tests (filter: $pattern)" >&2
    cat "$log" >&2
    exit 1
  fi
  local missing=0
  for name in "${required[@]}"; do
    if grep -Fq -- "--- PASS: $name " "$log"; then
      echo "  PASS $name"
    else
      echo "  MISSING REQUIRED TEST: $name" >&2
      missing=1
    fi
  done
  if [ "$missing" -ne 0 ]; then
    cat "$log" >&2
    exit 1
  fi
  echo "  -- test log lines (verifiable values) --"
  grep -E '^    [A-Za-z0-9_]' "$log" | sed 's/^/  /' || true
  echo "  ($title: ${#required[@]} required tests executed and passed)"
}

run_stage "1/4 Nakama production handlers (IN-MEMORY OCC store)" \
  nakama-server "$TMP_DIR/nakama.log" 180s \
  'TestStarterKit|TestInventory|TestZoneConsume|TestMerchant|TestChainK|TestConsistency|TestFortressState|TestOldSaveCompatibility|TestDailyPeriod|TestQuestPrerequisite|TestQuestDaily|TestCombatSnapshot' \
  . \
  TestStarterKitAndItemDefinitions \
  TestInventoryMoveMergeSplitDestroyEquipUnequip \
  TestInventoryAddCapacityMaxStackAndOldSave \
  TestInventoryOpRPCIdempotencyOCCAndErrors \
  TestZoneConsumeItemIdempotencyConcurrencyAndRollback \
  TestMerchantBuySellBuybackPricesOwnershipAndAudit \
  TestMerchantInsufficientGoldBagFullBuybackLimitAndOCC \
  TestChainKEnterEquipCombatConsumeKillLevelSwitchReconnect \
  TestDailyPeriodBoundary \
  TestQuestPrerequisiteNotMet \
  TestQuestDailyResetAndSnapshot \
  TestCombatSnapshotFromSaveEquipmentAndVersion \
  TestCombatSnapshotAuthIdentityAndOldSave \
  TestCombatSnapshotGoldenVector \
  TestConsistencyIdempotencyParameterMismatchRejected \
  TestConsistencyLostResponseRestartAndQuestDuplicate \
  TestConsistencyMultiCharacterAndSameNameIsolation \
  TestConsistencyConcurrentPurchasesAndIdempotency \
  TestFortressStateGoldenVector \
  TestFortressStateHandlersLoadGetPutVersionConflictAndRestart \
  TestOldSaveCompatibilityM7

run_stage "2/4 Go Zone real UDP protocol + real cmd/go-zone process" \
  go-zone-server "$TMP_DIR/e2e.log" 240s \
  'TestZoneProcessBowDemo|TestPartyBossProtocol|TestConsumeConfirmationProtocol|TestShieldBashProtocol|TestBowQuickAndChargedArrowProtocol|TestPlayerDodgeProtocol|TestCombatSnapshotProtocol|TestZoneProcessFortressNakamaStorageWriteAndRestart' \
  ./internal/e2e \
  TestZoneProcessBowDemo \
  TestPartyBossProtocolSwordBowReconnectSecondLifeAndDefaultControl \
  TestConsumeConfirmationProtocolAcceptedAndRollbackRetry \
  TestShieldBashProtocol \
  TestBowQuickAndChargedArrowProtocol \
  TestPlayerDodgeProtocol \
  TestCombatSnapshotProtocolJoinRefreshAndIsolation \
  TestZoneProcessFortressNakamaStorageWriteAndRestart

run_stage "3/4 Go Zone rules/status/fortress persistence/replay/perf" \
  go-zone-server "$TMP_DIR/game.log" 240s \
  'TestDodge|TestPlayerCombat|TestDamageFormula|TestStatus|TestBowSlowing|TestShieldBash|TestBowVolley|TestBowEvasive|TestShieldRush|TestShieldWall|TestPotionHealth|TestConsumeSnapshot|TestConsumeDisconnect|TestFortressUnix|TestFortressRecord|TestFortressRestore|TestFortressPersistence|TestFortressConcurrent|TestFortressAsync|TestFortressFileBackupRestoreDrill|TestWeakNetSeededReplay|TestLongLifecycleBowStatus|TestCombatPerfScenarios' \
  ./internal/game \
  TestDodgeGoldenTimingDirectionAndStamina \
  TestDodgeStaminaExhaustionAndCancelIntoAttack \
  TestDodgeInputBufferRetryAndExpiry \
  TestDodgeIFramesAgainstHitsAndAttackStaysAlive \
  TestDodgeMovementDistanceAndCollision \
  TestPlayerCombatGoldenCatalog \
  TestPlayerCombatTraceParity \
  TestDamageFormulaGoldenVectors \
  TestStatusSlowRootRealMovementAndExpiry \
  TestStatusStackingRefreshStrongestAndMaxEffects \
  TestStatusPulsesBleedHealDeathCleanupAndForgetAuthor \
  TestStatusDamageModifiersLifestealAndUnstoppable \
  TestStatusSamplesImmutableAndExplicitUnknown \
  TestStatusGoldenVector \
  TestBowSlowingShotRealInputSlowMovementExpiryAndCooldown \
  TestShieldBashUnblockableStunMultiTargetAndCooldown \
  TestBowVolleyFanSpreadSingleSettleAndCooldown \
  TestBowEvasiveShotBackwardDashProjectileAndWallStop \
  TestShieldRushDashStaggerKnockbackHyperArmorWallAndCooldown \
  TestShieldWallBlocksArrowsHeadOnFrontalOnlyAndReleaseCooldown \
  TestPotionHealthRealHealAndInterruptBeforeCommit \
  TestConsumeSnapshotOutOfOrderAndRevisionFloor \
  TestConsumeDisconnectZoneSwitchCleanup \
  TestFortressUnixTickConversions \
  TestFortressRecordRoundTripAllPhasesAndInvalid \
  TestFortressRestoreRebuildsGuardsNoOldIdsAndCaptainDeadlines \
  TestFortressPersistenceFirstBootCadenceFlushAndFaults \
  TestFortressPersistenceRestartDoesNotRegiftCycle \
  TestFortressConcurrentAndStaleWriterAndFileStore \
  TestFortressAsyncSlowStoreDoesNotBlockTick \
  TestFortressAsyncDelayedStoreTickLatency \
  TestFortressAsyncFailureBackoffAndRecovery \
  TestFortressAsyncStaleAckIsolationAndCoalescing \
  TestFortressAsyncAmbiguousCommitRecoversWithoutOverwrite \
  TestFortressAsyncQueueBackpressureAndMultiFortress \
  TestFortressAsyncShutdownFlushAndTimeout \
  TestFortressFileBackupRestoreDrill \
  TestWeakNetSeededReplayFirstDivergence \
  TestLongLifecycleBowStatusProjectileBounds \
  TestCombatPerfScenarios

run_stage "4/4 Go Zone fortress Nakama store client (HTTP contract fake)" \
  go-zone-server "$TMP_DIR/fortressstore.log" 120s \
  'TestFortressStore|TestNakamaStore' \
  ./internal/fortressstore \
  TestFortressStoreGoldenVector \
  TestNakamaStoreContractConflictRestartAndErrors \
  TestNakamaStoreWithFortressPersistenceAsyncAndRestart

echo "M6_4_DEMO_OK"
