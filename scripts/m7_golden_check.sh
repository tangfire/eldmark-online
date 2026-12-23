#!/usr/bin/env bash
# M7-01 §H: deterministic golden-vector regression gate across both modules.
# Fails on any test failure or if no golden test actually ran.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/m7_golden.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT
count=0
run() { # label dir regex pkg...
  local label="$1" dir="$2" pattern="$3"; shift 3
  local log="$TMP/$label.log"
  echo "== $label =="
  (cd "$ROOT/$dir" && go test -count=1 -v -timeout 180s -run "$pattern" "$@") > "$log" 2>&1 || {
    echo "FAILED $label"; cat "$log"; exit 1;
  }
  if grep -q "no tests to run" "$log"; then echo "FAILED $label: zero tests"; exit 1; fi
  local n
  n="$(grep -c -- "--- PASS:" "$log" || true)"
  if [ "$n" -eq 0 ]; then echo "FAILED $label: no PASS lines"; cat "$log"; exit 1; fi
  count=$((count + n))
  grep -- "--- PASS:" "$log" | sed 's/^/  /'
}

run "zone-game-goldens" go-zone-server 'Golden|Vector|TestPlayerCombatTraceParity' ./internal/game
run "zone-combatsnap-goldens" go-zone-server 'Golden|Vector' ./internal/combatsnap
run "zone-reward-goldens" go-zone-server 'Golden|Vector' ./internal/reward
run "zone-fortressstore-goldens" go-zone-server 'Golden|Vector' ./internal/fortressstore
run "zone-auth-control-goldens" go-zone-server 'Golden|Vector' ./internal/auth ./internal/control
run "nakama-goldens" nakama-server 'Golden|Vector' .
run "nakama-partywire-goldens" nakama-server 'Golden|Vector' ./internal/partywire
echo "M7_GOLDEN_OK passed=$count"
