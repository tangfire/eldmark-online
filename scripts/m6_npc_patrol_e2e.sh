#!/usr/bin/env bash
# M6-3A §C: REAL dual-zone NPC patrol acceptance on an isolated stack.
#
#   isolation : own compose project m6npc-<ts>-<pid> (auto names), dynamic
#               free host ports, postgres internal only, plugin built from
#               this branch and verified with a signed heartbeat; only this
#               run's project/processes are reclaimed.
#   zone      : one real Go Zone (vado_gris) with -fortress (ACTIVE garrison,
#               real scene guard posts + hollow_north/hollow_south routes),
#               harness ticket key (the live observer test signs its ticket;
#               the compose stack uses the same key for the plugin).
#   observers : a real protocol observer (TestPatrolLiveObserver) joins
#               FIRST (keep spawn, hidden from the garrison): it watches the
#               patrol from inside the keep, then walks to the south route
#               point (7, 7) to trigger the chase, retreats beyond the leash
#               and records the return + resumed patrol. Two NORMAL graphical
#               clients (--npc-observe) join next, walk to their safe spots,
#               signal --e2e-ready and record the guards' snapshot
#               trajectories + screenshots while the protocol observer is
#               released by the GO signal file.
#   verdict   : live observer findings (south/north route visits, chase,
#               back at post, resumed) AND both graphical reports carry the
#               SAME guard net_ids with matching positions at common ticks.
#
# Usage: E2E_RESULTS=<dir> bash scripts/m6_npc_patrol_e2e.sh
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GODOT="${GODOT:-$ROOT/../.tools/Godot_v4.7.2-stable_win64.exe}"
KEY="${ZONE_TICKET_KEY:-m6-npc-key-2026}"
HARNESS_KEY="e2e-ticket-key-0123456789abcdef"
RUN_ID="$(date +%Y%m%d-%H%M%S)"
RES="${E2E_RESULTS:-$ROOT/test-results/m6-npc/run-$RUN_ID}"
# M6-3B.2 observation modes:
#   original : protocol observer joins first (keep spawn, hidden), graphical
#              observers take the spawn-based spots (A in the keep, B at the
#              north leash spot) — the M6-3A/3B.1 regression.
#   control  : the two graphical observers join FIRST (both keep spawns),
#              walk to KEEP_SPOT and stay hidden inside the keep (no guard
#              ever notices or approaches them); the protocol observer joins
#              last and still triggers the expected chase.
OBSERVE_MODE="${OBSERVE_MODE:-original}"
case "$OBSERVE_MODE" in
  original|control) ;;
  *) echo "FAIL unknown OBSERVE_MODE=$OBSERVE_MODE (want original|control)" >&2; exit 2 ;;
esac
WATCH_S="${PATROL_LIVE_WATCH_S:-}"
if [ -z "$WATCH_S" ]; then
  if [ "$OBSERVE_MODE" = "control" ]; then WATCH_S=90; else WATCH_S=45; fi
fi
CLIENT="$ROOT/godot-client"
COMPOSE_FILE="$ROOT/nakama-server/docker-compose.m6e2e.yml"
NAKAMA_BASES="18450 18460 18470"
ZONE_BASES="25700 25710 25720"
PROJ="m6npc-$RUN_ID-$$"
DC=()
M6E2E_HTTP_PORT=""; M6E2E_RT_PORT=""; M6E2E_CONSOLE_PORT=""
Z_PORT=""; Z_METRICS=""
ZONE_PID=""
OBS_PIDS=()
STARTED_COMPOSE=0
STATUS="FAIL"; STATUS_CODE=1
mkdir -p "$RES/observer_a" "$RES/observer_b" "$RES/bin" "$RES/exit"
rm -f "$RES/go-signal" "$RES/observer_a/ready" "$RES/observer_b/ready" "$RES/exit/"*.txt
REPORT="$RES/report.txt"
BUILD="$(git -C "$ROOT" rev-parse HEAD 2>/dev/null || echo unknown)"
if [ -n "$(git -C "$ROOT" status --porcelain 2>/dev/null)" ]; then BUILD="$BUILD-dirty"; fi
export M6_RUN_ID="$RUN_ID" M6_BUILD="$BUILD"
# run_meta.json binds the evidence directory to this run: the cross-check
# script requires the live report, both graphical reports and the final
# metrics scrape to carry this run_id, zone, build and zone instance.
python - "$RES/run_meta.json" "$RUN_ID" "$BUILD" "$OBSERVE_MODE" <<'PY'
import json, sys
path, run_id, build, mode = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
meta = {
    "run_id": run_id,
    "zone": "vado_gris",
    "build_version": build,
    "observe_mode": mode,
    "observe_spots": {"observer_a": "keep" if mode == "control" else "auto",
                      "observer_b": "keep" if mode == "control" else "auto"},
    "observers": {
        "live": {"role": "npc_observe_live", "device_id": "protocol-live-observer", "display_name": "PatrolWatcher"},
        "observer_a": {"role": "npc_observe", "device_id": "m63a-ana-1", "display_name": "PatrolAna"},
        "observer_b": {"role": "npc_observe", "device_id": "m63a-bruno-1", "display_name": "PatrolBruno"},
    },
}
with open(path, "w", encoding="utf-8") as fh:
    json.dump(meta, fh, indent=2)
