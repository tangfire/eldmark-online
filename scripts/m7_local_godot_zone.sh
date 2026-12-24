#!/usr/bin/env bash
# M7-03 §B local real-transport demo (no Docker, no Nakama):
# independent cmd/go-zone process + real Godot headless client using the
# production GoZoneTransport/NetClient over UDP with a normal HMAC ticket.
# The zone verifies signature/zone/expiry/realm/nonce; this does not bypass
# formal identity checks and does not replace the BLOCKED two-window
# graphical acceptance.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${M7_LOCAL_OUT:-$ROOT/../test-results/m7-local-godot-zone/$(date +%Y%m%d-%H%M%S)}"
mkdir -p "$OUT"
KEY="${M7_LOCAL_TICKET_KEY:-m7-local-godot-key}"
PY="$(command -v python || command -v python3 || true)"
[ -n "$PY" ] || { echo "python required" >&2; exit 2; }
EXE=""
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) EXE=".exe" ;; esac

GODOT="${GODOT:-}"
if [ -z "$GODOT" ]; then
  for c in "$ROOT/../.tools/Godot_v4.7.2-stable_win64_console.exe" "$ROOT/.tools/Godot_v4.7.2-stable_win64_console.exe"; do
    if [ -x "$c" ]; then GODOT="$c"; break; fi
  done
fi
[ -n "$GODOT" ] && [ -x "$GODOT" ] || { echo "Godot console executable not found (set GODOT)" >&2; exit 2; }
bash "$ROOT/scripts/prepare_terrain3d.sh" --check > "$OUT/terrain3d-check.log" 2>&1 \
  || { echo "Terrain3D 1.0.2 native libraries missing/invalid (run scripts/prepare_terrain3d.sh --source=...)" >&2; exit 2; }
[ -s "$ROOT/godot-client/.godot/global_script_class_cache.cfg" ] \
  || { echo "Godot project not imported; run: $GODOT --headless --path godot-client --import" >&2; exit 2; }

( cd "$ROOT/go-zone-server" && go build -o "$OUT/go-zone$EXE" ./cmd/go-zone ) > "$OUT/build.log" 2>&1 \
  || { echo "build failed (see $OUT/build.log)" >&2; exit 1; }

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
TICKET="$("$PY" - "$KEY" <<'PY'
import base64, hashlib, hmac, json, os, sys, time
key = sys.argv[1].encode()
now = int(time.time())
claims = {
    "uid": "local-godot-probe", "cid": "local-char-1", "name": "GodotProbe",
    "zone": "vado_gris", "iat": now, "exp": now + 120,
    "n": os.urandom(12).hex(), "pv": 2, "rl": 1, "cr": "cr_localgodot0001",
}
body = base64.urlsafe_b64encode(json.dumps(claims, separators=(",", ":")).encode()).rstrip(b"=")
sig = base64.urlsafe_b64encode(hmac.new(key, body, hashlib.sha256).digest()).rstrip(b"=")
print((body + b"." + sig).decode())
PY
)"

ZONE_EXTRA=()
PROBE_EXTRA=()
if [ "${M7_LOCAL_EVENT_BATCH:-0}" = "1" ]; then
  ZONE_EXTRA+=( -event-batch )
  if [ "${M7_LOCAL_EVENT_ACK_BATCH:-0}" = "1" ]; then ZONE_EXTRA+=( -event-ack-batch ); fi
  PROBE_EXTRA+=( --event-batch )
fi
"$OUT/go-zone$EXE" -addr "127.0.0.1:$ZPORT" -metrics "127.0.0.1:$MPORT" \
  -ticket-key "$KEY" -zone vado_gris -dummy=false -npc -npc-passive -npc-respawn 8s \
  -heartbeat 0s "${ZONE_EXTRA[@]}" > "$OUT/zone.log" 2>&1 &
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
[ "$UP" = "1" ] || { echo "zone metrics did not come up" >&2; tail -20 "$OUT/zone.log" >&2; exit 1; }

set +e
"$GODOT" --headless --path "$ROOT/godot-client" -s res://tools/m7_local_zone_probe.gd -- \
  --host=127.0.0.1 --port="$ZPORT" --ticket="$TICKET" --name=GodotProbe --realm=1 --hold-ms=2500 "${PROBE_EXTRA[@]}" \
  > "$OUT/godot-probe.log" 2>&1
GRC=$?
set -e
curl -fsS --max-time 2 "http://127.0.0.1:$MPORT/metrics" > "$OUT/zone-metrics.txt" 2>/dev/null || true
cleanup
trap - EXIT
if [ "$GRC" -ne 0 ]; then
  echo "GODOT_LOCAL_ZONE=FAIL rc=$GRC" | tee -a "$OUT/godot-probe.log"
  tail -30 "$OUT/godot-probe.log" >&2
  exit "$GRC"
fi
grep -E 'GODOT_GO_ZONE_PROBE_(WELCOME|SPAWN|OK|FAIL)' "$OUT/godot-probe.log" | tee "$OUT/result.txt"
if ! grep -q '^GODOT_GO_ZONE_PROBE_OK ' "$OUT/godot-probe.log"; then
  echo "probe did not report success" >&2
  exit 1
fi
if grep -q '^GODOT_GO_ZONE_PROBE_FAIL ' "$OUT/godot-probe.log"; then
  exit 1
fi
echo "GODOT_LOCAL_ZONE=PASS evidence=$OUT"
