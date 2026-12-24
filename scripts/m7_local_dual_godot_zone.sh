#!/usr/bin/env bash
# M7-04 §C local dual graphical Godot demo (no Docker, no Nakama).
#
# Independent real cmd/go-zone process + TWO real rendered Godot clients
# (production OnlineMain scene, real vado_gris map, production GoZoneTransport
# / NetClient, production HUD/camera/visuals). The zone still verifies normal
# HMAC join tickets; only the Nakama login/database layer is absent (local
# direct mode). The weapon fixture -join-loadout mixed is an explicit local
# test fixture, not a Nakama inventory result. Not a replacement for the real
# Nakama/PostgreSQL acceptance or the dual-window original/control E2E.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${M7_DUAL_OUT:-$ROOT/../test-results/m7-local-dual-godot-zone/$(date +%Y%m%d-%H%M%S)}"
mkdir -p "$OUT"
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
KEY="${M7_DUAL_TICKET_KEY:-m7-local-dual-key}"
mint_ticket() {
  "$PY" - "$KEY" "$1" <<'PY'
import base64, hashlib, hmac, json, os, sys, time
key = sys.argv[1].encode()
who = sys.argv[2]
now = int(time.time())
claims = {
    "uid": "local-" + who, "cid": "c-" + who, "name": who,
    "zone": "vado_gris", "iat": now, "exp": now + 300,
    "n": os.urandom(12).hex(), "pv": 2, "rl": 1, "cr": "cr_local" + who,
}
body = base64.urlsafe_b64encode(json.dumps(claims, separators=(",", ":")).encode()).rstrip(b"=")
sig = base64.urlsafe_b64encode(hmac.new(key, body, hashlib.sha256).digest()).rstrip(b"=")
print((body + b"." + sig).decode())
PY
}
TA="$(mint_ticket DemoA)"
TB="$(mint_ticket DemoB)"
TF="$(mint_ticket DemoFiller)"
SHA="$(cd "$ROOT" && git rev-parse HEAD 2>/dev/null || echo unknown)"
DURATION_MS="${M7_DUAL_DURATION_MS:-46000}"
ZONE_EXTRA=()
DRIVER_PROTO_ARGS=()
EXPECT_WIRE_VERSION=3
if [ "${M7_DUAL_EVENT_BATCH:-0}" = "1" ]; then
  ZONE_EXTRA+=( -event-batch )
  if [ "${M7_DUAL_EVENT_ACK_BATCH:-0}" = "1" ]; then ZONE_EXTRA+=( -event-ack-batch ); fi
  DRIVER_PROTO_ARGS+=( --event-batch )
  EXPECT_WIRE_VERSION=4
fi

# Independent Go Zone: real map geometry, 2 real NPCs in the open east yard
# (load-npcs fixture centre 8,-6, 400 HP, respawn 4 s), normal ticket verifier.
"$OUT/go-zone$EXE" -addr "127.0.0.1:$ZPORT" -metrics "127.0.0.1:$MPORT" \
  -ticket-key "$KEY" -zone vado_gris -dummy=false \
  -load-npcs 2 -load-npc-hp 400 -load-npc-respawn 4s -load-npc-radius 2.5 \
  -load-npc-center-x 8 -load-npc-center-z -6 -join-loadout bow \
  -heartbeat 0s -nav-diag-slow 1ms -nav-fail-ring 256 -run-id m7-local-dual "${ZONE_EXTRA[@]}" \
  > "$OUT/zone.log" 2>&1 &
