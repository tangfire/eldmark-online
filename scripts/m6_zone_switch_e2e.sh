#!/usr/bin/env bash
# M6-1 E2E: Nakama + TWO Go zones (vado_gris_a / vado_gris_b) + the live
# control-plane test (register/allocate/handoff/kill->lost->restart) + two
# real Godot clients switching A -> B and back (M6-1A): handoff_save barrier,
# rollback probes, LEAVE to A only after the new spawn in B has landed, the
# rapid return leg with the daily reward claimed inside the switch window,
# and the observer watching its companion leave and re-enter.
# Usage: ZONE_TICKET_KEY=... bash scripts/m6_zone_switch_e2e.sh   (from eldmark-online/)
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GODOT="${GODOT:-$ROOT/../.tools/Godot_v4.7.2-stable_win64.exe}"
KEY="${ZONE_TICKET_KEY:-m6-e2e-key-2026}"
RES="${E2E_RESULTS:-$ROOT/test-results/m6-zone-switch}"
CLIENT="$ROOT/godot-client"
# Fresh evidence per run: the join-order gate below keys off the attacker's
# first screenshot, which a previous run could leave behind.
rm -rf "$RES/attacker" "$RES/observer"
mkdir -p "$RES/attacker" "$RES/observer"

echo "== build go-zone =="
(cd "$ROOT/go-zone-server" && go build -o /tmp/go-zone.exe ./cmd/go-zone) || exit 1

echo "== clean leftovers =="
taskkill //IM Godot_v4.7.2-stable_win64.exe //F >/dev/null 2>&1
for port in 24700 24701 24702 24703 24710 24711 24712 24713; do
  for pid in $(netstat -ano | grep ":$port" | grep -oE "[0-9]+$" | sort -u); do
    taskkill //PID "$pid" //F >/dev/null 2>&1
  done
done
sleep 1

echo "== start nakama =="
(cd "$ROOT/nakama-server" && ZONE_TICKET_KEY="$KEY" ZONE_ID=vado_gris_a \
  docker compose up -d --build postgres nakama) || exit 1
for i in $(seq 1 40); do
  st=$(docker inspect -f '{{.State.Health.Status}}' template_nk_backend 2>/dev/null)
  [ "$st" = "healthy" ] && break; sleep 3
done
echo "nakama=$st"
[ "$st" = "healthy" ] || exit 1

# Fresh profiles: the volume persists between runs and both the live test
# and the driver assert pristine baselines.
echo "== reset progression profiles =="
docker exec template_nk_postgres psql -U postgres -d nakama -c \
  "DELETE FROM storage WHERE collection='eldmark';" >/dev/null 2>&1 || true

echo "== start zone A (24700/24701) =="
# Same slice as m3 (npc, passive fortress, short gate/capture) so the whole
# pre-switch journey is replayed; -zone pins the registry record's id.
/tmp/go-zone.exe -addr 127.0.0.1:24700 -metrics 127.0.0.1:24701 -zone vado_gris_a \
  -ticket-key "$KEY" -nakama-addr=127.0.0.1:8450 \
  -npc -npc-respawn=6s \
  -fortress -fort-passive-garrison -fort-gate-health=100 -fort-capture-s=8s \
  > "$RES/zone_a.log" 2>&1 &
ZONE_A_PID=$!

echo "== start zone B (24702/24703) =="
# Minimal destination: the training dummy (default) backs the post-switch
# combat proof; no npc/fortress choreography lives here.
/tmp/go-zone.exe -addr 127.0.0.1:24702 -metrics 127.0.0.1:24703 -zone vado_gris_b \
  -ticket-key "$KEY" -nakama-addr=127.0.0.1:8450 \
  > "$RES/zone_b.log" 2>&1 &
ZONE_B_PID=$!

