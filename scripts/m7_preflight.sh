#!/usr/bin/env bash
# M7-01 §H: read-only clean-environment preflight. Never installs, downloads,
# starts services or prints secret values. Exit 0 = required items present.
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GRAPHICS=0
for arg in "$@"; do
  case "$arg" in
    --graphics) GRAPHICS=1 ;;
    --root=*) ROOT="${arg#--root=}" ;;
    *) echo "usage: $0 [--graphics] [--root=<dir>]" >&2; exit 2 ;;
  esac
done
miss=0
warn=0
ok() { echo "OK   $*"; }
miss_() { echo "MISS $*"; miss=1; }
warn_() { echo "WARN $*"; warn=1; }

echo "== m7_preflight root=$ROOT =="
for f in \
  .gitattributes README.md \
  scripts/m6_4_demo.sh scripts/m6_4_demo.ps1 scripts/m7_perf_matrix.sh \
  scripts/m7_golden_check.sh scripts/m7_real_nakama_e2e.sh scripts/m7_real_nakama_probe.py \
  scripts/prepare_terrain3d.sh scripts/m7_godot_full_regression.sh \
  godot-client/addons/terrain_3d/terrain3d_bins.sha256 \
  godot-client/addons/terrain_3d/plugin.cfg godot-client/addons/terrain_3d/terrain.gdextension \
  testdata/fortress_state_v1.json testdata/combat_snapshot_v1.json testdata/consume_item_v1.json \
  testdata/kill_rewards_v1.json testdata/party_status_v1.json \
  architecture/PLAYER_COMBAT.md architecture/PLAYER_COMBAT_ACCEPTANCE.md \
  architecture/SIMULATION.md architecture/M6_4_SOURCE_READING_CN.md \
  M7_CAREER_DELIVERY_CN.md M7_01_SOURCE_READING_CN.md M7_MAIN_INTEGRATION_PLAN.md \
  TICKFIRE_GAP_APPENDIX_M7.md INTERVIEW_GUIDE.md \
  go-zone-server/go.mod go-zone-server/cmd/go-zone/main.go \
  nakama-server/go.mod nakama-server/main.go nakama-server/fortress_state.go \
  go-zone-server/internal/fortressstore/nakama.go; do
  [ -f "$ROOT/$f" ] && ok "$f" || miss_ "$f"
done

echo "-- deterministic LF policy --"
if command -v git >/dev/null 2>&1 && git -C "$ROOT" rev-parse --git-dir >/dev/null 2>&1; then
  for f in testdata/party_status_v1.json testdata/kill_rewards_v1.json \
           go-zone-server/internal/game/testdata/damage_formula_vectors.json \
           scripts/m6_4_demo.sh scripts/m7_real_nakama_e2e.sh; do
    attr="$(git -C "$ROOT" check-attr eol -- "$f" 2>/dev/null || true)"
    case "$attr" in *"eol: lf"*) ok "attr $f -> lf" ;; *) miss_ "attr $f -> $attr" ;; esac
  done
else
  warn_ "not a git worktree; attribute check skipped"
fi
for f in testdata/party_status_v1.json testdata/kill_rewards_v1.json \
         go-zone-server/internal/game/testdata/damage_formula_vectors.json \
         go-zone-server/internal/game/testdata/vado_gris_collision.json \
         scripts/m6_4_demo.sh scripts/m7_real_nakama_e2e.sh; do
  if [ -f "$ROOT/$f" ]; then
    cr="$(tr -cd '\r' < "$ROOT/$f" | wc -c | tr -d ' ')"
    [ "$cr" = "0" ] && ok "LF bytes $f" || miss_ "CRLF bytes=$cr in $f"
  fi
done

