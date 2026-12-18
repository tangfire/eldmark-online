#!/usr/bin/env bash
# M6-2B chat acceptance (M6-2B-CHAT.md §3 and 交付).
#
#   phase0 — minimal integration against the REAL Nakama plugin: the
#            socket RPC context carries the session id, the server can
#            join the caller into the chat stream and StreamSend a
#            directed push that the client receives (chat_probe).
#   later phases (added as they land) — four-account matrix through the
#            real input box, zone routing, switch/reconnect recovery.
#
# Every run writes to its OWN results directory (test-results/m6-2b/
# run-<timestamp>/ by default — previous runs are never overwritten) and
# only kills processes this script starts.
#
# Usage: ZONE_TICKET_KEY=... bash scripts/m6_chat_e2e.sh   (from eldmark-online/)
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GODOT="${GODOT:-$ROOT/../.tools/Godot_v4.7.2-stable_win64.exe}"
KEY="${ZONE_TICKET_KEY:-m6-chat-key-2026}"
RUN_ID="$(date +%Y%m%d-%H%M%S)"
RES="${E2E_RESULTS:-$ROOT/test-results/m6-2b/run-$RUN_ID}"
CLIENT="$ROOT/godot-client"
NAKAMA="127.0.0.1:8450"
mkdir -p "$RES/client"
echo "results: $RES"

echo "== clean leftovers (Godot procs + zone ports only) =="
taskkill //IM Godot_v4.7.2-stable_win64.exe //F >/dev/null 2>&1
for port in 24700 24701 24702 24703; do
  for pid in $(netstat -ano | grep ":$port" | grep -oE "[0-9]+$" | sort -u); do
    taskkill //PID "$pid" //F >/dev/null 2>&1
  done
done
sleep 1

echo "== start nakama (plugin rebuilt with the chat RPCs) =="
(cd "$ROOT/nakama-server" && ZONE_TICKET_KEY="$KEY" ZONE_ID=vado_gris_a \
  docker compose up -d --build postgres nakama) || exit 1
st=""
for _i in $(seq 1 40); do
  st=$(docker inspect -f '{{.State.Health.Status}}' template_nk_backend 2>/dev/null)
  [ "$st" = "healthy" ] && break
  sleep 3
done
echo "nakama=$st"
[ "$st" = "healthy" ] || exit 1

echo "== reset storage (fresh accounts per run) =="
docker exec template_nk_postgres psql -U postgres -d nakama -c \
  "DELETE FROM storage WHERE collection='eldmark';" >/dev/null 2>&1 || true

echo "== phase 0: minimal integration probe (ctx + directed delivery) =="
"$GODOT" --headless --path "$CLIENT" -s res://tools/chat_probe.gd -- \
  --host=$NAKAMA --report="$RES/probe.json" > "$RES/client/probe.log" 2>&1
PROBE_RC=$?
echo "probe rc=$PROBE_RC"
tail -5 "$RES/client/probe.log"

if [ "$PROBE_RC" -eq 0 ] && grep -q '"ok": true' "$RES/probe.json" 2>/dev/null \
  && grep -q '"has_session": true' "$RES/probe.json" 2>/dev/null \
  && grep -q '"echoed": true' "$RES/probe.json" 2>/dev/null; then
  echo "CHAT_PHASE0=PASS"
else
  echo "CHAT_PHASE0=FAIL"
  cat "$RES/probe.json" 2>/dev/null || tail -20 "$RES/client/probe.log"
  exit 1
fi