PY
note() { echo "$*" | tee -a "$REPORT"; }
port_busy() { netstat -ano 2>/dev/null | grep -E "TCP[[:space:]].*:$1[[:space:]].*LISTENING|UDP[[:space:]].*:$1[[:space:]]" | grep -q .; }
winpid_of() { ps -p "$1" 2>/dev/null | awk 'NR==2{print $4}'; }
kill_own() {
  local wp; wp="$(winpid_of "$1")"
  [ -n "$wp" ] && powershell -Command "Stop-Process -Id $wp -Force" >/dev/null 2>&1 || true
}
cleanup() {
  for _p in "${OBS_PIDS[@]:-}"; do [ -n "$_p" ] && kill_own "$_p"; done
  [ -n "$ZONE_PID" ] && kill_own "$ZONE_PID"
  if [ "$STARTED_COMPOSE" = 1 ] && [ ${#DC[@]} -gt 0 ]; then
    "${DC[@]}" down --volumes --remove-orphans >/dev/null 2>&1 \
      && note "reclaim: compose -p $PROJ down --volumes (this run's project only)" \
      || note "WARN reclaim: compose -p $PROJ down failed"
  fi
  note "NPC_PATROL=$STATUS"
}
trap cleanup EXIT

note "== m6_npc_patrol_e2e $(date -Is) run=$RUN_ID =="
[ -f "$COMPOSE_FILE" ] || { note "FAIL compose missing"; exit 1; }
[ -f "$GODOT" ] || { note "BLOCKED godot missing"; exit 2; }
for b in $NAKAMA_BASES; do
  if ! port_busy $((b-1)) && ! port_busy "$b" && ! port_busy $((b+1)); then
    M6E2E_RT_PORT=$((b-1)); M6E2E_HTTP_PORT="$b"; M6E2E_CONSOLE_PORT=$((b+1)); break
  fi
done
[ -n "$M6E2E_HTTP_PORT" ] || { note "BLOCKED no free nakama port set"; exit 3; }
for b in $ZONE_BASES; do
  if ! port_busy "$b" && ! port_busy $((b+1)); then Z_PORT="$b"; Z_METRICS=$((b+1)); break; fi
done
[ -n "$Z_PORT" ] || { note "BLOCKED no free zone port set"; exit 3; }
NAKAMA="127.0.0.1:$M6E2E_HTTP_PORT"
note "OK   ports: nakama HTTP=$M6E2E_HTTP_PORT zone UDP=$Z_PORT metrics=$Z_METRICS"

DC=(docker compose -p "$PROJ" -f "$COMPOSE_FILE")
# The plugin signs join tickets and verifies zone heartbeats with
# ZONE_TICKET_KEY; the zone below runs with the same harness key.
export ZONE_TICKET_KEY="$HARNESS_KEY" M6E2E_HTTP_PORT M6E2E_RT_PORT M6E2E_CONSOLE_PORT
STARTED_COMPOSE=1
"${DC[@]}" up -d --build >> "$REPORT" 2>&1 || { note "FAIL compose up failed"; exit 1; }
st=""
for _i in $(seq 1 60); do
  st=$(docker inspect -f '{{.State.Health.Status}}' "${PROJ}-nakama-1" 2>/dev/null || true)
  [ "$st" = "healthy" ] && break
  sleep 3
done
[ "$st" = "healthy" ] || { note "FAIL nakama never became healthy"; exit 1; }
PLUGIN_SHA=$(docker exec "${PROJ}-nakama-1" sh -c 'sha256sum /nakama/data/modules/backend.so' 2>/dev/null | awk '{print $1}')
note "OK   nakama healthy (${PROJ}-nakama-1) plugin sha256=${PLUGIN_SHA:-unknown}"

echo "== build + start zone (vado_gris, -fortress active garrison) ==" | tee -a "$REPORT"
(cd "$ROOT/go-zone-server" && go build -ldflags "-X main.buildVersion=$BUILD" -o "$RES/bin/go-zone.exe" ./cmd/go-zone) || { note "FAIL zone build"; exit 1; }
"$RES/bin/go-zone.exe" -addr "127.0.0.1:$Z_PORT" -metrics ":$Z_METRICS" \
  -presence-addr "host.docker.internal:$Z_METRICS" -zone vado_gris \
  -ticket-key "$HARNESS_KEY" -fortress -npc-debug -nakama-addr="$NAKAMA" \
  -run-id "$RUN_ID" \
  > "$RES/zone.log" 2>&1 &
ZONE_PID=$!
zs=""
for _i in $(seq 1 30); do
  zs=$(curl -sf "http://127.0.0.1:$Z_METRICS/status" 2>/dev/null || true)
  [ -n "$zs" ] && break
  sleep 1
done
[ -n "$zs" ] || { note "FAIL zone not serving"; exit 1; }
sleep 2
note "OK   zone ready vado_gris UDP=$Z_PORT metrics=$Z_METRICS"

echo "== observers: live protocol client + two graphical clients (mode=$OBSERVE_MODE) ==" | tee -a "$REPORT"
note "OK   observe mode: $OBSERVE_MODE (live watch ${WATCH_S}s; control = graphical observers hidden inside the keep, original = spawn-based spots)"
OBS_A_PID=0; OBS_B_PID=0; LIVE_PID=0
start_live() {
  ( cd "$ROOT/go-zone-server" && PATROL_LIVE_ADDR="127.0.0.1:$Z_PORT" \
      PATROL_LIVE_OUT="$(cygpath -m "$RES/live-observer.json")" \
      PATROL_LIVE_GO="$(cygpath -m "$RES/go-signal")" \
      PATROL_LIVE_DEBUG_URL="http://127.0.0.1:$Z_METRICS/debug/npcs" \
      PATROL_LIVE_STATUS_URL="http://127.0.0.1:$Z_METRICS/status" \
      PATROL_LIVE_RUN_ID="$RUN_ID" \
      PATROL_LIVE_WATCH_S="$WATCH_S" \
      timeout 480 go test -count=1 -timeout 460s -run TestPatrolLiveObserver -v ./internal/e2e/ ) \
      > "$RES/live-observer.log" 2>&1 &
  LIVE_PID=$!
  OBS_PIDS+=($LIVE_PID)
}
# Each graphical observer runs as a normal client at --max-fps 30 (lower GPU
# pressure with two real windows); if one exits without its ready marker
# (e.g. a Vulkan device-lost crash) it is relaunched once.
start_obs_a() {
  echo "attempt=$1 start=$(date -Is)" >> "$RES/exit/observer_a_attempts.txt"
  timeout 280 "$GODOT" --path "$CLIENT" --max-fps 30 -- --nakama="$NAKAMA" --device-id=m63a-ana-1 \
    --name=PatrolAna --realm=vardheim --zone=vado_gris --npc-observe \
    --npc-observe-mode="$OBSERVE_MODE" \
    --e2e-ready="$(cygpath -m "$RES/observer_a/ready")" \
    --e2e-report="$(cygpath -m "$RES/observer_a/report.json")" \
    --e2e-shots="$(cygpath -m "$RES/observer_a")" >> "$RES/observer_a/client.log" 2>&1 &
  OBS_A_PID=$!
  OBS_PIDS+=($OBS_A_PID)
}
start_obs_b() {
  echo "attempt=$1 start=$(date -Is)" >> "$RES/exit/observer_b_attempts.txt"
  timeout 280 "$GODOT" --path "$CLIENT" --max-fps 30 -- --nakama="$NAKAMA" --device-id=m63a-bruno-1 \
    --name=PatrolBruno --realm=vardheim --zone=vado_gris --npc-observe \
    --npc-observe-mode="$OBSERVE_MODE" \
    --e2e-ready="$(cygpath -m "$RES/observer_b/ready")" \
    --e2e-report="$(cygpath -m "$RES/observer_b/report.json")" \
    --e2e-shots="$(cygpath -m "$RES/observer_b")" >> "$RES/observer_b/client.log" 2>&1 &
  OBS_B_PID=$!
  OBS_PIDS+=($OBS_B_PID)
}
tries_a=0; tries_b=0
wait_observers_ready() {
  local ready_a=0 ready_b=0 _rc=0
  for _i in $(seq 1 180); do
    [ -f "$RES/observer_a/ready" ] && ready_a=1
    [ -f "$RES/observer_b/ready" ] && ready_b=1
    if [ "$ready_a" = 0 ] && ! kill -0 "$OBS_A_PID" 2>/dev/null; then
      wait "$OBS_A_PID" 2>/dev/null; _rc=$?
      echo "attempt=$((tries_a+1)) exit=$_rc before_ready=1" >> "$RES/exit/observer_a_attempts.txt"
      if [ "$tries_a" -lt 1 ]; then
        tries_a=$((tries_a+1))
        note "WARN observer_a exited before its ready marker (rc=$_rc); relaunch attempt $tries_a"
        rm -f "$RES/observer_a/ready"
        start_obs_a $((tries_a+1))
      else
        ready_a=2
      fi
    fi
    if [ "$ready_b" = 0 ] && ! kill -0 "$OBS_B_PID" 2>/dev/null; then
      wait "$OBS_B_PID" 2>/dev/null; _rc=$?
      echo "attempt=$((tries_b+1)) exit=$_rc before_ready=1" >> "$RES/exit/observer_b_attempts.txt"
      if [ "$tries_b" -lt 1 ]; then
        tries_b=$((tries_b+1))
        note "WARN observer_b exited before its ready marker (rc=$_rc); relaunch attempt $tries_b"
        rm -f "$RES/observer_b/ready"
        start_obs_b $((tries_b+1))
      else
        ready_b=2
      fi
    fi
    if [ "$ready_a" != 0 ] && [ "$ready_b" != 0 ]; then break; fi
    sleep 0.5
  done
  if [ "$ready_a" = 1 ] && [ "$ready_b" = 1 ]; then
    note "OK   both graphical observers at their observation spots (mode=$OBSERVE_MODE)"
  else
    note "WARN observers not both ready (a=$ready_a b=$ready_b)"
  fi
}
if [ "$OBSERVE_MODE" = "control" ]; then
  # Control group: the graphical observers join FIRST so both get the two
  # keep spawns (0,-4) and (0,4); they walk to KEEP_SPOT (2,1) inside the
  # keep and record the patrol undisturbed. The GO file is ready before the
  # protocol observer starts, so its phase 1 ends at once; it joins LAST
  # (session 3, spawn (0,-10)) and performs the chase choreography.
  start_obs_a 1
  start_obs_b 1
  wait_observers_ready
  : > "$RES/go-signal"
  start_live
  note "OK   protocol observer started after the control observers (sessions=$(curl -sf "http://127.0.0.1:$Z_METRICS/status" 2>/dev/null))"
else
  # Original group: the protocol observer joins FIRST (session 1 -> keep
  # spawn (0,-4)), watches the patrol from inside the keep for
  # OBSERVER_DELAY_S, then the graphical observers join (session 2 spawns
  # inside the keep, session 3 outside -> spawn-based spots) and the GO
  # signal releases the protocol observer.
  start_live
  for _i in $(seq 1 60); do
    curl -sf "http://127.0.0.1:$Z_METRICS/status" 2>/dev/null | grep -q '"sessions":1' && break
    sleep 0.5
  done
  note "OK   protocol observer in zone (sessions=$(curl -sf "http://127.0.0.1:$Z_METRICS/status" 2>/dev/null))"
  OBSERVER_DELAY_S="${OBSERVER_DELAY_S:-60}"
  note "     waiting ${OBSERVER_DELAY_S}s of undisturbed patrol before the graphical observers join"
  sleep "$OBSERVER_DELAY_S"
  start_obs_a 1
  start_obs_b 1
  wait_observers_ready
  : > "$RES/go-signal"
fi
# Each process's own exit code is kept: the cross-check script requires the
# final live observer, observer_a and observer_b exit codes to be 0.
wait "$LIVE_PID" 2>/dev/null; LIVE_RC=$?
echo "$LIVE_RC" > "$RES/exit/live_observer.txt"
echo "live_observer exit=$LIVE_RC" >> "$RES/exit/exitcodes.txt"
wait "$OBS_A_PID" 2>/dev/null; A_RC=$?
echo "$A_RC" > "$RES/exit/observer_a.txt"
echo "observer_a exit=$A_RC" >> "$RES/exit/exitcodes.txt"
wait "$OBS_B_PID" 2>/dev/null; B_RC=$?
echo "$B_RC" > "$RES/exit/observer_b.txt"
echo "observer_b exit=$B_RC" >> "$RES/exit/exitcodes.txt"
note "exit codes: live=$LIVE_RC observer_a=$A_RC observer_b=$B_RC (retries a=$tries_a b=$tries_b)"
note "observers done"

curl -sf "http://127.0.0.1:$Z_METRICS/metrics" > "$RES/metrics.txt" 2>/dev/null || true
curl -sf "http://127.0.0.1:$Z_METRICS/status" > "$RES/zone-status.json" 2>/dev/null || true
echo "== cross-check ==" | tee -a "$REPORT"
CHECK_RC=0
python "$ROOT/scripts/m6_npc_patrol_check.py" "$RES" >> "$REPORT" 2>&1 || CHECK_RC=1
if [ "$CHECK_RC" = 0 ]; then STATUS="PASS"; STATUS_CODE=0; else STATUS="FAIL"; STATUS_CODE=1; fi
note "NPC_PATROL=$STATUS"
exit "$STATUS_CODE"