echo "-- tools / dependencies (read-only) --"
command -v go >/dev/null 2>&1 && ok "go $(go version | awk '{print $3}')" || miss_ "go not found"
command -v bash >/dev/null 2>&1 && ok "bash" || miss_ "bash not found"
command -v python >/dev/null 2>&1 && ok "python" || warn_ "python not found (perf compare/probe scripts need it)"
[ -d "$ROOT/nakama-server/vendor" ] && ok "nakama-server/vendor (-mod=vendor)" || miss_ "nakama-server/vendor"
[ -f "$ROOT/go-zone-server/go.sum" ] && ok "go-zone-server/go.sum" || warn_ "go-zone-server/go.sum"
if command -v godot >/dev/null 2>&1 || [ -x "$ROOT/../.tools/Godot_v4.7.2-stable_win64_console.exe" ] || [ -n "${GODOT:-}" ]; then
  ok "Godot 4.7.2 available (headless suites)"
else
  if [ "$GRAPHICS" = "1" ]; then miss_ "Godot not found (--graphics requires Godot 4.7.2)"; else warn_ "Godot not found (only headless/graphical suites require it; Go demo does not)"; fi
fi

echo "-- Terrain3D native dependencies (1.0.2, not committed; see terrain3d_bins.sha256) --"
if [ -f "$ROOT/scripts/prepare_terrain3d.sh" ] && [ -f "$ROOT/godot-client/addons/terrain_3d/terrain3d_bins.sha256" ]; then
  T3D_OUT="$(bash "$ROOT/scripts/prepare_terrain3d.sh" --check --root="$ROOT" 2>&1)"
  T3D_RC=$?
  if [ "$T3D_RC" -eq 0 ]; then
    ok "$(printf '%s\n' "$T3D_OUT" | tail -1)"
  else
    T3D_MSG="$(printf '%s\n' "$T3D_OUT" | head -2 | tr '\n' ' ')"
    if [ "$GRAPHICS" = "1" ]; then
      miss_ "Terrain3D native deps missing/invalid: $T3D_MSG"
    else
      warn_ "Terrain3D native deps missing/invalid (Godot/terrain BLOCKED; offline Go demo unaffected): $T3D_MSG"
    fi
    note_() { :; }
    echo "     prepare: bash scripts/prepare_terrain3d.sh --source=<extracted Terrain3D 1.0.2-stable dir>"
  fi
else
  miss_ "Terrain3D manifest or prepare_terrain3d.sh missing"
fi

echo "-- required regression anchors --"
for needle in \
  "TestFortressAsyncSlowStoreDoesNotBlockTick:go-zone-server/internal/game/fortress_persistence_async_test.go" \
  "TestConsistencyIdempotencyParameterMismatchRejected:nakama-server/consistency_c_test.go" \
  "TestOldSaveCompatibilityM7:nakama-server/old_save_m7_test.go" \
  "TestFortressStateGoldenVector:nakama-server/fortress_state_test.go" \
  "TestZoneProcessFortressNakamaStorageWriteAndRestart:go-zone-server/internal/e2e/fortress_nakama_proc_test.go" \
  "test_skill_status_hit_ids_and_weapon_loadout_bridge:godot-client/tests/test_go_combat_d.gd" \
  "TestFortressFileBackupRestoreDrill:go-zone-server/internal/game/fortress_backup_restore_test.go"; do
  name="${needle%%:*}"; file="${needle#*:}"
  if grep -q "$name" "$ROOT/$file" 2>/dev/null; then ok "$name"; else miss_ "$name in $file"; fi
done

echo "-- docker (optional, never started) --"
if command -v docker >/dev/null 2>&1; then
  if timeout 5 docker info >/dev/null 2>&1; then ok "docker responsive (real E2E can run)"
  else warn_ "docker CLI present but daemon unresponsive/timeout (real container tests BLOCKED)"; fi
else
  warn_ "docker CLI not found (real container tests BLOCKED)"
fi

echo "== result: miss=$miss warn=$warn graphics=$GRAPHICS =="
[ "$miss" = "0" ]
