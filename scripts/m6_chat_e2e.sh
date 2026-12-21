#!/usr/bin/env bash
# M6-2B chat acceptance (M6-2B-CHAT.md §3) — ISOLATED STACK (M6-3A §D2).
#
#   phase0 — minimal integration against the REAL Nakama plugin (chat_probe).
#   phase2 — six-client chat matrix through the real input box: distance
#            boundary (29.9/30/30.1 m), zone channel, cross-zone whisper +
#            /r reply, enemy refusal, block window, same-name ambiguity,
#            zone-switch routing, message-id/UI dedup, reconnect.
#
# Isolation (same rules as m6_party_live_e2e.sh): own compose project
# m6chat-<ts>-<pid> (auto names), dynamic free host ports, postgres
# internal only, plugin built from this branch and verified with a signed
# heartbeat; ONLY this run's compose project, zone children, client
# children and sampler are reclaimed. It NEVER kills by process name or
# port, never touches the user's stack, never wipes a database (the
# isolated project starts with its own fresh volume).
#
# Usage: E2E_RESULTS=<dir> bash scripts/m6_chat_e2e.sh
# Env:   GODOT=<exe>  ZONE_TICKET_KEY=<key>
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GODOT="${GODOT:-$ROOT/../.tools/Godot_v4.7.2-stable_win64.exe}"
KEY="${ZONE_TICKET_KEY:-m6-chat-key-2026}"
RUN_ID="$(date +%Y%m%d-%H%M%S)"
RES="${E2E_RESULTS:-$ROOT/test-results/m6-2b/run-$RUN_ID}"
CLIENT="$ROOT/godot-client"
COMPOSE_FILE="$ROOT/nakama-server/docker-compose.m6e2e.yml"
NAKAMA_BASES="18450 18460 18470"
ZONE_BASES="25700 25710 25720"
PROJ="m6chat-$RUN_ID-$$"
DC=()
M6E2E_HTTP_PORT=""; M6E2E_RT_PORT=""; M6E2E_CONSOLE_PORT=""
ZA_PORT=""; ZA_METRICS=""; ZB_PORT=""; ZB_METRICS=""
ZONE_A_PID=""; ZONE_B_PID=""
PIDS=()
SAMPLER_PIDS=()
STARTED_COMPOSE=0
STATUS="FAIL"; STATUS_CODE=1
mkdir -p "$RES/client"
REPORT="$RES/report.txt"
note() { echo "$*" | tee -a "$REPORT"; }
port_busy() { netstat -ano 2>/dev/null | grep -E "TCP[[:space:]].*:$1[[:space:]].*LISTENING|UDP[[:space:]].*:$1[[:space:]]" | grep -q .; }
winpid_of() { ps -p "$1" 2>/dev/null | awk 'NR==2{print $4}'; }
kill_own() { # kill one of OUR children by its bash PID (PowerShell, exact id)
  local wp; wp="$(winpid_of "$1")"
  [ -n "$wp" ] && powershell -Command "Stop-Process -Id $wp -Force" >/dev/null 2>&1 || true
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
  for _p in "${PIDS[@]:-}"; do [ -n "$_p" ] && kill_own "$_p"; done
  for _p in "${SAMPLER_PIDS[@]:-}"; do [ -n "$_p" ] && kill_own "$_p"; done
  [ -n "$ZONE_A_PID" ] && kill_own "$ZONE_A_PID"
  [ -n "$ZONE_B_PID" ] && kill_own "$ZONE_B_PID"
  if [ "$STARTED_COMPOSE" = 1 ]; then
    docker logs "${PROJ}-nakama-1" > "$RES/nakama-logs.txt" 2>&1 || true
  fi
  reclaim || true
  note "CHAT_E2E=$STATUS"
}
trap cleanup EXIT

note "== m6_chat_e2e $(date -Is) run=$RUN_ID =="
[ -f "$COMPOSE_FILE" ] || { note "FAIL compose file missing"; exit 1; }
grep -q "container_name:" "$COMPOSE_FILE" && { note "FAIL compose pins container_name"; exit 1; }
[ -f "$GODOT" ] || { note "BLOCKED godot missing"; exit 2; }
command -v docker >/dev/null 2>&1 || { note "BLOCKED docker missing"; exit 2; }
command -v go >/dev/null 2>&1 || { note "BLOCKED go missing"; exit 2; }