echo "== wait both zones serving /status =="
a=""; b=""
for i in $(seq 1 30); do
  a=$(curl -sf http://127.0.0.1:24701/status 2>/dev/null || true)
  b=$(curl -sf http://127.0.0.1:24703/status 2>/dev/null || true)
  [ -n "$a" ] && [ -n "$b" ] && break
  sleep 1
done
[ -n "$a" ] && [ -n "$b" ] || { echo "zones not serving /status"; kill $ZONE_A_PID $ZONE_B_PID 2>/dev/null; exit 1; }
echo "zone_a=$a"
echo "zone_b=$b"
# First heartbeat is immediate; give the registry a beat or two on top.
sleep 3

echo "== live control-plane test (register/allocate/handoff/kill-lost-restart) =="
(cd "$ROOT/go-zone-server" && MULTI_ZONE_E2E=1 NAKAMA_HTTP=127.0.0.1:8450 \
  ZONE_TICKET_KEY="$KEY" go test -count=1 -v -timeout 5m \
  -run TestMultiZoneLive ./internal/e2e/) > "$RES/live_control.log" 2>&1
LIVE_RC=$?
tail -50 "$RES/live_control.log"
if [ "$LIVE_RC" -ne 0 ]; then
  echo "live control test FAILED (rc=$LIVE_RC)"
  kill $ZONE_A_PID $ZONE_B_PID 2>/dev/null
  exit 1
fi

echo "== start attacker (--zone=vado_gris_a) =="
"$GODOT" --path "$CLIENT" -- --nakama=127.0.0.1:8450 --device-id=atk-device-0001 \
  --name=Ana --realm=vardheim --zone=vado_gris_a \
  --e2e=attacker --e2e-report="$RES/attacker/report.json" \
  --e2e-shots="$RES/attacker" > "$RES/attacker/client.log" 2>&1 &
ATK_PID=$!

# The zone assigns session realms by join order (world.assignRealm: first
# joiner realm1, second realm2), while the driver compares against the
# --realm flags (vardheim=1, solmarch=2). The choreography therefore NEEDS
# the attacker to enter zone A first — wait for its world entry (the first
# screenshot lands after READY+SPAWN, so its realm is already assigned)
# before starting the observer. Starting both at once flips the order under
# load and the fortress capture then runs with the wrong realm on both sides.
echo "== wait for the attacker's spawn (join-order gate) =="
for i in $(seq 1 60); do
  [ -f "$RES/attacker/01_spawn.png" ] && break
  kill -0 $ATK_PID 2>/dev/null || break
  sleep 1
done
if [ ! -f "$RES/attacker/01_spawn.png" ]; then
  echo "attacker never spawned; see $RES/attacker/client.log"
  kill $ATK_PID 2>/dev/null
  kill $ZONE_A_PID $ZONE_B_PID 2>/dev/null
  exit 1
fi

echo "== start observer (--zone=vado_gris_a) =="
# Explicit zone for BOTH clients: least-loaded allocation would otherwise
# seat the observer in B before the switch phase runs.
"$GODOT" --path "$CLIENT" -- --nakama=127.0.0.1:8450 --device-id=obs-device-0001 \
  --name=Boris --realm=solmarch --zone=vado_gris_a \
  --e2e=observer --e2e-report="$RES/observer/report.json" \
  --e2e-shots="$RES/observer" > "$RES/observer/client.log" 2>&1 &
OBS_PID=$!

# Hard cap: wait until BOTH clients exit (the attacker finishes first); kill
# anything still alive at 540 s (fortress choreography + both rollback probes
# + the A->B switch with peer waits + the A->B->A return with the observer's
# leave/return leg).
for i in $(seq 1 540); do
  o=0; a=0
  kill -0 $OBS_PID 2>/dev/null || o=1
  kill -0 $ATK_PID 2>/dev/null || a=1
  [ "$o" = "1" ] && [ "$a" = "1" ] && break
  sleep 1
done
kill -0 $OBS_PID 2>/dev/null && { kill $OBS_PID; echo "observer timeout"; }
kill -0 $ATK_PID 2>/dev/null && { kill $ATK_PID; echo "attacker timeout"; }
wait $OBS_PID 2>/dev/null; OBS_RC=$?
wait $ATK_PID 2>/dev/null; ATK_RC=$?

echo "== status snapshots =="
curl -s http://127.0.0.1:24701/status > "$RES/zone_a_status.json" 2>/dev/null
curl -s http://127.0.0.1:24703/status > "$RES/zone_b_status.json" 2>/dev/null
curl -s http://127.0.0.1:24701/metrics > "$RES/zone_a_metrics.txt" 2>/dev/null
curl -s http://127.0.0.1:24703/metrics > "$RES/zone_b_metrics.txt" 2>/dev/null
echo "zone_a_status=$(cat "$RES/zone_a_status.json" 2>/dev/null)"
echo "zone_b_status=$(cat "$RES/zone_b_status.json" 2>/dev/null)"
kill $ZONE_A_PID $ZONE_B_PID 2>/dev/null

echo "== reports =="
echo "--- attacker (rc=$ATK_RC) ---"; cat "$RES/attacker/report.json" 2>/dev/null || tail -25 "$RES/attacker/client.log"
echo "--- observer (rc=$OBS_RC) ---"; cat "$RES/observer/report.json" 2>/dev/null || tail -25 "$RES/observer/client.log"

# m3 journey keys (the pre-switch path must still hold) + the M6-1 switch
# keys: both roles prove save barrier, rollback and the state snapshot; the
# attacker additionally proves the post-switch combat and both see the peer
# land in B. Zone A must have served as the origin.
[ -f "$RES/attacker/report.json" ] && [ -f "$RES/observer/report.json" ] && \
  grep -q '"ok": true' "$RES/attacker/report.json" && \
  grep -q '"ok": true' "$RES/observer/report.json" && \
  grep -q '"fortress_captured": true' "$RES/attacker/report.json" && \
  grep -q '"fortress_gate_broken": true' "$RES/observer/report.json" && \
  grep -q '"progression_settled": true' "$RES/attacker/report.json" && \
  grep -q '"progression_equipped": true' "$RES/attacker/report.json" && \
  grep -q '"quest_claimed": true' "$RES/attacker/report.json" && \
  grep -q '"quest_prereq_denied": true' "$RES/attacker/report.json" && \
  grep -q '"handoff_dup": true' "$RES/attacker/report.json" && \
  grep -q '"handoff_dup": true' "$RES/observer/report.json" && \
  grep -q '"zone_switched": true' "$RES/attacker/report.json" && \
  grep -q '"zone_switched": true' "$RES/observer/report.json" && \
  grep -q '"zone_switch_target": "vado_gris_b"' "$RES/attacker/report.json" && \
  grep -q '"zone_switch_target": "vado_gris_b"' "$RES/observer/report.json" && \
  grep -q '"zone_switch_state_match": true' "$RES/attacker/report.json" && \
  grep -q '"zone_switch_state_match": true' "$RES/observer/report.json" && \
  grep -q '"zone_switch_rollback": true' "$RES/attacker/report.json" && \
  grep -q '"zone_switch_rollback": true' "$RES/observer/report.json" && \
  grep -q '"zone_switch_combat": true' "$RES/attacker/report.json" && \
  grep -q '"zone_switch_peer": true' "$RES/attacker/report.json" && \
  grep -q '"zone_switch_peer": true' "$RES/observer/report.json" && \
  [ -f "$RES/attacker/10_zone_switch.png" ] && \
  grep -q '"zone_switch_ramp": true' "$RES/attacker/report.json" && \
  grep -q '"zone_switch_ramp_seen": true' "$RES/observer/report.json" && \
  [ -f "$RES/observer/10_zone_switch.png" ] && \
  grep -q '"zone_switch_return": true' "$RES/attacker/report.json" && \
  grep -q '"zone_switch_return": true' "$RES/observer/report.json" && \
  grep -q '"zone_switch_return_target": "vado_gris_a"' "$RES/attacker/report.json" && \
  grep -q '"zone_switch_return_target": "vado_gris_a"' "$RES/observer/report.json" && \
  grep -q '"zone_switch_return_peer": true' "$RES/attacker/report.json" && \
  grep -q '"zone_switch_return_peer": true' "$RES/observer/report.json" && \
  grep -q '"zone_switch_return_peer_left": true' "$RES/observer/report.json" && \
  grep -q '"zone_switch_return_state_match": true' "$RES/attacker/report.json" && \
  grep -q '"zone_switch_return_state_match": true' "$RES/observer/report.json" && \
  grep -q '"zone_switch_busy_guard": true' "$RES/attacker/report.json" && \
  grep -q '"zone_switch_reward": true' "$RES/attacker/report.json" && \
  grep -qE '"zone_switch_reward_xp": [1-9][0-9]*' "$RES/attacker/report.json" && \
  [ -f "$RES/attacker/10b_zone_return.png" ] && \
  [ -f "$RES/observer/10b_zone_return.png" ] && \
  echo "M6-1A acceptance PASS"
