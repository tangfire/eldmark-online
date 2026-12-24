#!/usr/bin/env bash
# M7-02 §D: standalone Zone process + standalone bot process fixed-length load.
# Both binaries are real processes; the bot speaks the TickFire UDP wire and
# mints valid tickets with the shared acceptance key (verifier unchanged).
#
# Usage:
#   M7_LOAD_OUT=<dir> M7_LOAD_LABEL=standalone_16 \
#   M7_LOAD_CLIENTS=16 M7_LOAD_WARMUP=20s M7_LOAD_DURATION=600s \
#   bash scripts/m7_standalone_load.sh
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${M7_LOAD_OUT:?set M7_LOAD_OUT to the evidence directory}"
LABEL="${M7_LOAD_LABEL:-standalone}"
CLIENTS="${M7_LOAD_CLIENTS:-16}"
WARMUP="${M7_LOAD_WARMUP:-15s}"
DURATION="${M7_LOAD_DURATION:-60s}"
TICKET_KEY="${M7_LOAD_TICKET_KEY:-m7-standalone-key}"
LOAD_NPCS="${M7_LOAD_NPCS:-0}"
LOAD_NPC_HP="${M7_LOAD_NPC_HP:-4000}"
LOAD_NPC_RESPAWN="${M7_LOAD_NPC_RESPAWN:-4s}"
LOAD_NPC_RADIUS="${M7_LOAD_NPC_RADIUS:-3.5}"
LOAD_AIM="${M7_LOAD_AIM:-dummy}"
LOAD_DIAG="${M7_LOAD_DIAG:-0}"
LOAD_DIAG_SLOW="${M7_LOAD_DIAG_SLOW:-8ms}"
LOAD_DIAG_MAX="${M7_LOAD_DIAG_MAX:-256}"
LOAD_SAMPLE="${M7_LOAD_SAMPLE_INTERVAL:-1s}"
LOAD_FIRE_MODE="${M7_LOAD_FIRE_MODE:-random}"
LOAD_NAV_DIAG_SLOW="${M7_LOAD_NAV_DIAG_SLOW:-0s}"
LOAD_NAV_DIAG_MAX="${M7_LOAD_NAV_DIAG_MAX:-128}"
LOAD_NAV_FAIL_RING="${M7_LOAD_NAV_FAIL_RING:-64}"
# M7-05 protocol experiment switches (default 0 keeps exact v3 behavior).
ZONE_EVENT_BATCH="${M7_ZONE_EVENT_BATCH:-0}"
ZONE_EVENT_ACK_BATCH="${M7_ZONE_EVENT_ACK_BATCH:-0}"
ZONE_SEND_STATS="${M7_ZONE_SEND_STATS:-0}"
LOAD_EVENT_BATCH="${M7_LOAD_EVENT_BATCH:-0}"
LOAD_ACK_BATCH="${M7_LOAD_ACK_BATCH:-0}"
LOAD_DRAIN="${M7_LOAD_DRAIN:-2s}"
IMPAIR_RTT="${M7_ZONE_IMPAIR_RTT:-0ms}"
IMPAIR_JITTER="${M7_ZONE_IMPAIR_JITTER:-0ms}"
IMPAIR_LOSS="${M7_ZONE_IMPAIR_LOSS:-0}"
IMPAIR_DUP="${M7_ZONE_IMPAIR_DUP:-0}"
IMPAIR_SEED="${M7_ZONE_IMPAIR_SEED:-1}"
SCEN="$OUT/$LABEL"
BIN="$OUT/_bin"
mkdir -p "$SCEN" "$BIN"
# Resolve absolute paths: the build runs inside go-zone-server (cd below), so a
# relative OUT would write binaries to a different directory than the one the
# script later executes.
OUT="$(cd "$OUT" && pwd)"
SCEN="$OUT/$LABEL"
BIN="$OUT/_bin"

PY="$(command -v python || command -v python3 || true)"
[ -n "$PY" ] || { echo "python required" >&2; exit 2; }
EXE=""
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) EXE=".exe" ;; esac