# --- dynamic free ports (busy candidate = next set; never killed) -----------------
for b in $NAKAMA_BASES; do
  if ! port_busy $((b-1)) && ! port_busy "$b" && ! port_busy $((b+1)); then
    M6E2E_RT_PORT=$((b-1)); M6E2E_HTTP_PORT="$b"; M6E2E_CONSOLE_PORT=$((b+1)); break
  fi
done
[ -n "$M6E2E_HTTP_PORT" ] || { note "BLOCKED no free nakama port set ($NAKAMA_BASES)"; exit 3; }
for b in $ZONE_BASES; do
  if ! port_busy "$b" && ! port_busy $((b+1)) && ! port_busy $((b+2)) && ! port_busy $((b+3)); then
    ZA_PORT="$b"; ZA_METRICS=$((b+1)); ZB_PORT=$((b+2)); ZB_METRICS=$((b+3)); break
  fi
done
[ -n "$ZA_PORT" ] || { note "BLOCKED no free zone port set ($ZONE_BASES)"; exit 3; }
NAKAMA="127.0.0.1:$M6E2E_HTTP_PORT"
note "OK   ports: HTTP=$M6E2E_HTTP_PORT RT=$M6E2E_RT_PORT CONSOLE=$M6E2E_CONSOLE_PORT zones=$ZA_PORT,$ZA_METRICS,$ZB_PORT,$ZB_METRICS"

# --- isolated stack --------------------------------------------------------------
DC=(docker compose -p "$PROJ" -f "$COMPOSE_FILE")
export ZONE_TICKET_KEY="$KEY" M6E2E_HTTP_PORT M6E2E_RT_PORT M6E2E_CONSOLE_PORT
STARTED_COMPOSE=1
"${DC[@]}" up -d --build >> "$REPORT" 2>&1 || { note "FAIL compose up failed"; exit 1; }
st=""
for _i in $(seq 1 60); do
  st=$(docker inspect -f '{{.State.Health.Status}}' "${PROJ}-nakama-1" 2>/dev/null || true)
  [ "$st" = "healthy" ] && break
  sleep 3
