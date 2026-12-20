#!/usr/bin/env bash
# M6-2C-NIGHT-02 R — machine preflight: READ-ONLY checks of what a
# clean checkout needs to run. Never installs, never downloads, never
# prints a secret VALUE (only variable NAMES), never starts a service.
#
# Usage:
#   bash scripts/m6_preflight.sh                # this checkout
#   bash scripts/m6_preflight.sh --root=<dir>   # against another root
#                                               # (the missing-branch
#                                               #  drill uses a temp dir)
# Exit:0 = every REQUIRED item present;1 = something required is missing;
#       missing-but-optional items are warnings only.
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
for arg in "$@"; do
  case "$arg" in
    --root=*) ROOT="${arg#--root=}" ;;
  esac
done
miss=0; warn=0
ok()   { echo "OK   $*"; }
miss_(){ echo "MISS $*"; miss=1; }
warn_(){ echo "WARN $*"; warn=1; }
note(){ echo "     $*"; }

echo "== m6_preflight root=$ROOT =="

echo "-- required files --"
[ -f "$ROOT/go-zone-server/go.mod" ] && ok "go-zone-server/go.mod" || miss_ "go-zone-server/go.mod"
[ -f "$ROOT/nakama-server/go.mod" ] && ok "nakama-server/go.mod" || miss_ "nakama-server/go.mod"
[ -f "$ROOT/nakama-server/go.sum" ] && ok "nakama-server/go.sum" || warn_ "nakama-server/go.sum"
[ -d "$ROOT/nakama-server/vendor" ] && ok "nakama-server/vendor (-mod=vendor)" || warn_ "nakama-server/vendor"
[ -f "$ROOT/nakama-server/Dockerfile" ] && ok "nakama-server/Dockerfile" || miss_ "nakama-server/Dockerfile"
[ -f "$ROOT/nakama-server/docker-compose.yml" ] && ok "docker-compose.yml" || miss_ "docker-compose.yml"
[ -f "$ROOT/go-zone-server/cmd/go-zone/main.go" ] && ok "zone entrypoint" || miss_ "zone entrypoint"

echo "-- shared testdata paths (must resolve FROM the package dirs) --"
[ -f "$ROOT/testdata/kill_rewards_v1.json" ] && ok "testdata/kill_rewards_v1.json" || miss_ "kill vector"
[ -f "$ROOT/testdata/party_status_v1.json" ] && ok "testdata/party_status_v1.json" || miss_ "status vector"
[ -f "$ROOT/nakama-server/internal/partywire/testdata/party_wire_v1.json" ] && ok "partywire golden" || miss_ "partywire golden"

# M6-2C-03 §3: read the vectors through the CLIENT's own relative paths
# (the constants in the Godot test) and verify the labels both suites
# depend on — a path or label drift breaks here, not at engine runtime.
echo "-- client parse paths + labels (as the Godot test resolves them) --"
client_golden="$(sed -n 's/.*const WIRE_GOLDEN: String = "\(.*\)".*/\1/p' "$ROOT/godot-client/tests/test_party_link.gd" 2>/dev/null | head -1)"
if [ -n "${client_golden:-}" ] && [ -f "$ROOT/godot-client/$client_golden" ]; then
  ok "wire golden via client path ($client_golden)"
  for label in invitation invitation_cancelled roster_5 status_5 snapshot_2; do
    grep -q "\"label\": \"$label\"" "$ROOT/godot-client/$client_golden" \
      && ok "wire label $label" || miss_ "wire label $label"
  done
else
  miss_ "wire golden via client path (WIRE_GOLDEN=$client_golden)"
fi
client_contract="$(sed -n 's/.*const PROMPT_CONTRACT: String = "\(.*\)".*/\1/p' "$ROOT/godot-client/tests/test_party_link.gd" 2>/dev/null | head -1)"
if [ -n "${client_contract:-}" ] && [ -f "$ROOT/godot-client/$client_contract" ]; then
  ok "prompt contract via client path ($client_contract)"
  for label in received_invite snapshot_restore revoked_invite accept_request decline_request duplicate_click_request late_reply_request contradiction_request; do
    grep -q "\"label\": \"$label\"" "$ROOT/godot-client/$client_contract" \
      && ok "contract label $label" || miss_ "contract label $label"
  done
else
  miss_ "prompt contract via client path (PROMPT_CONTRACT=$client_contract)"
fi
# the tests reach ../../testdata (zone) and ../testdata (nakama): verify
# the ACTUAL relative hops, not just the file's existence
[ -f "$ROOT/go-zone-server/internal/game/../../../testdata/kill_rewards_v1.json" ] \
  && ok "zone test relative hop (internal/game → ../../..)" \
  || miss_ "zone test relative hop broken"
[ -f "$ROOT/nakama-server/../testdata/kill_rewards_v1.json" ] \
  && ok "nakama test relative hop (nakama-server → ..)" \
  || miss_ "nakama test relative hop broken"

