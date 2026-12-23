#!/usr/bin/env bash
# M7-02 §C: sharded FULL Godot regression (all test_*.gd, not a filter subset).
# Usage:
#   M7_GODOT_OUT=<dir> [M7_GODOT_SHARDS=8] [M7_GODOT_PARALLEL=4] bash scripts/m7_godot_full_regression.sh
# Each shard runs: godot --headless --path godot-client -s res://tests/run_tests.gd -- --shard=K/N
set -uo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CLIENT="$ROOT/godot-client"
OUT="${M7_GODOT_OUT:?set M7_GODOT_OUT}"
SHARDS="${M7_GODOT_SHARDS:-8}"
PARALLEL="${M7_GODOT_PARALLEL:-4}"
PREFIX="${M7_GODOT_PREFIX:-shard}"
GODOT="${GODOT:-$ROOT/../.tools/Godot_v4.7.2-stable_win64_console.exe}"
PY="$(command -v python || command -v python3 || true)"
[ -x "$GODOT" ] || [ -f "$GODOT" ] || { echo "Godot not found: $GODOT" >&2; exit 2; }
[ -n "$PY" ] || { echo "python required" >&2; exit 2; }
mkdir -p "$OUT"
fail=0
for ((start=1; start<=SHARDS; start+=PARALLEL)); do
  end=$((start + PARALLEL - 1))
  [ "$end" -gt "$SHARDS" ] && end="$SHARDS"
  pids=()
  for ((s=start; s<=end; s++)); do
    (
      "$GODOT" --headless --path "$CLIENT" -s res://tests/run_tests.gd -- --shard="$s/$SHARDS" \
        > "$OUT/$PREFIX-$s-of-$SHARDS.log" 2>&1
      echo "$s $?" > "$OUT/.rc-$PREFIX-$s"
    ) &
    pids+=("$!")
  done
  for pid in "${pids[@]}"; do wait "$pid"; done
  for ((s=start; s<=end; s++)); do
    rc="$(awk '{print $2}' "$OUT/.rc-$PREFIX-$s" 2>/dev/null || echo 1)"
    echo "shard $s/$SHARDS rc=$rc"
    [ "$rc" = "0" ] || fail=1
    rm -f "$OUT/.rc-$PREFIX-$s"
  done
done
"$PY" "$ROOT/scripts/m7_godot_full_summary.py" --dir "$OUT" | tee "$OUT/full-summary.txt"
sum_rc=${PIPESTATUS[0]}
[ "$fail" = "0" ] && [ "$sum_rc" = "0" ]
