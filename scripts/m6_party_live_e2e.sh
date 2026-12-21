#!/usr/bin/env bash
# M6-2C-06 §2/§4: REAL dual-zone GRAPHICAL party acceptance on an
# isolated stack (the round-5 manual run made repeatable).
#
#   isolation : own compose project m6live-<ts>-<pid> (auto names),
#               dynamic free host ports, postgres internal only, plugin
#               built from this branch and verified with a signed
#               heartbeat; ONLY this run's project/processes are reclaimed.
#   journey   : inviter (GraphAna, zone A) + invitee (GraphBruno, zone B)
#               + invitee-rejoin (same device after a real kill) + third
#               (GraphCatoD, zone A) — the 19-item probe driven with real
#               window input; friendship inviter<->third is pre-arranged
#               over RPC before the clients start.
#   item18    : inviter2 (GraphIvar) + two same-name GraphSam clients.
#   summary   : scripts/m6_party_live_summary.py merges the role reports
#               by run batch + build; exit 0 only on verdict PASS.
#
# Usage: E2E_RESULTS=<dir> bash scripts/m6_party_live_e2e.sh [--dry-run]
# Env:   GODOT=<exe>  E2E_ROLE_TIMEOUT=<s>  ZONE_TICKET_KEY=<key>
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SELF="${BASH_SOURCE[0]}"
DRY=0
[ "${1:-}" = "--dry-run" ] && DRY=1
GODOT="${GODOT:-$ROOT/../.tools/Godot_v4.7.2-stable_win64.exe}"
KEY="${ZONE_TICKET_KEY:-m6-live-key-2026}"
RUN_ID="$(date +%Y%m%d-%H%M%S)"
RES="${E2E_RESULTS:-$ROOT/test-results/m6-party-live/run-$RUN_ID}"
CLIENT="$ROOT/godot-client"
COMPOSE_FILE="$ROOT/nakama-server/docker-compose.m6e2e.yml"
ROLE_TIMEOUT="${E2E_ROLE_TIMEOUT:-900}"
NAKAMA_BASES="18450 18460 18470"
ZONE_BASES="25700 25710 25720"
PROJ="m6live-$RUN_ID-$$"
DC=()
M6E2E_HTTP_PORT=""; M6E2E_RT_PORT=""; M6E2E_CONSOLE_PORT=""
ZA_PORT=""; ZA_METRICS=""; ZB_PORT=""; ZB_METRICS=""
ZONE_A_PID=""; ZONE_B_PID=""
STARTED_COMPOSE=0
fail=0
STATUS=""; STATUS_CODE=1; STATUS_REASON=""
mkdir -p "$RES"
REPORT="$RES/report.txt"
note() { echo "$*" | tee -a "$REPORT"; }
finish() { STATUS="$1"; STATUS_CODE="$2"; STATUS_REASON="$3"; exit "$2"; }
port_busy() { netstat -ano 2>/dev/null | grep -E "TCP[[:space:]].*:$1[[:space:]].*LISTENING|UDP[[:space:]].*:$1[[:space:]]" | grep -q .; }
winpid_of() { # Windows PID of a bash child PID (MSYS ps WINPID column)
  ps -p "$1" 2>/dev/null | awk 'NR==2{print $4}'
}
kill_pid() { # kill one of OUR children by its bash PID (PowerShell, exact id)
  local wp; wp="$(winpid_of "$1")"
  [ -n "$wp" ] && powershell -Command "Stop-Process -Id $wp -Force" >/dev/null 2>&1 || true
}

select_ports() {
  local b p
  for b in $NAKAMA_BASES; do
    if ! port_busy $((b-1)) && ! port_busy "$b" && ! port_busy $((b+1)); then
      M6E2E_RT_PORT=$((b-1)); M6E2E_HTTP_PORT="$b"; M6E2E_CONSOLE_PORT=$((b+1)); break
    fi
  done
  [ -n "$M6E2E_HTTP_PORT" ] || finish BLOCKED 3 "no free nakama port set (candidates: $NAKAMA_BASES)"
  for b in $ZONE_BASES; do
    if ! port_busy "$b" && ! port_busy $((b+1)) && ! port_busy $((b+2)) && ! port_busy $((b+3)); then
      ZA_PORT="$b"; ZA_METRICS=$((b+1)); ZB_PORT=$((b+2)); ZB_METRICS=$((b+3)); break
    fi
  done
  [ -n "$ZA_PORT" ] || finish BLOCKED 3 "no free zone port set (candidates: $ZONE_BASES)"
}