( cd "$ROOT/go-zone-server" && go build -o "$BIN/go-zone$EXE" ./cmd/go-zone \
  && go build -o "$BIN/m7-loadbot$EXE" ./cmd/m7-loadbot ) > "$SCEN/build.log" 2>&1 \
  || { echo "build failed (see $SCEN/build.log)" >&2; exit 1; }

PORTS="$("$PY" - <<'PY'
import socket
udp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
udp.bind(("127.0.0.1", 0))
zport = udp.getsockname()[1]
tcp = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
while True:
    tcp.close()
    tcp = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    tcp.bind(("127.0.0.1", 0))
    mport = tcp.getsockname()[1]
    if mport != zport:
        break
print(zport, mport)
tcp.close()
udp.close()
PY
)"
read -r ZPORT MPORT <<< "$(printf '%s' "$PORTS" | tr -d '\r')"

rm -f "$SCEN/fortress-state.json" "$SCEN/zone-metrics-start.txt" "$SCEN/zone-metrics-end.txt" \
      "$SCEN/bot.json" "$SCEN/summary.json" "$SCEN/nav-failures.json" "$SCEN/nav-slow.json" "$SCEN/zone-tick-diag.json" "$SCEN/zone-tick-diag-start.json"
ZONE_ARGS=(
  -addr "127.0.0.1:$ZPORT" -metrics "127.0.0.1:$MPORT"
  -ticket-key "$TICKET_KEY" -zone vado_gris -max-players 64
  -join-loadout mixed -acceptance-control -run-id "$LABEL"
  -nav-diag-slow "$LOAD_NAV_DIAG_SLOW" -nav-diag-max "$LOAD_NAV_DIAG_MAX" -nav-fail-ring "$LOAD_NAV_FAIL_RING"
)
if [ "$LOAD_NPCS" -gt 0 ]; then
  # M7-03 sustained NPC load fixture: explicit test configuration recorded in
  # the report; bots use -aim=nearest to fight these NPCs directly.
  ZONE_ARGS+=( -dummy=false -load-npcs "$LOAD_NPCS" -load-npc-hp "$LOAD_NPC_HP"
    -load-npc-respawn "$LOAD_NPC_RESPAWN" -load-npc-radius "$LOAD_NPC_RADIUS" )
else
  # M7-02 natural kill scenario (bandit + fortress), unchanged.
  ZONE_ARGS+=( -npc -fortress -fortress-store file -fortress-state "$SCEN/fortress-state.json" )
fi
if [ "$LOAD_DIAG" = "1" ]; then
  ZONE_ARGS+=( -tick-diag -tick-diag-slow "$LOAD_DIAG_SLOW" -tick-diag-max-slow "$LOAD_DIAG_MAX" )
fi
if [ "$ZONE_SEND_STATS" = "1" ]; then
  ZONE_ARGS+=( -send-stats )
fi
if [ "$ZONE_EVENT_BATCH" = "1" ]; then
  ZONE_ARGS+=( -event-batch )
fi
if [ "$ZONE_EVENT_ACK_BATCH" = "1" ]; then
  ZONE_ARGS+=( -event-ack-batch )
fi
if [ "$IMPAIR_RTT" != "0ms" ] || [ "$IMPAIR_JITTER" != "0ms" ] || [ "$IMPAIR_LOSS" != "0" ] || [ "$IMPAIR_DUP" != "0" ]; then
  ZONE_ARGS+=( -impair-rtt "$IMPAIR_RTT" -impair-jitter "$IMPAIR_JITTER" -impair-loss "$IMPAIR_LOSS" -impair-dup "$IMPAIR_DUP" -impair-seed "$IMPAIR_SEED" )
fi
"$BIN/go-zone$EXE" "${ZONE_ARGS[@]}" > "$SCEN/zone.log" 2>&1 &
ZPID=$!
cleanup() {
  if kill -0 "$ZPID" 2>/dev/null; then
    kill "$ZPID" 2>/dev/null || true
    wait "$ZPID" 2>/dev/null || true
  fi
}
trap cleanup EXIT

