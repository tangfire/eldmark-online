#!/usr/bin/env bash
# M3 graphical E2E: Nakama + Go Zone + two real Godot clients (attacker/observer).
# Usage: ZONE_TICKET_KEY=... bash scripts/m3_e2e.sh   (from eldmark-online/)
# Optional link impairment (m4), injected server-side by the Go Zone:
#   ZONE_IMPAIR_RTT=100ms ZONE_IMPAIR_JITTER=20ms ZONE_IMPAIR_LOSS=0.05 \
#   ZONE_IMPAIR_DUP=0.03 ZONE_IMPAIR_SEED=7 E2E_RESULTS=.../test-results/m3-impair \
#   bash scripts/m3_e2e.sh
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GODOT="${GODOT:-$ROOT/../.tools/Godot_v4.7.2-stable_win64.exe}"
KEY="${ZONE_TICKET_KEY:-m3-e2e-key-2026}"
RES="${E2E_RESULTS:-$ROOT/test-results/m3}"
CLIENT="$ROOT/godot-client"
mkdir -p "$RES/attacker" "$RES/observer"

IMPAIR_ARGS=()
[ -n "${ZONE_IMPAIR_RTT:-}" ]    && IMPAIR_ARGS+=(-impair-rtt "$ZONE_IMPAIR_RTT")
[ -n "${ZONE_IMPAIR_JITTER:-}" ] && IMPAIR_ARGS+=(-impair-jitter "$ZONE_IMPAIR_JITTER")
[ -n "${ZONE_IMPAIR_LOSS:-}" ]   && IMPAIR_ARGS+=(-impair-loss "$ZONE_IMPAIR_LOSS")
[ -n "${ZONE_IMPAIR_DUP:-}" ]    && IMPAIR_ARGS+=(-impair-dup "$ZONE_IMPAIR_DUP")
[ -n "${ZONE_IMPAIR_SEED:-}" ]   && IMPAIR_ARGS+=(-impair-seed "$ZONE_IMPAIR_SEED")
[ ${#IMPAIR_ARGS[@]} -gt 0 ] && echo "== impairment: ${IMPAIR_ARGS[*]} =="

# Extra zone flags for diagnostics (M6-1A §4.2), e.g.
#   ZONE_EXTRA_ARGS='-debug-inputs' bash scripts/m3_e2e.sh
EXTRA_ARGS=()
[ -n "${ZONE_EXTRA_ARGS:-}" ] && EXTRA_ARGS+=(${ZONE_EXTRA_ARGS})
[ ${#EXTRA_ARGS[@]} -gt 0 ] && echo "== extra zone args: ${EXTRA_ARGS[*]} =="

echo "== build go-zone =="
(cd "$ROOT/go-zone-server" && go build -o /tmp/go-zone.exe ./cmd/go-zone) || exit 1

echo "== clean leftovers =="
# Only Godot processes launched from THIS client tree (M6-1A §4.2: never a
# global kill — another project's editor or test must survive our cleanup).
powershell -Command "Get-CimInstance Win32_Process -Filter \"Name='Godot_v4.7.2-stable_win64.exe'\" | Where-Object { \$_.CommandLine -like '*godot-client*' } | ForEach-Object { Stop-Process -Id \$_.ProcessId -Force }" >/dev/null 2>&1
for pid in $(netstat -ano | grep ":24700" | grep -oE "[0-9]+$" | sort -u); do
  taskkill //PID "$pid" //F >/dev/null 2>&1
done
sleep 1

echo "== start go-zone =="
# -fortress: the M5 capture slice; -fort-passive-garrison keeps the
# defenders out of the choreography (they carry 100 HP and never fight);
# gate/capture are shortened so the graphical run finishes in minutes.
/tmp/go-zone.exe -addr 127.0.0.1:24700 -metrics 127.0.0.1:24701 -ticket-key "$KEY" \
  -npc -npc-respawn=6s \
  -fortress -fort-passive-garrison -fort-gate-health=100 -fort-capture-s=8s \
  -nakama-addr=127.0.0.1:8450 \
  "${IMPAIR_ARGS[@]}" "${EXTRA_ARGS[@]}" > "$RES/zone.log" 2>&1 &
ZONE_PID=$!

echo "== start nakama =="
(cd "$ROOT/nakama-server" && ZONE_TICKET_KEY="$KEY" docker compose up -d postgres nakama) || exit 1
for i in $(seq 1 40); do
  st=$(docker inspect -f '{{.State.Health.Status}}' template_nk_backend 2>/dev/null)
  [ "$st" = "healthy" ] && break; sleep 3
done
echo "nakama=$st"
[ "$st" = "healthy" ] || { kill $ZONE_PID; exit 1; }

# Fresh progression profiles: the volume persists between runs and the
# driver asserts a pristine level-1/0-XP baseline.
echo "== reset progression profiles =="
docker exec template_nk_postgres psql -U postgres -d nakama   -c "DELETE FROM storage WHERE collection='eldmark';" >/dev/null 2>&1 || true

echo "== start attacker =="
"$GODOT" --path "$CLIENT" -- --nakama=127.0.0.1:8450 --device-id=atk-device-0001 \
  --name=Ana --realm=vardheim \
  --e2e=attacker --e2e-report="$RES/attacker/report.json" \
  --e2e-shots="$RES/attacker" > "$RES/attacker/client.log" 2>&1 &
ATK_PID=$!
sleep 1

echo "== start observer =="
"$GODOT" --path "$CLIENT" -- --nakama=127.0.0.1:8450 --device-id=obs-device-0001 \
  --name=Boris --realm=solmarch \
  --e2e=observer --e2e-report="$RES/observer/report.json" \
  --e2e-shots="$RES/observer" > "$RES/observer/client.log" 2>&1 &
OBS_PID=$!

# Hard cap: wait until BOTH clients exit (the attacker finishes first); kill
# anything still alive at 300 s (the fortress choreography adds ~2 minutes).
for i in $(seq 1 300); do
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
echo "== zone metrics =="
curl -s http://127.0.0.1:24701/metrics > "$RES/zone_metrics.txt" 2>/dev/null
kill $ZONE_PID 2>/dev/null

echo "== reports =="
echo "--- attacker (rc=$ATK_RC) ---"; cat "$RES/attacker/report.json" 2>/dev/null || tail -25 "$RES/attacker/client.log"
echo "--- observer (rc=$OBS_RC) ---"; cat "$RES/observer/report.json" 2>/dev/null || tail -25 "$RES/observer/client.log"
[ -f "$RES/attacker/report.json" ] && [ -f "$RES/observer/report.json" ] && \
  grep -q '"ok": true' "$RES/attacker/report.json" && grep -q '"ok": true' "$RES/observer/report.json" && \
  grep -q '"fortress_captured": true' "$RES/attacker/report.json" && \
  grep -q '"fortress_gate_broken": true' "$RES/observer/report.json" && \
  grep -q '"progression_settled": true' "$RES/attacker/report.json" && \
  grep -q '"progression_equipped": true' "$RES/attacker/report.json" && \
  grep -q '"quest_claimed": true' "$RES/attacker/report.json" && \
  grep -q '"quest_prereq_denied": true' "$RES/attacker/report.json"
