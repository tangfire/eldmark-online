#!/usr/bin/env bash
# M6-1A failure matrix (real Godot client, role "switchfail"): four doomed
# switches against a live stack, each proving the failure leaves the session
# usable — or that the recovery entry (relogin) brings the player back:
#   1. full    -> join_zone refuses a zone at capacity (gRPC8)
#   2. lost    -> the target zone was killed; the registry says lost (14)
#   3. nospawn -> the target WELCOMes but its zone id cannot load here:
#                 the switch aborts and restores the old session
#   4. oldlost -> the endpoint blackholes the AUTH; the script kills the OLD
#                 zone inside the window; the relogin entry lands in a live
#                 zone. The corrupted-ticket REJECT is covered by the
#                 rollback probes of scripts/m6_zone_switch_e2e.sh
#                 (zone_switch_rollback=true on both clients).
# Usage: ZONE_TICKET_KEY=... bash scripts/m6_handoff_matrix_e2e.sh   (from eldmark-online/)
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GODOT="${GODOT:-$ROOT/../.tools/Godot_v4.7.2-stable_win64.exe}"
KEY="${ZONE_TICKET_KEY:-m6-matrix-key-2026}"
RES="${E2E_RESULTS:-$ROOT/test-results/m6-handoff-matrix}"
CLIENT="$ROOT/godot-client"
rm -rf "$RES"
mkdir -p "$RES/full" "$RES/lost" "$RES/nospawn" "$RES/oldlost"
FAILURES=0

note() { echo "== $* =="; }
check() { # check <case> <file> <grep-pattern>
  if grep -q "$3" "$2" 2>/dev/null; then
    echo "PASS $1: $3"
  else
    echo "FAIL $1: $3"
    FAILURES=$((FAILURES + 1))
  fi
}

note "build go-zone"
(cd "$ROOT/go-zone-server" && go build -o /tmp/go-zone.exe ./cmd/go-zone) || exit 1

note "clean leftovers"
taskkill //IM Godot_v4.7.2-stable_win64.exe //F >/dev/null 2>&1
# Zone ports only: 8450/8449 belong to Docker's own port forwards for the
# nakama container — killing those listeners kills the Docker backend and
# takes the engine pipe down with it (three failed runs before this note).
for port in 24700 24701 24702 24703 24704 24705 24706 24707; do
  for pid in $(netstat -ano | grep ":$port" | grep -oE "[0-9]+$" | sort -u); do
    taskkill //PID "$pid" //F >/dev/null 2>&1
  done
done
sleep 1

note "start nakama"
(cd "$ROOT/nakama-server" && ZONE_TICKET_KEY="$KEY" ZONE_ID=vado_gris_a \
  docker compose up -d --build postgres nakama) || exit 1
st=""
for i in $(seq 1 40); do
  st=$(docker inspect -f '{{.State.Health.Status}}' template_nk_backend 2>/dev/null)
  [ "$st" = "healthy" ] && break; sleep 3
done
echo "nakama=$st"
[ "$st" = "healthy" ] || exit 1

# Unique characters per case: no duplicate-login races with the previous
# case's session still timing out, and every profile starts pristine.
note "start zones A/B/C/D"
/tmp/go-zone.exe -addr 127.0.0.1:24700 -metrics 127.0.0.1:24701 -zone vado_gris_a \
  -ticket-key "$KEY" -nakama-addr=127.0.0.1:8450 > "$RES/zone_a.log" 2>&1 &
ZONE_A_PID=$!
/tmp/go-zone.exe -addr 127.0.0.1:24702 -metrics 127.0.0.1:24703 -zone vado_gris_b \
  -ticket-key "$KEY" -nakama-addr=127.0.0.1:8450 > "$RES/zone_b.log" 2>&1 &
ZONE_B_PID=$!
/tmp/go-zone.exe -addr 127.0.0.1:24704 -metrics 127.0.0.1:24705 -zone vado_gris_c \
  -max-players=1 -ticket-key "$KEY" -nakama-addr=127.0.0.1:8450 > "$RES/zone_c.log" 2>&1 &
ZONE_C_PID=$!
# A zone id this client's catalog does not know: it WELCOMes and then the
# client cannot load it — WELCOME without a spawn, the abort path.
/tmp/go-zone.exe -addr 127.0.0.1:24706 -metrics 127.0.0.1:24707 -zone rift_broken \
  -ticket-key "$KEY" -nakama-addr=127.0.0.1:8450 > "$RES/zone_d.log" 2>&1 &
ZONE_D_PID=$!

note "wait four zones serving /status"
alive=""
for i in $(seq 1 40); do
  alive=0
  for port in 24701 24703 24705 24707; do
    curl -sf "http://127.0.0.1:$port/status" >/dev/null 2>&1 && alive=$((alive + 1))
  done
  [ "$alive" = "4" ] && break
  sleep 1
done
[ "$alive" = "4" ] || { echo "only $alive/4 zones serving"; exit 1; }
sleep 3 # a heartbeat or two into the registry

run_case() { # run_case <dir> <target> <name> <device>
  note "case $1: target=$2"
  "$GODOT" --path "$CLIENT" -- --nakama=127.0.0.1:8450 --device-id="$4" \
    --name="$3" --realm=vardheim --zone=vado_gris_a \
    --e2e=switchfail --e2e-switch-target="$2" \
    --e2e-report="$RES/$1/report.json" --e2e-shots="$RES/$1" \
    > "$RES/$1/client.log" 2>&1 &
  local pid=$!
  local i
  for i in $(seq 1 180); do
    kill -0 $pid 2>/dev/null || break
    sleep 1
  done
  if kill -0 $pid 2>/dev/null; then
    echo "case $1 TIMEOUT"
    taskkill //IM Godot_v4.7.2-stable_win64.exe //F >/dev/null 2>&1
    FAILURES=$((FAILURES + 1))
  fi
  wait $pid 2>/dev/null
  echo "case $1 client rc=$?"
}

