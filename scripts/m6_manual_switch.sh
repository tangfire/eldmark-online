#!/usr/bin/env bash
# M6-1A manual acceptance: a NORMAL Godot client (no --e2e role, no driver)
# switches A -> B -> A through the real game menus, driven only by input
# events (Esc, pointer clicks). Evidence: the probe's report and the menu
# screenshots at every step.
# Usage: ZONE_TICKET_KEY=... bash scripts/m6_manual_switch.sh   (from eldmark-online/)
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GODOT="${GODOT:-$ROOT/../.tools/Godot_v4.7.2-stable_win64.exe}"
KEY="${ZONE_TICKET_KEY:-m6-manual-key-2026}"
RES="${E2E_RESULTS:-$ROOT/test-results/m6-manual-switch}"
CLIENT="$ROOT/godot-client"
rm -rf "$RES"
mkdir -p "$RES/client"

echo "== build go-zone =="
(cd "$ROOT/go-zone-server" && go build -o /tmp/go-zone.exe ./cmd/go-zone) || exit 1

echo "== clean leftovers =="
taskkill //IM Godot_v4.7.2-stable_win64.exe //F >/dev/null 2>&1
# Zone ports only — never 8450/8449: those listeners are Docker's own
# forwards for the nakama container (killing them kills the engine pipe).
for port in 24700 24701 24702 24703; do
  for pid in $(netstat -ano | grep ":$port" | grep -oE "[0-9]+$" | sort -u); do
    taskkill //PID "$pid" //F >/dev/null 2>&1
  done
done
sleep 1

echo "== start nakama =="
(cd "$ROOT/nakama-server" && ZONE_TICKET_KEY="$KEY" ZONE_ID=vado_gris_a \
  docker compose up -d --build postgres nakama) || exit 1
st=""
for i in $(seq 1 40); do
  st=$(docker inspect -f '{{.State.Health.Status}}' template_nk_backend 2>/dev/null)
  [ "$st" = "healthy" ] && break; sleep 3
done
echo "nakama=$st"
[ "$st" = "healthy" ] || exit 1

echo "== start zone A (24700/24701) =="
/tmp/go-zone.exe -addr 127.0.0.1:24700 -metrics 127.0.0.1:24701 -zone vado_gris_a \
  -ticket-key "$KEY" -nakama-addr=127.0.0.1:8450 > "$RES/zone_a.log" 2>&1 &
ZONE_A_PID=$!
echo "== start zone B (24702/24703) =="
/tmp/go-zone.exe -addr 127.0.0.1:24702 -metrics 127.0.0.1:24703 -zone vado_gris_b \
  -ticket-key "$KEY" -nakama-addr=127.0.0.1:8450 > "$RES/zone_b.log" 2>&1 &
ZONE_B_PID=$!

a=""; b=""
for i in $(seq 1 30); do
  a=$(curl -sf http://127.0.0.1:24701/status 2>/dev/null || true)
  b=$(curl -sf http://127.0.0.1:24703/status 2>/dev/null || true)
  [ -n "$a" ] && [ -n "$b" ] && break
  sleep 1
done
[ -n "$a" ] && [ -n "$b" ] || { echo "zones not serving"; kill $ZONE_A_PID $ZONE_B_PID 2>/dev/null; exit 1; }
sleep 3 # heartbeats into the registry

echo "== normal client with the menu probe =="
"$GODOT" --path "$CLIENT" -- --nakama=127.0.0.1:8450 --device-id=manual-device-0001 \
  --name=Manual --realm=vardheim --zone=vado_gris_a \
  --menu-probe --e2e-report="$RES/client/report.json" \
  --e2e-shots="$RES/client" > "$RES/client/client.log" 2>&1
PROBE_RC=$?
echo "probe rc=$PROBE_RC"

curl -s http://127.0.0.1:24701/status > "$RES/zone_a_status.json" 2>/dev/null
curl -s http://127.0.0.1:24703/status > "$RES/zone_b_status.json" 2>/dev/null
kill $ZONE_A_PID $ZONE_B_PID 2>/dev/null

echo "== report =="
cat "$RES/client/report.json" 2>/dev/null || tail -30 "$RES/client/client.log"
echo
echo "== screenshots =="
ls -1 "$RES/client"/*.png 2>/dev/null

# The report must say ok, and both legs must have their menu evidence.
if [ "$PROBE_RC" -eq 0 ] && \
  grep -q '"ok": true' "$RES/client/report.json" 2>/dev/null && \
  [ -f "$RES/client/01_world.png" ] && \
  [ -f "$RES/client/02_ida_menu.png" ] && \
  [ -f "$RES/client/03_ida_zone_list.png" ] && \
  [ -f "$RES/client/04_ida_switching.png" ] && \
  [ -f "$RES/client/05_ida_result.png" ] && \
  [ -f "$RES/client/02_vuelta_menu.png" ] && \
  [ -f "$RES/client/03_vuelta_zone_list.png" ] && \
  [ -f "$RES/client/05_vuelta_result.png" ]; then
  echo "MANUAL_SWITCH=PASS"
  exit 0
fi
echo "MANUAL_SWITCH=FAIL"
exit 1
