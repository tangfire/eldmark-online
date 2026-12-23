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
SCEN="$OUT/$LABEL"
BIN="$OUT/_bin"
mkdir -p "$SCEN" "$BIN"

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
      "$SCEN/bot.json" "$SCEN/summary.json"
"$BIN/go-zone$EXE" \
  -addr "127.0.0.1:$ZPORT" -metrics "127.0.0.1:$MPORT" \
  -ticket-key "$TICKET_KEY" -zone vado_gris -max-players 64 \
  -npc -fortress -fortress-store file -fortress-state "$SCEN/fortress-state.json" \
  -join-loadout mixed -acceptance-control -run-id "$LABEL" \
  > "$SCEN/zone.log" 2>&1 &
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

"$BIN/m7-loadbot$EXE" \
  -addr "127.0.0.1:$ZPORT" -zone vado_gris -ticket-key "$TICKET_KEY" \
  -clients "$CLIENTS" -warmup "$WARMUP" -duration "$DURATION" \
  -report "$SCEN/bot.json" \
  -metrics-url "http://127.0.0.1:$MPORT/metrics" \
  -window-reset-url "http://127.0.0.1:$MPORT/debug/window/reset" \
  -out-dir "$SCEN" > "$SCEN/bot.log" 2>&1
BOTRC=$?
cleanup
trap - EXIT
if [ "$BOTRC" -ne 0 ]; then
  echo "loadbot failed rc=$BOTRC (see $SCEN/bot.log)" >&2
  tail -5 "$SCEN/bot.log" >&2
  exit "$BOTRC"
fi
[ -s "$SCEN/fortress-state.json" ] || { echo "fortress state file missing/empty" >&2; exit 1; }

"$PY" "$ROOT/scripts/m7_standalone_summary.py" --scenario "$SCEN" --clients "$CLIENTS" \
  --label "$LABEL" | tee "$SCEN/summary.txt"