ZPID=$!
cleanup() {
  if [ -n "${APID:-}" ] && kill -0 "$APID" 2>/dev/null; then kill "$APID" 2>/dev/null || true; wait "$APID" 2>/dev/null || true; fi
  if [ -n "${BPID:-}" ] && kill -0 "$BPID" 2>/dev/null; then kill "$BPID" 2>/dev/null || true; wait "$BPID" 2>/dev/null || true; fi
  if kill -0 "$ZPID" 2>/dev/null; then kill "$ZPID" 2>/dev/null || true; wait "$ZPID" 2>/dev/null || true; fi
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

echo "== launching two real rendered Godot clients (Vulkan window, 960x540) =="
M7_GIT_SHA="$SHA" timeout 75s "$GODOT" --path "$ROOT/godot-client" -s res://tools/m7_dual_client_driver.gd -- \
  --host=127.0.0.1 --port="$ZPORT" --ticket="$TA" --name=DemoA --partner-name=DemoB --realm=1 \
  --role=A --ignore-names=DemoFiller --out-dir="$OUT" --duration-ms="$DURATION_MS" --git-sha="$SHA" "${DRIVER_PROTO_ARGS[@]}" \
  > "$OUT/godot_A.log" 2>&1 &
APID=$!
for _ in $(seq 1 175); do
  if [ -f "$OUT/A_ready.flag" ]; then break; fi
  if ! kill -0 "$APID" 2>/dev/null; then break; fi
  sleep 0.2
done
if [ ! -f "$OUT/A_ready.flag" ]; then
  echo "client A did not enter the world" >&2
  tail -40 "$OUT/godot_A.log" >&2
  exit 1
fi
# A short real headless GoZoneTransport client joins as net_id 4 and leaves
# gracefully: A=3, filler=4, B=5 => A and B share snapshot tick parity, so
# their raw NPC trajectory samples can be compared on identical server ticks.
timeout 25s "$GODOT" --headless --path "$ROOT/godot-client" -s res://tools/m7_local_zone_probe.gd -- \
  --host=127.0.0.1 --port="$ZPORT" --ticket="$TF" --name=DemoFiller --realm=1 --hold-ms=500 \
  > "$OUT/godot_filler.log" 2>&1 || { echo "parity filler client failed" >&2; cat "$OUT/godot_filler.log" >&2; exit 1; }
grep -q '^GODOT_GO_ZONE_PROBE_OK ' "$OUT/godot_filler.log" \
  || { echo "parity filler did not complete" >&2; cat "$OUT/godot_filler.log" >&2; exit 1; }
sleep 0.3
M7_GIT_SHA="$SHA" timeout 75s "$GODOT" --path "$ROOT/godot-client" -s res://tools/m7_dual_client_driver.gd -- \
  --host=127.0.0.1 --port="$ZPORT" --ticket="$TB" --name=DemoB --partner-name=DemoA --realm=1 \
  --role=B --ignore-names=DemoFiller --out-dir="$OUT" --duration-ms="$DURATION_MS" --git-sha="$SHA" "${DRIVER_PROTO_ARGS[@]}" \
  > "$OUT/godot_B.log" 2>&1 &
BPID=$!
set +e
wait "$APID"; RC_A=$?
wait "$BPID"; RC_B=$?
set -e
APID=""; BPID=""
curl -fsS --max-time 2 "http://127.0.0.1:$MPORT/metrics" > "$OUT/zone-metrics.txt" 2>/dev/null || true
cleanup
trap - EXIT
echo "client exit codes: A=$RC_A B=$RC_B"
grep -E "DUAL_CLIENT_(WINDOW|IN_WORLD|REPORT)" "$OUT/godot_A.log" "$OUT/godot_B.log" || true
if [ "$RC_A" -ne 0 ] || [ "$RC_B" -ne 0 ]; then
  echo "dual client process failed" >&2
  tail -30 "$OUT/godot_A.log" >&2
  tail -30 "$OUT/godot_B.log" >&2
  exit 1
fi
if [ ! -f "$OUT/A_report.json" ] || [ ! -f "$OUT/B_report.json" ]; then
  echo "client reports missing" >&2
  exit 1
fi
"$PY" "$ROOT/scripts/m7_dual_demo_verify.py" --dir "$OUT" --out "$OUT/dual_summary.json" --expect-wire-version "$EXPECT_WIRE_VERSION" | tee "$OUT/dual_verify.txt"
grep -E "DUAL_DEMO_VERIFY=FAIL" "$OUT/dual_verify.txt" >/dev/null && exit 1 || true
if grep -q "DUAL_DEMO_VERIFY=PASS" "$OUT/dual_verify.txt"; then
  M7_EXPECT_WIRE_VERSION="$EXPECT_WIRE_VERSION" "$PY" - "$OUT" "$RC_A" "$RC_B" "$SHA" "$ZPORT" "$MPORT" <<'PY'
import json, os, subprocess, sys
out, rca, rcb, sha, zp, mp = sys.argv[1:7]
def ver(exe):
    try:
        return subprocess.run([exe, "version"], capture_output=True, text=True, timeout=10).stdout.strip().splitlines()[0]
    except Exception as exc:
        return str(exc)
meta = {
    "evidence_dir": out, "git_sha": sha,
    "client_exit_codes": {"A": int(rca), "B": int(rcb)},
    "go_version": ver("go"), "godot": "4.7.2-stable (official)", "zone_port": int(zp), "metrics_port": int(mp),
    "mode": "local_direct_go_zone_no_nakama",
    "event_batch": os.environ.get("M7_DUAL_EVENT_BATCH", "0") == "1",
    "event_ack_batch": os.environ.get("M7_DUAL_EVENT_ACK_BATCH", "0") == "1",
    "expected_wire_version": int(os.environ.get("M7_EXPECT_WIRE_VERSION", "3")),
    "note": "Local direct mode uses a normal HMAC ticket verified by the Zone but no Nakama login/DB; both clients use the local bow loadout fixture (-join-loadout bow) so they share snapshot tick parity for exact trajectory comparison; this is not Nakama inventory or a replacement for the real PostgreSQL/Nakama or dual-window original/control E2E.",
}
open(os.path.join(out, "run.json"), "w", encoding="utf-8").write(json.dumps(meta, indent=2, sort_keys=True) + "\n")
print("DUAL_LOCAL_DEMO=PASS evidence=" + out)
PY
else
  echo "DUAL_LOCAL_DEMO=FAIL" >&2
  exit 1
fi