# --- case 1: the target zone is at capacity ---------------------------------
note "occupy zone C with one external bot"
(cd "$ROOT/go-zone-server" && E2E_ZONE_ADDR=127.0.0.1:24704 \
  E2E_TICKET_KEY="$KEY" E2E_ZONE_ID=vado_gris_c E2E_BOTS=1 E2E_BOTS_HOLD=60s \
  go test -count=1 -v -timeout 3m -run TestExternalZoneWatchBots ./internal/e2e/) \
  > "$RES/bot_c.log" 2>&1 &
BOT_PID=$!
for i in $(seq 1 30); do
  grep -q "E2E_BOTS_JOINED=1" "$RES/bot_c.log" 2>/dev/null && break
  sleep 1
done
grep -q "E2E_BOTS_JOINED=1" "$RES/bot_c.log" || { echo "occupant never joined"; exit 1; }
sleep 3 # heartbeat reports sessions=1
run_case full vado_gris_c FullAna full-device-0001
check full-ok    "$RES/full/report.json" '"switch_fail_ok": true'
check full-code   "$RES/full/report.json" '"switch_fail_code": 8'
check full-use    "$RES/full/report.json" '"switch_fail_session_usable": true'
check full-zone   "$RES/full/report.json" '"switch_fail_zone_after": "vado_gris_a"'
check full-shot   "$RES/full/02_switch_failed.png" .

# Let the occupant leave cleanly BEFORE killing its zone, so its own run## stays green evidence (it only had to hold the seat).
note "wait for the occupant to finish"
for i in $(seq 1 90); do
  grep -q "E2E_BOTS_DONE" "$RES/bot_c.log" 2>/dev/null && break
  sleep 1
done
grep -q "E2E_BOTS_DONE" "$RES/bot_c.log" || echo "WARN occupant did not report DONE (evidence only)"

# --- case 2: the target zone died; the registry says lost -------------------
note "kill zone C and wait for the registry to mark it lost"
kill $ZONE_C_PID 2>/dev/null
sleep 8
run_case lost vado_gris_c LostAna lost-device-0001
check lost-ok    "$RES/lost/report.json" '"switch_fail_ok": true'
check lost-code   "$RES/lost/report.json" '"switch_fail_code": 14'
check lost-use    "$RES/lost/report.json" '"switch_fail_session_usable": true'
check lost-zone   "$RES/lost/report.json" '"switch_fail_zone_after": "vado_gris_a"'

# --- case 3: WELCOME lands, the zone id cannot load, the switch aborts -------
note "case nospawn: zone id this client cannot load"
run_case nospawn rift_broken BlindAna nospawn-device-0001
check ns-ok      "$RES/nospawn/report.json" '"switch_fail_ok": true'
check ns-reason  "$RES/nospawn/report.json" 'no existe en este cliente'
check ns-use     "$RES/nospawn/report.json" '"switch_fail_session_usable": true'
check ns-zone    "$RES/nospawn/report.json" '"switch_fail_zone_after": "vado_gris_a"'

# The unknown zone is done; kill it so the relogin below can only land in B.
kill $ZONE_D_PID 2>/dev/null
sleep 1

# --- case 4: the old zone dies inside the switch window ---------------------
# The client writes report.json.window the moment the doomed session starts;
# the script kills zone A right then, so at the AUTH timeout (10 s) the
# restored session's zone is gone and the recovery entry must be used.
note "case oldlost: blackholed endpoint + kill of the old zone"
run_case oldlost unreachable GoneAna oldlost-device-0001 &
CASE_PID=$!
for i in $(seq 1 40); do
  [ -f "$RES/oldlost/report.json.window" ] && break
  kill -0 $CASE_PID 2>/dev/null || break
  sleep 1
done
if [ -f "$RES/oldlost/report.json.window" ]; then
  echo "switch window open: killing zone A"
  kill $ZONE_A_PID 2>/dev/null
else
  echo "FAIL oldlost: the switch window never opened"
  FAILURES=$((FAILURES + 1))
fi
# AUTH timeout (10 s) + abort + relogin, with a hard cap so a wedged client
# cannot hang the script.
for i in $(seq 1 150); do
  kill -0 $CASE_PID 2>/dev/null || break
  sleep 1
done
if kill -0 $CASE_PID 2>/dev/null; then
  echo "FAIL oldlost: client never exited"
  taskkill //IM Godot_v4.7.2-stable_win64.exe //F >/dev/null 2>&1
  FAILURES=$((FAILURES + 1))
fi
wait $CASE_PID 2>/dev/null
echo "case oldlost client done"
check ol-ok      "$RES/oldlost/report.json" '"switch_fail_ok": true'
check ol-relogin "$RES/oldlost/report.json" '"switch_fail_relogin": true'
check ol-use     "$RES/oldlost/report.json" '"switch_fail_session_usable": true'
check ol-zone    "$RES/oldlost/report.json" '"switch_fail_zone_after": "vado_gris_b"'
check ol-shot    "$RES/oldlost/02_switch_failed.png" .

# --- cleanup ----------------------------------------------------------------
kill $ZONE_B_PID 2>/dev/null
kill $BOT_PID 2>/dev/null
wait $BOT_PID 2>/dev/null

note "summary"
if [ "$FAILURES" -eq 0 ]; then
  echo "HANDOFF_MATRIX=PASS"
  exit 0
fi
echo "HANDOFF_MATRIX=FAIL ($FAILURES checks)"
exit 1