echo "-- party stack presence --"
[ -f "$ROOT/nakama-server/internal/party/manager.go" ] && ok "party core" || miss_ "party core"
[ -f "$ROOT/nakama-server/internal/partyapp/service.go" ] && ok "partyapp" || miss_ "partyapp"
[ -f "$ROOT/nakama-server/internal/partywire/wire.go" ] && ok "partywire" || miss_ "partywire"
[ -f "$ROOT/nakama-server/party_rpc.go" ] && ok "party RPCs" || miss_ "party RPCs"
[ -f "$ROOT/godot-client/scripts/client/party/party_link.gd" ] && ok "client PartyLink" || miss_ "client PartyLink"
[ -f "$ROOT/scripts/m6_party_e2e.sh" ] && ok "party e2e script" || miss_ "party e2e script"
[ -f "$ROOT/architecture/PARTY_ACCEPTANCE.md" ] && ok "acceptance runbook" || miss_ "acceptance runbook"

echo "-- Godot client (presence only; no execution) --"
GODOT_BIN="${GODOT:-$ROOT/../.tools/Godot_v4.7.2-stable_win64.exe}"
[ -f "$GODOT_BIN" ] && ok "Godot binary at $GODOT_BIN" \
  || warn_ "Godot binary missing (set \$GODOT): $GODOT_BIN"
[ -d "$ROOT/godot-client/addons/com.heroiclabs.nakama" ] \
  && ok "nakama addon" || miss_ "nakama addon"
[ -d "$ROOT/godot-client/addons/terrain_3d" ] \
  && ok "Terrain3D addon (source)" || warn_ "Terrain3D addon directory missing"
# M6-2C-05 §4: verify the NATIVE library at the path terrain.gdextension
# ACTUALLY declares for this platform. An arbitrary terrain resource
# under .godot/imported does NOT satisfy this — only the declared
# binary does (the world scene fails to load without it).
GD_EXT="$ROOT/godot-client/addons/terrain_3d/terrain.gdextension"
if [ -f "$GD_EXT" ]; then
  case "$(uname -s)" in
    MINGW*|MSYS*|CYGWIN*) _gdkey="windows.debug.x86_64" ;;
    *)                    _gdkey="linux.debug.x86_64" ;;
  esac
  # extract the declared path between quotes (no regex escaping traps)
  _gdline=$(grep -E "^[[:space:]]*${_gdkey}[[:space:]]*=" "$GD_EXT" | head -1)
  _gdres=$(printf '%s' "$_gdline" | cut -d'"' -f2) # res://addons/...
  _gdrel=${_gdres#res://}                          # addons/...
  if [ -n "$_gdrel" ] && [ -f "$ROOT/godot-client/$_gdrel" ]; then
    ok "Terrain3D native library: $_gdrel (as declared by terrain.gdextension)"
  else
    warn_ "Terrain3D native library MISSING: ${_gdrel:-<no ${_gdkey} entry>} — restore a version-matched local copy (cp from ../eldmark-online/godot-client/addons/terrain_3d/bin/ into godot-client/addons/terrain_3d/bin/, SHA256-equal to ../eldmark-original's same-named files), then re-run; bin/ stays git-ignored — never commit the DLL"
  fi
else
  warn_ "terrain.gdextension missing — the world scene cannot load"
fi

echo "-- environment variables (NAMES only, values never printed) --"
for v in ZONE_TICKET_KEY NAKAMA_SERVER_KEY GODOT E2E_RESULTS; do
  if [ -n "${!v:-}" ]; then ok "\$$v is set"; else warn_ "\$$v not set (may have a default)"; fi
done

echo "-- ports (listeners as seen now; none required for dry runs) --"
if command -v netstat >/dev/null 2>&1; then
  for p in 8450 5432 24700 24701; do
    n=$(netstat -ano 2>/dev/null | grep -c ":$p ")
    [ "$n" -gt 0 ] && note "port $p: LISTENING ($n)" || note "port $p: free"
  done
fi

echo "-- Go modules (read-only) --"
for m in go-zone-server nakama-server; do
  if [ -d "$ROOT/$m" ]; then
    v=$(head -1 "$ROOT/$m/go.mod")
    ok "$m: $v"
  fi
done
if [ -f "$ROOT/go-zone-server/vendor/modules.txt" ]; then
  ok "go-zone-server vendored"
else
  note "go-zone-server: no vendor dir (module mode)"
fi

echo "-- Docker build contexts (files only; nothing is built) --"
[ -f "$ROOT/go-zone-server/cmd/go-zone/main.go" ] \
  && ok "zone builds as a plain binary (go build ./cmd/go-zone — no Dockerfile by design)" \
  || warn_ "zone entrypoint missing"
grep -q "buildmode=plugin" "$ROOT/nakama-server/Dockerfile" 2>/dev/null \
  && ok "nakama builds as a plugin (no func main by design)" \
  || warn_ "nakama Dockerfile: buildmode=plugin not found"

echo "== result: miss=$miss warn=$warn =="
[ "$miss" -eq 0 ] && exit 0 || exit 1