done
[ "$st" = "healthy" ] || { note "FAIL nakama never became healthy (status=$st)"; exit 1; }
PLUGIN_SHA=$(docker exec "${PROJ}-nakama-1" sh -c 'sha256sum /nakama/data/modules/backend.so' 2>/dev/null | awk '{print $1}')
note "OK   nakama healthy (${PROJ}-nakama-1) plugin sha256=${PLUGIN_SHA:-unknown}"
HB_JSON=$(python - "$KEY" <<'PY'
import base64, hashlib, hmac, json, sys, time
key = sys.argv[1].encode()
zone, host, port, proto, mx, sess, tick, state = ("m6chat-check", "127.0.0.1", 1, 1, 0, 1, 0, "draining")
ts = int(time.time())
sig_in = "zone|%s|%s|%d|%d|%d|%d|%d|%s|%d" % (zone, host, port, proto, mx, sess, tick, state, ts)
sig = base64.urlsafe_b64encode(hmac.new(key, sig_in.encode(), hashlib.sha256).digest()).rstrip(b"=").decode()
inner = json.dumps({"zone_id": zone, "host": host, "port": port, "protocol": proto,
                    "max_players": mx, "sessions": sess, "tick": tick, "state": state, "ts": ts, "sig": sig})
print(json.dumps(inner))
PY
)
RPC_OUT=$(curl -s -m5 -u "defaulthttpkey:" -X POST "http://$NAKAMA/v2/rpc/zone_heartbeat" -H 'Content-Type: application/json' -d "$HB_JSON" 2>/dev/null || true)
RPC_OK=$(printf '%s' "$RPC_OUT" | python -c "
import json, sys
try:
    r = json.load(sys.stdin); p = r.get('payload', r)
    if isinstance(p, str): p = json.loads(p)
    print('ok' if p.get('ok') is True else 'no')
except Exception: print('no')
" 2>/dev/null || echo no)
[ "$RPC_OK" = "ok" ] || { note "FAIL zone_heartbeat did not answer ok — wrong plugin build: $RPC_OUT"; exit 1; }
note "OK   plugin RPC answers (signed heartbeat)"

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

echo "== start zones A/B (chat routing + presence need them) =="
mkdir -p "$RES/bin"
(cd "$ROOT/go-zone-server" && go build -o "$RES/bin/go-zone.exe" ./cmd/go-zone) || exit 1
# Metrics listens on all interfaces: Nakama (in Docker) reaches /chat_peers
# through host.docker.internal — a 127.0.0.1 listener is invisible inside.
"$RES/bin/go-zone.exe" -addr "127.0.0.1:$ZA_PORT" -metrics ":$ZA_METRICS" \
  -presence-addr "host.docker.internal:$ZA_METRICS" -zone vado_gris_a \
  -ticket-key "$KEY" -nakama-addr="$NAKAMA" > "$RES/zone_a.log" 2>&1 &
ZONE_A_PID=$!
"$RES/bin/go-zone.exe" -addr "127.0.0.1:$ZB_PORT" -metrics ":$ZB_METRICS" \
  -presence-addr "host.docker.internal:$ZB_METRICS" -zone vado_gris_b \
  -ticket-key "$KEY" -nakama-addr="$NAKAMA" > "$RES/zone_b.log" 2>&1 &
ZONE_B_PID=$!
za=""; zb=""
for _i in $(seq 1 30); do
  za=$(curl -sf "http://127.0.0.1:$ZA_METRICS/status" 2>/dev/null || true)
  zb=$(curl -sf "http://127.0.0.1:$ZB_METRICS/status" 2>/dev/null || true)
  [ -n "$za" ] && [ -n "$zb" ] && break
  sleep 1
done
[ -n "$za" ] && [ -n "$zb" ] || { echo "zones not serving"; exit 1; }
sleep 3 # heartbeats + presence rosters into Nakama
note "OK   zones ready (A=$ZA_PORT B=$ZB_PORT)"

# Resource sampling across the whole client phase (M6-3A §D2): container
# mem/cpu, Godot client working set/cpu, system free memory; every 5 s.
( while true; do
    echo "--- ts=$(date +%s)" >> "$RES/resources.log"
    docker stats --no-stream --format '{{.Name}} mem={{.MemUsage}} cpu={{.CPUPerc}}' "${PROJ}-nakama-1" >> "$RES/resources.log" 2>/dev/null
    powershell -Command "Get-Process -Name 'Godot_v4.7.2-stable_win64' -ErrorAction SilentlyContinue | ForEach-Object { 'godot pid=' + \$_.Id + ' ws_mb=' + [math]::Round(\$_.WorkingSet64/1MB,1) + ' cpu_s=' + [math]::Round(\$_.CPU,2) }" >> "$RES/resources.log" 2>/dev/null
    powershell -Command "\$m=Get-CimInstance Win32_OperatingSystem; 'sys_free_mb=' + [math]::Round(\$m.FreePhysicalMemory/1024)" >> "$RES/resources.log" 2>/dev/null
    curl -sf "http://127.0.0.1:$ZA_METRICS/metrics" >> "$RES/metrics_zone_a.log" 2>/dev/null
    echo "--- $(date +%s)" >> "$RES/metrics_zone_a.log"
    sleep 5
  done ) >/dev/null 2>&1 &
SAMPLER_PIDS+=($!)

echo "== phase 2: four-account matrix through the real chat input box =="
# ChatA/ChatB/ChatC/ChatA2 in zone A, ChatD in zone B. ChatA2 shares
# ChatA's DEVICE (same account, second character). All five go through
# the real input box; coordination files live next to the reports.
PIDS=()
launch() { # role name zone device [realm]
  "$GODOT" --path "$CLIENT" -- --nakama=$NAKAMA --device-id="$4" \
    --name="$2" --realm="${5:-vardheim}" --zone="$3" \
    --e2e="$1" --e2e-report="$RES/$1.json" --e2e-shots="$RES/shots_$1" \
    > "$RES/client/$1.log" 2>&1 &
  PIDS+=($!)
}
launch chat_attacker ChatA vado_gris_a chat-a-0001
launch chat_peer   ChatB  vado_gris_a chat-b-0001
launch chat_listener ChatC vado_gris_a chat-c-0001 solmarch
launch chat_cross   ChatD  vado_gris_b chat-d-0001

# The same-NAME character on ANOTHER account must join AFTER ChatA: the
# global name index is last-writer-wins and §3 row3 pins it to this
# second account (ChatA's own block arrives by coordination file).
same_on=0
for _i in $(seq 1 60); do
  if [ -f "$RES/chat-same-start" ]; then same_on=1; break; fi
  sleep 2
done
if [ "$same_on" != "1" ]; then
  echo "MATRIX timeout: chat-same-start never appeared"
  for pid in "${PIDS[@]}"; do kill "$pid" 2>/dev/null || true; done
  tail -20 "$RES/client/chat_attacker.log"
  exit 1
fi
launch chat_same   ChatA  vado_gris_a chat-e-0001

# ChatA2 shares ChatA's ACCOUNT: the template's single-device kick
# evicts the older socket the moment the second one connects, so the
# second character only logs in DURING its coordinated window — after
# ChatA has dropped its link on purpose (one socket per account).
alt_on=0
for _i in $(seq 1 90); do
  if [ -f "$RES/chat-alt-start" ]; then alt_on=1; break; fi
  sleep 2
done
if [ "$alt_on" != "1" ]; then
  echo "MATRIX timeout: chat-alt-start never appeared"
  for pid in "${PIDS[@]}"; do kill "$pid" 2>/dev/null || true; done
  tail -20 "$RES/client/chat_attacker.log"
  exit 1
fi
launch chat_alt     ChatA2 vado_gris_a chat-a-0001
ALT_PID=${PIDS[${#PIDS[@]}-1]}
alt_retried=0

# Wait for all six reports (each client quits after its role). If the
# late ChatA2 process dies at boot without a report (transient native
# allocation failures were observed on the loaded machine — before any
# game code runs), relaunch it ONCE; the coordination files still gate
# its role.
for _i in $(seq 1 160); do
  done_n=0
  for r in chat_attacker chat_peer chat_listener chat_cross chat_alt chat_same; do
    [ -f "$RES/$r.json" ] && done_n=$((done_n+1))
  done
  [ "$done_n" = "6" ] && break
  if [ "$alt_retried" = "0" ] && [ ! -f "$RES/chat_alt.json" ] \
      && ! kill -0 "$ALT_PID" 2>/dev/null; then
    echo "chat_alt died before its report — relaunching once"
    launch chat_alt ChatA2 vado_gris_a chat-a-0001
    ALT_PID=${PIDS[${#PIDS[@]}-1]}
    alt_retried=1
  fi
  sleep 3
done
for pid in "${PIDS[@]}"; do
  kill "$pid" 2>/dev/null || true
done
for r in chat_attacker chat_peer chat_listener chat_cross chat_alt chat_same; do
  [ -f "$RES/$r.json" ] || { echo "MATRIX missing report: $r"; tail -20 "$RES/client/$r.log"; exit 1; }
done

python -I - "$RES" <<'PY' || exit 1
import json, sys, os
res = sys.argv[1]
def load(role):
    with open(os.path.join(res, role + ".json"), encoding="utf-8") as f:
        return json.load(f)
A  = load("chat_attacker")
B  = load("chat_peer")
C  = load("chat_listener")
D  = load("chat_cross")
A2 = load("chat_alt")
S  = load("chat_same")
fails = []
def check(cond, msg):
    if not cond:
        fails.append(msg)

for name, rep in [("attacker", A), ("peer", B), ("listener", C), ("cross", D),
                  ("alt", A2), ("same", S)]:
    check(rep.get("ok") is True, "%s report not ok: %s" % (name, rep.get("errors")))
def texts(rep):
    return [str(e.get("text", "")) for e in rep.get("chat_log", [])]
def has(rep, needle):
    return any(needle in t for t in texts(rep))
def sends(rep):
    return [str(e.get("text", "")) for e in rep.get("chat_sends", [])]

#1. Distance boundary: A's recorded distances near the three targets,
#    and B RECEIVED29.9/30 but NOT30.1 (the entrance log is the proof).
for label, target in [("29.9", 29.9), ("30", 30.0), ("30.1", 30.1)]:
    d = A.get("chat_legs", {}).get(label)
    check(d is not None, "missing distance leg %s" % label)
    if d is not None:
        check(abs(float(d) - target) <= 0.35, "distance %s = %s" % (label, d))
check(has(B, "chat-d-29.9"), "B did not receive the29.9 m say")
check(has(B, "chat-d-30"), "B did not receive the30 m say")
check(not has(B, "chat-d-30.1"), "B received the30.1 m say (out of range)")

#2. Zone channel: B (same zone) gets it, C and D do not (enemy realm /
#    other instance).
check(has(B, "chat-zone-1"), "B did not receive the zone say")
check(not has(C, "chat-zone-1"), "C (enemy) received the zone say")
check(not has(D, "chat-zone-1"), "D (other zone) received the zone say")

#3. Cross-zone whisper: only A and D see it; D's /r reply lands on A.
check(has(D, "chat-x1"), "D did not receive the whisper")
check("chat-r1" in sends(D), "D did not send the /r reply")
check(has(A, "chat-r1"), "A did not receive D's reply")
check(not has(C, "chat-x1"), "C received the cross-zone whisper")
check(not any(t.startswith("chat-d-") or t == "chat-zone-1" for t in texts(D)),
      "D received zone/say text from another zone")

#4. Enemy whisper: unified refusal at A's entrance, nothing delivered.
check(any("no está conectado" in e.get("text", "") for e in A.get("chat_rejected", [])),
      "A has no unified refusal for the enemy")
check(not has(A, "chat-enemy-1"), "A's own enemy text was echoed (accepted)")
check(not has(C, "chat-enemy-1"), "C received the enemy whisper")

#5. Block window: B got control2 (pre-block) but never the filtered
#    messages; after unblock it gets control3. A2's message (same
#    account, other character) never arrives either.
check(has(B, "chat-ctl-2"), "B did not receive control2 (pre-block)")
check(not has(B, "chat-filtered-1"), "B received a message while blocked")
check(not has(B, "chat-alt-1"), "B received the OTHER character's message (account block)")
check(not has(B, "chat-alt-z"), "B received the OTHER character's zone say")
check(has(B, "chat-ctl-3"), "B did not receive control3 after unblock")
check(has(A, "chat-filtered-1"), "A did not get its own echo of the filtered message")
check(A2.get("ok") is True, "A2 report not ok")
check(has(A2, "chat-alt-1"), "A2 did not send/echo its message")

#6. ChatC's own controls bracket the window (probe principle): both of
#    its probes arrived and its entrance carries NOTHING else — the
#    enemy realm filters every foreign body text at the source.
check(has(C, "chat-c-ctl-1"), "C lost its first control probe")
check(has(C, "chat-c-ctl-2"), "C lost its second control probe")
check(set(texts(C)) <= {"chat-c-ctl-1", "chat-c-ctl-2"},
      "C received foreign body text: %s" % texts(C))

#7. The blocked account's OTHER channels (§3 row4): the zone say is
#    filtered for everybody else and the whisper is refused outright.
check(has(A2, "chat-alt-z"), "A2 did not get its own zone echo")
check(not has(B, "chat-alt-z"), "B received the zone say of the blocked account")
check(not has(C, "chat-alt-z"), "C received the zone say")
check(not has(D, "chat-alt-z"), "D received the zone say")
check(not has(B, "chat-alt-w"), "B received the whisper of the blocked account")
check(any("no está conectado" in e.get("text", "") for e in A2.get("chat_rejected", [])),
      "A2 got no unified refusal for the blocked whisper")

#8. Same-name other account (§3 row3): it coexists (own controls
#    arrive); with TWO live ChatA the name whisper is AMBIGUOUS and
#    must be refused with the prompt, delivered to NOBODY (M6-2B.1
#    §2.3 — unique-name delivery is proven by chat-x1 to ChatD in #3);
#    the CharRef-addressed reply never reaches it or the wrong person.
check(has(S, "chat-e-ctl-1") and has(S, "chat-e-ctl-2"),
      "the same-name account lost its control probes")
check("name-1" in sends(D), "D did not attempt the ambiguous name whisper")
check(not has(S, "name-1"), "the ambiguous name whisper reached a character (S)")
check(not has(A, "name-1"), "the ambiguous name whisper reached a character (A)")
check(not has(A2, "name-1"), "the ambiguous name whisper reached a character (A2)")
check(not has(D, "name-1"), "the refused name whisper was echoed to its sender")
check(any("Hay varios personajes llamados" in e.get("text", "")
          for e in D.get("chat_rejected", [])),
      "D got no ambiguity prompt for the repeated name")
check(not has(S, "chat-r2"), "the CharRef reply leaked to the same-name account")
check(not has(A, "chat-r2"), "A received the reply while its link was down")
check(not has(A2, "chat-r2"), "the account's other character read the private reply")
check(not has(D, "chat-r2"), "D's refused reply was echoed")
check(any("no está conectado" in e.get("text", "") for e in D.get("chat_rejected", [])),
      "D got no unified refusal for the offline character")

#9. Zone-switch routing (§3 row5): the chat follows the committed
#    zone — A→B moves the zone say to ChatD (and only there), the
#    return moves it back to ChatB; the switch itself and the rollback
#    probes are asserted through the report keys.
check(A.get("zone_switched") is True, "the A->B switch did not complete")
check(A.get("zone_switch_return") is True, "the B->A return did not complete")
check(has(D, "chat-b-1"), "D did not receive the zone say after the switch")
check(not has(B, "chat-b-1"), "B still received the zone say from the other zone")
check(not has(C, "chat-b-1"), "C received the cross-zone say")
check(not has(S, "chat-b-1"), "the same-name account received the cross-zone say")
check(not has(A2, "chat-b-1"), "A2 received the cross-zone say")
check(has(B, "chat-a-back"), "B did not receive the zone say after the return")
check(not has(D, "chat-a-back"), "D still received the zone say after the return")
check(not has(C, "chat-a-back"), "C received the zone say after the return")

#10. M6-2B.1 §3.2: for every client the three counts must agree —
#    receive callbacks (chat_log), unique message ids (chat_log[].id)
#    and UI displays (chat_ui). A duplicate or a missing id at the
#    entrance is a server double-send; a body shown twice is a client
#    double-display.
for name, rep in [("attacker", A), ("peer", B), ("listener", C),
                  ("cross", D), ("alt", A2), ("same", S)]:
    log = rep.get("chat_log", [])
    ids = [str(e.get("id", "")) for e in log]
    nonempty = [i for i in ids if i]
    check(len(nonempty) == len(log),
          "%s: %d/%d messages arrived without a message id" % (
              name, len(log) - len(nonempty), len(log)))
    check(len(nonempty) == len(set(nonempty)),
          "%s: duplicate message ids at the entrance" % name)
    body = [e for e in log if int(e.get("channel", -1)) in (0, 1, 2)]
    ui = [str(e.get("text", "")) for e in rep.get("chat_ui", [])]
    for t in {str(e.get("text", "")) for e in body}:
        cin = sum(1 for e in body if str(e.get("text", "")) == t)
        cu = ui.count(t)
        check(cu == cin,
              "%s: body %r displayed %d times, entrance %d" % (name, t, cu, cin))

#11. Reconnect + battle survival are asserted inside A's report (errors
#    empty covers the exactly-once delivery and the ack advance).
check("battle_swing_landed" in A.get("chat_legs", {}), "battle leg not recorded")

if fails:
    print("MATRIX FAILURES:")
    for f in fails:
        print(" -", f)
    sys.exit(1)
print("CHAT_MATRIX=PASS")
PY

CHAT_MATRIX_RC=$?
echo "CHAT_MATRIX_SCRIPT=$CHAT_MATRIX_RC"
if [ "$CHAT_MATRIX_RC" = "0" ]; then
  STATUS="PASS"; STATUS_CODE=0
else
  STATUS="FAIL"; STATUS_CODE=1
fi
note "CHAT_E2E=$STATUS"
exit "$STATUS_CODE"
