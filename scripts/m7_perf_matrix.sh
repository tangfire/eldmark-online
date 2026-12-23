#!/usr/bin/env bash
# M7-01 §F: reproducible latest-version load matrix (no Docker required).
# Real UDP bots + in-process zone actor for courtyard/arena/NPC/fortress,
# plus the game-level perf/fault/weak-net scenarios. Writes JSON reports and
# logs under $M7_PERF_OUT (default: migration root test-results/m7-perf/<ts>).
#
# Knobs:
#   M7_PERF_CLIENTS="8 16 32 56 64"   courtyard client ladder
#   M7_PERF_SCENARIOS="arena:32 npc:16 npc:32 fortress:16 fortress:32"
#   M7_PERF_DURATION=5s M7_PERF_WARMUP=2s
# This is a same-process test fixture (bots + zone actor + metrics in one
# Go test process); it is not a production capacity guarantee. TickFire's
# time.Now percentiles and the high-resolution game_tick (QPC/monotonicNanos)
# are reported separately in each JSON.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${M7_PERF_OUT:-$ROOT/../test-results/m7-perf/$(date +%Y%m%d-%H%M%S)}"
DURATION="${M7_PERF_DURATION:-5s}"
WARMUP="${M7_PERF_WARMUP:-2s}"
CLIENTS="${M7_PERF_CLIENTS:-8 16 32 56 64}"
SCENARIOS="${M7_PERF_SCENARIOS:-arena:32 npc:16 npc:32 fortress:16 fortress:32}"
mkdir -p "$OUT"
cd "$ROOT/go-zone-server"

run_load() { # scene clients
  local scene="$1" n="$2" report="$OUT/load_${1}_${2}.json" log="$OUT/load_${1}_${2}.log"
  echo "== load $scene $n clients =="
  go test -count=1 -v -timeout 180s -run '^TestZoneLoad$' ./internal/e2e \
    -load-clients="$n" -load-duration="$DURATION" -load-warmup="$WARMUP" \
    -load-scene="$scene" -load-report="$report" > "$log" 2>&1
  grep -E "high-res game_tick|world:|load .* clients" "$log" | tail -3
}

for n in $CLIENTS; do run_load courtyard "$n"; done
for spec in $SCENARIOS; do
  scene="${spec%%:*}"; n="${spec##*:}"
  run_load "$scene" "$n"
done

echo "== game-level perf scenarios =="
go test -count=1 -v -timeout 180s -run '^TestCombatPerfScenarios$' ./internal/game \
  > "$OUT/F-game-perf-scenarios.log" 2>&1
grep -E "single-tick|batch-100" "$OUT/F-game-perf-scenarios.log" | tail -20

echo "== storage faults + weak-net replay + lifecycle =="
go test -count=1 -v -timeout 180s -run \
  'TestFortressAsyncDelayedStoreTickLatency|TestFortressAsyncSlowStoreDoesNotBlockTick|TestFortressAsyncFailureBackoffAndRecovery|TestFortressAsyncShutdownFlushAndTimeout|TestWeakNetSeededReplayFirstDivergence|TestLongLifecycleBowStatusProjectileBounds' \
  ./internal/game > "$OUT/F-storage-weaknet.log" 2>&1
grep -E "fortress async|weak-net seeded|long lifecycle" "$OUT/F-storage-weaknet.log" | tail -10

echo "M7_PERF_OK reports=$OUT"