reclaim() {
  [ "$STARTED_COMPOSE" = 1 ] || return 0
  if [ ${#DC[@]} -gt 0 ]; then
    "${DC[@]}" down --volumes --remove-orphans >/dev/null 2>&1 \
      && note "reclaim: compose -p $PROJ down --volumes (this run's project only)" \
      || note "WARN reclaim: compose -p $PROJ down failed"
  fi
  STARTED_COMPOSE=0
}

cleanup() {
  # our own client children first (only PIDs this script spawned)
  for _p in "${INV_PID:-}" "${INVE_PID:-}" "${REJ_PID:-}" "${THIRD_PID:-}" \
      "${IV2_PID:-}" "${S1_PID:-}" "${S2_PID:-}"; do
    [ -n "$_p" ] && kill_pid "$_p"
  done
  [ -n "$ZONE_A_PID" ] && kill_pid "$ZONE_A_PID"
  [ -n "$ZONE_B_PID" ] && kill_pid "$ZONE_B_PID"
  # archive THIS run's Nakama logs (real Zone presence/heartbeat lines) before
  # the stack is reclaimed - the per-run dual-zone truth, never a cross-run mix
  if [ "$STARTED_COMPOSE" = 1 ]; then
    docker logs "${PROJ}-nakama-1" > "$RES/nakama-logs.txt" 2>&1 || true
    grep -E "chat_presence ok zone=vado_gris|zone_heartbeat zone=vado_gris" \
      "$RES/nakama-logs.txt" > "$RES/zone-presence.log" 2>/dev/null || true
  fi
  reclaim || true
  note "PARTY_LIVE=$STATUS"
  note "reason: $STATUS_REASON"
}
trap cleanup EXIT

note "== m6_party_live_e2e $(date -Is) mode=$([ "$DRY" = 1 ] && echo dry-run || echo real) run=$RUN_ID =="
[ -f "$SELF" ] && bash -n "$SELF" && note "OK   script self-syntax" || { note "FAIL script syntax"; fail=1; }
[ -f "$COMPOSE_FILE" ] && note "OK   isolated compose file present" || { note "FAIL compose file missing"; fail=1; }
[ -f "$CLIENT/scripts/client/party/party_live_probe.gd" ] && note "OK   party live probe present" || { note "FAIL probe missing"; fail=1; }
[ -f "$ROOT/scripts/m6_party_live_summary.py" ] && note "OK   summary tool present" || { note "FAIL summary tool missing"; fail=1; }
python "$ROOT/scripts/m6_party_live_summary.py" --self-test >/dev/null 2>&1 \
  && note "OK   summary tool self-test" || { note "FAIL summary tool self-test"; fail=1; }
grep -q "container_name:" "$COMPOSE_FILE" && { note "FAIL compose pins container_name"; fail=1; } || note "OK   compose pins no container_name"
if [ "$DRY" = 1 ]; then
  [ "$fail" = 0 ] && finish PASS 0 "dry-run checks passed" || finish FAIL 1 "dry-run checks failed"
fi
[ "$fail" = 0 ] || finish FAIL 1 "static checks failed"
[ -f "$GODOT" ] || finish BLOCKED 3 "Godot binary not found (GODOT=$GODOT)"
command -v docker >/dev/null 2>&1 || finish BLOCKED 3 "docker not available"
command -v go >/dev/null 2>&1 || finish BLOCKED 3 "go not available"

select_ports
note "OK   ports: HTTP=$M6E2E_HTTP_PORT RT=$M6E2E_RT_PORT CONSOLE=$M6E2E_CONSOLE_PORT zones=$ZA_PORT,$ZA_METRICS,$ZB_PORT,$ZB_METRICS"
DC=(docker compose -p "$PROJ" -f "$COMPOSE_FILE")

# --- isolated stack ---------------------------------------------------------------
note "== start isolated nakama stack ($PROJ) =="
export ZONE_TICKET_KEY="$KEY" M6E2E_HTTP_PORT M6E2E_RT_PORT M6E2E_CONSOLE_PORT
STARTED_COMPOSE=1
"${DC[@]}" up -d --build >> "$REPORT" 2>&1 || finish FAIL 1 "compose up failed"
st=""
for _i in $(seq 1 60); do
  st=$(docker inspect -f '{{.State.Health.Status}}' "${PROJ}-nakama-1" 2>/dev/null || true)
  [ "$st" = "healthy" ] && break
  sleep 3
done
[ "$st" = "healthy" ] || finish FAIL 1 "nakama never became healthy (status=$st)"
note "OK   nakama healthy (${PROJ}-nakama-1)"
PLUGIN_SHA=$(docker exec "${PROJ}-nakama-1" sh -c 'sha256sum /nakama/data/modules/backend.so' 2>/dev/null | awk '{print $1}')
note "OK   plugin sha256=${PLUGIN_SHA:-unknown}"
# positive signed heartbeat: our handler answers ok:true
HB_JSON=$(python - "$KEY" <<'PY'
import base64, hashlib, hmac, json, sys, time
key = sys.argv[1].encode()
zone, host, port, proto, mx, sess, tick, state = ("m6live-check", "127.0.0.1", 1, 1, 0, 1, 0, "draining")
ts = int(time.time())
sig_in = "zone|%s|%s|%d|%d|%d|%d|%d|%s|%d" % (zone, host, port, proto, mx, sess, tick, state, ts)
sig = base64.urlsafe_b64encode(hmac.new(key, sig_in.encode(), hashlib.sha256).digest()).rstrip(b"=").decode()
inner = json.dumps({"zone_id": zone, "host": host, "port": port, "protocol": proto,
                    "max_players": mx, "sessions": sess, "tick": tick, "state": state, "ts": ts, "sig": sig})
print(json.dumps(inner))
PY
)
RPC_OUT=$(curl -s -m5 -u "defaulthttpkey:" -X POST "http://127.0.0.1:$M6E2E_HTTP_PORT/v2/rpc/zone_heartbeat" \
  -H 'Content-Type: application/json' -d "$HB_JSON" 2>/dev/null || true)
RPC_OK=$(printf '%s' "$RPC_OUT" | python -c "
import json, sys
try:
    r = json.load(sys.stdin); p = r.get('payload', r)
    if isinstance(p, str): p = json.loads(p)
    print('ok' if p.get('ok') is True else 'no')
except Exception: print('no')
" 2>/dev/null || echo no)
[ "$RPC_OK" = "ok" ] || finish FAIL 1 "zone_heartbeat did not answer ok — wrong plugin build: $RPC_OUT"
note "OK   plugin RPC answers (signed heartbeat)"

# --- zones --------------------------------------------------------------------------
note "== build + start zones A/B =="
mkdir -p "$RES/bin"
(cd "$ROOT/go-zone-server" && go build -o "$RES/bin/go-zone.exe" ./cmd/go-zone) || finish FAIL 1 "zone build failed"
NAKAMA="127.0.0.1:$M6E2E_HTTP_PORT"
"$RES/bin/go-zone.exe" -addr "127.0.0.1:$ZA_PORT" -metrics ":$ZA_METRICS" -presence-addr "host.docker.internal:$ZA_METRICS" \
  -zone vado_gris_a -ticket-key "$KEY" -nakama-addr="$NAKAMA" > "$RES/zone_a.log" 2>&1 &
ZONE_A_PID=$!
"$RES/bin/go-zone.exe" -addr "127.0.0.1:$ZB_PORT" -metrics ":$ZB_METRICS" -presence-addr "host.docker.internal:$ZB_METRICS" \
  -zone vado_gris_b -ticket-key "$KEY" -nakama-addr="$NAKAMA" > "$RES/zone_b.log" 2>&1 &
ZONE_B_PID=$!
za=""; zb=""
for _i in $(seq 1 30); do
  za=$(curl -sf "http://127.0.0.1:$ZA_METRICS/status" 2>/dev/null || true)
  zb=$(curl -sf "http://127.0.0.1:$ZB_METRICS/status" 2>/dev/null || true)
  [ -n "$za" ] && [ -n "$zb" ] && break
  sleep 1
done
[ -n "$za" ] && [ -n "$zb" ] || finish FAIL 1 "zones never answered /status"
sleep 3
note "OK   zones ready (A=$ZA_PORT B=$ZB_PORT)"

# --- pre-arrange the inviter<->third friendship (RPC; same chars the clients use) ----
# every HTTP call goes through curl so the doubles can intercept it (M6-3A §A)
api() { # api <method> <path> <body> [bearer]
  if [ -n "${4:-}" ]; then
    curl -s -m8 -H "Authorization: Bearer $4" -X "$1" "http://127.0.0.1:$M6E2E_HTTP_PORT$2" -H 'Content-Type: application/json' -d "$3"
  else
    curl -s -m8 -u "defaultkey:" -X "$1" "http://127.0.0.1:$M6E2E_HTTP_PORT$2" -H 'Content-Type: application/json' -d "$3"
  fi
}
rpc_json() { # rpc_json <rpc-id> <payload-object> <bearer> -> inner payload JSON (unwraps the envelope)
  local body out
  body=$(python -c "import json,sys; print(json.dumps(sys.argv[1]))" "$2")
  out=$(api POST "/v2/rpc/$1" "$body" "$3")
  python -c "
import json,sys
try:
    r=json.load(sys.stdin); p=r.get('payload',r)
    if isinstance(p,str): p=json.loads(p)
    print(json.dumps(p))
except Exception: print('{}')
" <<< "$out"
}
json_field() { python -c "import json,sys; d=json.load(sys.stdin); print(d.get(sys.argv[1],''))" "$1" 2>/dev/null; }
TA=$(api POST "/v2/account/authenticate/device?create=true" '{"id":"m62c06-ana-1"}' | json_field token)
TC=$(api POST "/v2/account/authenticate/device?create=true" '{"id":"m62c06-cato-1"}' | json_field token)
RA=$(rpc_json get_profile '{"character_id":"char-GraphAna","character_name":"GraphAna","realm":1}' "$TA" | json_field char_ref)
RC=$(rpc_json get_profile '{"character_id":"char-GraphCatoD","character_name":"GraphCatoD","realm":1}' "$TC" | json_field char_ref)
FRIEND_OUT="refs ana=$RA cato=$RC"
if [ -n "$RA" ] && [ -n "$RC" ]; then
  R1=$(rpc_json social_request "{\"actor_ref\":\"$RA\",\"char_ref\":\"$RC\"}" "$TA")
  R2=$(rpc_json social_accept "{\"actor_ref\":\"$RC\",\"char_ref\":\"$RA\"}" "$TC")
  FRIEND_OUT="$FRIEND_OUT request=${R1:0:80} accept=${R2:0:80}"
else
  FRIEND_OUT="ERR no char_ref: ana=$RA cato=$RC"
fi
note "friend pre-arrange: $FRIEND_OUT"
case "$FRIEND_OUT" in ERR*) finish FAIL 1 "friend pre-arrangement failed: $FRIEND_OUT" ;; esac

# --- the full journey roles ---------------------------------------------------------
ATT="$RES/attempt-journey"
mkdir -p "$ATT/inviter" "$ATT/invitee" "$ATT/invitee-rejoin" "$ATT/third"
win_path() { cygpath -m "$1"; }
launch() { # launch <dir> <device> <name> <zone> <role>
  local dir="$1" dev="$2" name="$3" zone="$4" role="$5"
  "$GODOT" --path "$CLIENT" -- --nakama="$NAKAMA" --device-id="$dev" --name="$name" \
    --realm=vardheim --zone="$zone" --party-live="$role" --e2e-run="$RUN_ID" \
    --e2e-report="$(win_path "$ATT/$dir/report.json")" --e2e-shots="$(win_path "$ATT/$dir")" \
    > "$ATT/$dir/client.log" 2>&1 &
  LAST_PID=$!
}
note "== journey: inviter + invitee =="
launch inviter m62c06-ana-1 GraphAna vado_gris_a inviter; INV_PID=$!
launch invitee m62c06-bruno-1 GraphBruno vado_gris_b invitee; INVE_PID=$!
# wait for the invitee's hold marker (it wrote its report and waits to be killed)
held=0
for _i in $(seq 1 "$ROLE_TIMEOUT"); do
  grep -q "listo para cierre" "$ATT/invitee/client.log" 2>/dev/null && { held=1; break; }
  kill -0 "$INVE_PID" 2>/dev/null || break
  sleep 1
done
[ "$held" = 1 ] || finish FAIL 1 "invitee never reached the hold (see $ATT/invitee/client.log)"
note "OK   invitee holding; killing its process (own PID)"
kill_pid "$INVE_PID"
# wait for the inviter to observe offline+stale (item 10) before the rejoin
seen_off=0
for _i in $(seq 1 180); do
  grep -q "item10 PASS" "$ATT/inviter/client.log" 2>/dev/null && { seen_off=1; break; }
  kill -0 "$INV_PID" 2>/dev/null || break
  sleep 1
done
[ "$seen_off" = 1 ] || note "WARN item10 PASS not seen yet; launching rejoin anyway"
note "== journey: invitee-rejoin + third =="
launch invitee-rejoin m62c06-bruno-1 GraphBruno vado_gris_b invitee-rejoin; REJ_PID=$!
launch third m62c06-cato-1 GraphCatoD vado_gris_a third; THIRD_PID=$!
wait "$INV_PID"; INV_RC=$?
wait "$REJ_PID"; REJ_RC=$?
wait "$THIRD_PID"; THIRD_RC=$?
note "journey rcs: inviter=$INV_RC invitee-rejoin=$REJ_RC third=$THIRD_RC"
# M6-3A §A: a non-zero exit of a normally-exiting role fails the acceptance;
# the invitee is the EXPECTED disconnect branch (hold marker + valid report)
BAD_RC=""
[ "$INV_RC" -ne 0 ] && BAD_RC="$BAD_RC inviter=$INV_RC"
[ "$REJ_RC" -ne 0 ] && BAD_RC="$BAD_RC invitee-rejoin=$REJ_RC"
[ "$THIRD_RC" -ne 0 ] && BAD_RC="$BAD_RC third=$THIRD_RC"

# --- item 18: same-name ambiguity (inviter2 + two GraphSam) -------------------------
ATT18="$RES/attempt-item18"
mkdir -p "$ATT18/inviter2" "$ATT18/sam1" "$ATT18/sam2"
note "== item18: inviter2 + sam1 + sam2 (same display name) =="
launch18() { # launch18 <dir> <device> <name> <zone> <role>
  local dir="$1" dev="$2" name="$3" zone="$4" role="$5"
  "$GODOT" --path "$CLIENT" -- --nakama="$NAKAMA" --device-id="$dev" --name="$name" \
    --realm=vardheim --zone="$zone" --party-live="$role" --e2e-run="$RUN_ID" \
    --e2e-report="$(win_path "$ATT18/$dir/report.json")" --e2e-shots="$(win_path "$ATT18/$dir")" \
    > "$ATT18/$dir/client.log" 2>&1 &
  LAST_PID=$!
}
launch18 sam1 m62c06-sam1-1 GraphSam vado_gris_a samedup; S1_PID=$!
launch18 sam2 m62c06-sam2-1 GraphSam vado_gris_a samedup; S2_PID=$!
launch18 inviter2 m62c06-ivar-1 GraphIvar vado_gris_a inviter2; IV2_PID=$!
wait "$IV2_PID"; IV2_RC=$?
wait "$S1_PID"; S1_RC=$?
wait "$S2_PID"; S2_RC=$?
note "item18 rcs: inviter2=$IV2_RC sam1=$S1_RC sam2=$S2_RC"
[ "$IV2_RC" -ne 0 ] && BAD_RC="$BAD_RC inviter2=$IV2_RC"
[ "$S1_RC" -ne 0 ] && BAD_RC="$BAD_RC sam1=$S1_RC"
[ "$S2_RC" -ne 0 ] && BAD_RC="$BAD_RC sam2=$S2_RC"
printf "inviter=%s\ninvitee=expected-disconnect\ninvitee-rejoin=%s\nthird=%s\ninviter2=%s\nsam1=%s\nsam2=%s\n" \
  "$INV_RC" "$REJ_RC" "$THIRD_RC" "$IV2_RC" "$S1_RC" "$S2_RC" > "$RES/role-rc.txt" 2>/dev/null || true

# --- zone truth + summary -----------------------------------------------------------
curl -s "http://127.0.0.1:$ZA_METRICS/status" > "$RES/zone-a-status.json" 2>/dev/null || true
curl -s "http://127.0.0.1:$ZB_METRICS/status" > "$RES/zone-b-status.json" 2>/dev/null || true
BUILD=$("$GODOT" --headless --path "$CLIENT" -s res://tools/print_build_id.gd 2>/dev/null | sed -n 's/^BUILD_ID=//p' | tr -d '\r' | head -1)
GITVER=$(git -C "$ROOT" rev-parse HEAD 2>/dev/null || echo unknown)
note "== summary: build=$BUILD version=$GITVER =="
if [ -z "$BUILD" ]; then
  finish FAIL 1 "empty build id from print_build_id.gd (build/version must be recorded)"
fi
if python "$ROOT/scripts/m6_party_live_summary.py" --run-id "$RUN_ID" --build "$BUILD" \
    --version "$GITVER" --out "$RES/summary.json" "$ATT" "$ATT18" >> "$REPORT" 2>&1; then
  if [ -n "$BAD_RC" ]; then
    finish FAIL 1 "role(s) exited non-zero:$BAD_RC even though the summary says PASS (see $RES/role-rc.txt)"
  fi
  finish PASS 0 "all 19 items PASS across the seven role reports (run $RUN_ID)"
else
  finish FAIL 1 "summary verdict is not PASS (see $RES/summary.json; role rcs:$BAD_RC)"
fi