UP=0
for _ in $(seq 1 150); do
  if curl -fsS --max-time 1 "http://127.0.0.1:$MPORT/metrics" 2>/dev/null | grep -q '^game_zone_info '; then
    UP=1
    break
  fi
  sleep 0.1
done
[ "$UP" = "1" ] || { echo "zone metrics did not come up" >&2; tail -20 "$SCEN/zone.log" >&2; exit 1; }

BOT_ARGS=(
  -addr "127.0.0.1:$ZPORT" -zone vado_gris -ticket-key "$TICKET_KEY"
  -clients "$CLIENTS" -warmup "$WARMUP" -duration "$DURATION"
  -report "$SCEN/bot.json" -aim "$LOAD_AIM" -fire-mode "$LOAD_FIRE_MODE" -sample-interval "$LOAD_SAMPLE"
  -metrics-url "http://127.0.0.1:$MPORT/metrics"
  -window-reset-url "http://127.0.0.1:$MPORT/debug/window/reset"
  -out-dir "$SCEN"
)
if [ "$LOAD_DIAG" = "1" ]; then
  BOT_ARGS+=( -diag-url "http://127.0.0.1:$MPORT/debug/tick-diag" -diag-out "$SCEN/zone-tick-diag.json" )
fi
if [ "$LOAD_EVENT_BATCH" = "1" ]; then
  BOT_ARGS+=( -event-batch )
fi
if [ "$LOAD_ACK_BATCH" = "1" ]; then
  BOT_ARGS+=( -ack-batch )
fi
BOT_ARGS+=( -drain "$LOAD_DRAIN" )
set +e
"$BIN/m7-loadbot$EXE" "${BOT_ARGS[@]}" > "$SCEN/bot.log" 2>&1
BOTRC=$?
set -e
curl -fsS --max-time 2 "http://127.0.0.1:$MPORT/debug/nav-failures" > "$SCEN/nav-failures.json" 2>/dev/null || true
curl -fsS --max-time 2 "http://127.0.0.1:$MPORT/debug/nav-slow" > "$SCEN/nav-slow.json" 2>/dev/null || true
curl -fsS --max-time 2 "http://127.0.0.1:$MPORT/debug/input-results" > "$SCEN/input-results.json" 2>/dev/null || true
curl -fsS --max-time 2 "http://127.0.0.1:$MPORT/debug/tick-snapshot" > "$SCEN/tick-snapshot-end.json" 2>/dev/null || true
if [ "$LOAD_DIAG" = "1" ] && [ ! -s "$SCEN/zone-tick-diag.json" ]; then
  curl -fsS --max-time 2 "http://127.0.0.1:$MPORT/debug/tick-diag" > "$SCEN/zone-tick-diag.json" 2>/dev/null || true
fi
cleanup
trap - EXIT
if [ "$BOTRC" -ne 0 ]; then
  echo "loadbot failed rc=$BOTRC (see $SCEN/bot.log)" >&2
  tail -5 "$SCEN/bot.log" >&2
  exit "$BOTRC"
fi
if [ "$LOAD_NPCS" -le 0 ]; then
  [ -s "$SCEN/fortress-state.json" ] || { echo "fortress state file missing/empty" >&2; exit 1; }
fi

SUMMARY_ARGS=(--scenario "$SCEN" --clients "$CLIENTS" --label "$LABEL")
if [ "$LOAD_NPCS" -gt 0 ]; then SUMMARY_ARGS+=(--require-npc-load); fi
if [ "$LOAD_NPCS" -gt 0 ]; then SUMMARY_ARGS+=(--npc-config "npcs=$LOAD_NPCS hp=$LOAD_NPC_HP respawn=$LOAD_NPC_RESPAWN radius=$LOAD_NPC_RADIUS center=0,10.2,-11 aim=$LOAD_AIM"); fi
"$PY" "$ROOT/scripts/m7_standalone_summary.py" "${SUMMARY_ARGS[@]}" | tee "$SCEN/summary.txt"
