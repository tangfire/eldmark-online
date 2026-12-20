#!/usr/bin/env bash
# M6-2C party acceptance (M6-2C-03 §1, M6-2C-05 §4): the real e2e for
# the Go-mode party stack, ISOLATED per run. Two modes:
#
#   --dry-run   syntax + path + registration + isolation-contract checks
#               ONLY. Starts NO process, touches NO service. Safe always.
#   (default)   the real run: deps → run lock → DYNAMIC free ports →
#               validate the isolated compose config → own compose
#               project (-p m6e2e-<run>: auto containers, own volume,
#               own network) → own zone processes → the Godot party
#               probe (and the rate probe, judged SEPARATELY) →
#               validated report → PARTY_E2E=PASS|FAIL|BLOCKED.
#
# Exit: 0 = PASS, 1 = FAIL (a check/assertion failed), 3 = BLOCKED
#       (the environment cannot run: missing dependency, run lock held,
#       no free port set, stack/zones never became ready, probe missing).
# The report carries EXACTLY ONE PARTY_E2E= line (written last).
#
# Resource isolation (M6-2C-03 §1 + M6-2C-05 §4) — this script may
# only touch what it itself created and can prove it owns:
#   * NO kill by image name, NO kill by port (only its own child PIDs);
#   * NO database wiping at all — probe identities are RUN-SCOPED
#     (unique names/devices derived from RUN_ID), so stale storage from
#     earlier runs can never collide with this one;
#   * a run lock (test-results/m6-party-e2e/.lock, pid-stamped) carries
#     THIS run's compose project name; a stale lock (dead pid) lets the
#     next run reclaim only that recorded m6e2e-* project;
#   * the compose stack lives in its own project (-p m6e2e-<run>):
#     automatic container/network/volume names, permanently disjoint
#     from the workspace's template_nk_* services; ports are chosen
#     DYNAMICALLY from candidate sets (a busy candidate is a conflict —
#     BLOCKED, never freed); postgres publishes NO host port;
#   * reclaim is `compose -p <our project> down --volumes` — the only
#     volume this script may delete is the one its own project created;
#   * every wait has a deadline; every failure exits immediately through
#     finish(); the EXIT trap always reclaims and writes the status.
#
# Probe CLI contract (tools/party_probe.gd must accept):
#   --host=<nakama> --key=<ZONE_TICKET_KEY> --report=<abs path>
#   --run-id=<RUN_ID>
#   --name-a=<letters≤16> --name-b=<letters≤16>   (run-scoped: storage
#                                                 is never wiped)
#   --device-a=<id> --device-b=<id> --zone-a=<id> --zone-b=<id>
#   (--zone-a/b are PROBE-owned ids — see ProbeZoneReg: simulated
#    presence must never contend with a real zone's roster)
# Probe report contract (validated below):
#   {"run_id": "<echo>", "ok": true,
#    "cases": [{"name": str, "result": "pass"|"fail",
#               "recipients": [str...],            (who ACTUALLY received)
#               "expect_recipients": [str...] }]}  (optional expectation)
#   Stale run_id, a zero-case list, a missing recipients field, a
#   recipients set unequal to the expectation, a duplicate case name or
#   a failed case ⇒ FAIL.
#
# Usage: bash scripts/m6_party_e2e.sh [--dry-run]
# Env:   E2E_RESULTS=<dir>  E2E_PROBE_TIMEOUT=<s>  GODOT=<exe>
#        E2E_HEALTH_TRIES/SLEEP, E2E_ZONE_TRIES/SLEEP, E2E_HEARTBEAT_SLEEP
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SELF="${BASH_SOURCE[0]}"
DRY=0
[ "${1:-}" = "--dry-run" ] && DRY=1
GODOT="${GODOT:-$ROOT/../.tools/Godot_v4.7.2-stable_win64.exe}"
KEY="${ZONE_TICKET_KEY:-m6-chat-key-2026}"
RUN_ID="$(date +%Y%m%d-%H%M%S)"
RES="${E2E_RESULTS:-$ROOT/test-results/m6-party-e2e/run-$RUN_ID}"
CLIENT="$ROOT/godot-client"
PROBE="${PARTY_PROBE:-$CLIENT/tools/party_probe.gd}"
RATE_PROBE="$CLIENT/tools/rate_burst_probe.gd"
PROBE_TIMEOUT="${E2E_PROBE_TIMEOUT:-900}"
HEALTH_TRIES="${E2E_HEALTH_TRIES:-40}"
HEALTH_SLEEP="${E2E_HEALTH_SLEEP:-3}"
ZONE_TRIES="${E2E_ZONE_TRIES:-30}"
ZONE_SLEEP="${E2E_ZONE_SLEEP:-1}"
HEARTBEAT_SLEEP="${E2E_HEARTBEAT_SLEEP:-3}"
# DYNAMIC port candidates (M6-2C-05 §4): the first FREE set wins; a
# busy candidate is a conflict (BLOCKED), never a victim. Nakama set =
# RT (base-1) / HTTP (base) / Console (base+1); zone set = A addr /
# A metrics / B addr / B metrics (base..base+3).
NAKAMA_BASES="18450 18460 18470"
ZONE_BASES="25700 25710 25720"
# the ISOLATED compose project (auto containers/network/volume — no
# container_name pinned anywhere) — assigned after the run lock
COMPOSE_FILE="$ROOT/nakama-server/docker-compose.m6e2e.yml"
PROJ=""
DC=()
M6E2E_HTTP_PORT=""
M6E2E_RT_PORT=""
M6E2E_CONSOLE_PORT=""
ZA_PORT=""; ZA_METRICS=""; ZB_PORT=""; ZB_METRICS=""
LOCK="$ROOT/test-results/m6-party-e2e/.lock"
# run-scoped identities (letters only — NameRules: ≤16 Latin letters):
# storage is NEVER wiped, so every run must be distinguishable
NAME_SUFFIX="$(date +%s | sed 'y/0123456789/abcdefghij/')"
mkdir -p "$RES"
REPORT="$RES/report.txt"
fail=0
STATUS=""; STATUS_CODE=1; STATUS_REASON=""
LOCK_HELD=0
STARTED_COMPOSE=0
ZONE_A_PID=""; ZONE_B_PID=""
note() { echo "$*" | tee -a "$REPORT"; }
check() { # check <label> <cmd...>  (dry-run: collect every failure)
  local label="$1"; shift
  if "$@" >/dev/null 2>&1; then note "OK   $label"; else note "FAIL $label"; fail=1; fi
}
finish() { # finish <PASS|FAIL|BLOCKED> <code> <reason> — status written ONCE by the trap
  STATUS="$1"; STATUS_CODE="$2"; STATUS_REASON="$3"
  exit "$2"
}
port_busy() { # LISTENING TCP or bound UDP — never kills what it finds
  netstat -ano 2>/dev/null \
    | grep -E "TCP[[:space:]].*:$1[[:space:]].*LISTENING|UDP[[:space:]].*:$1[[:space:]]" \
    | grep -q .
}

select_ports() { # first FREE candidate set; otherwise BLOCKED (never freed)
  local b p
  M6E2E_HTTP_PORT=""
  for b in $NAKAMA_BASES; do
    if ! port_busy $((b-1)) && ! port_busy "$b" && ! port_busy $((b+1)); then
      M6E2E_RT_PORT=$((b-1)); M6E2E_HTTP_PORT="$b"; M6E2E_CONSOLE_PORT=$((b+1))
      break
    fi
  done
  if [ -z "$M6E2E_HTTP_PORT" ]; then
    for b in $NAKAMA_BASES; do
      for p in $((b-1)) "$b" $((b+1)); do
        port_busy "$p" && finish BLOCKED 3 "port conflict: $p is already in use (never killed)"
      done
    done
    finish BLOCKED 3 "no free nakama port set (candidates: $NAKAMA_BASES)"
  fi
  ZA_PORT=""
  for b in $ZONE_BASES; do
    if ! port_busy "$b" && ! port_busy $((b+1)) && ! port_busy $((b+2)) && ! port_busy $((b+3)); then
      ZA_PORT="$b"; ZA_METRICS=$((b+1)); ZB_PORT=$((b+2)); ZB_METRICS=$((b+3))
      break
    fi
  done
  if [ -z "$ZA_PORT" ]; then
    for b in $ZONE_BASES; do
      for p in "$b" $((b+1)) $((b+2)) $((b+3)); do
        port_busy "$p" && finish BLOCKED 3 "port conflict: $p is already in use (never killed)"
      done
    done
    finish BLOCKED 3 "no free zone port set (candidates: $ZONE_BASES)"
  fi
}

reclaim() { # ONLY this run's compose project (the ownership ledger)
  [ "$STARTED_COMPOSE" = 1 ] || return 0
  if [ ${#DC[@]} -gt 0 ]; then
    "${DC[@]}" down --volumes --remove-orphans >/dev/null 2>&1 \
      && note "reclaim: compose -p $PROJ down --volumes (this run's project only)" \
      || note "WARN reclaim: compose -p $PROJ down failed"
  fi
  STARTED_COMPOSE=0
}

cleanup() {
  #1. this run's zone children (own PIDs only — never a name or a port)
  [ -n "$ZONE_A_PID" ] && kill "$ZONE_A_PID" 2>/dev/null
  [ -n "$ZONE_B_PID" ] && kill "$ZONE_B_PID" 2>/dev/null
  #2. compose ownership (our project only)
  reclaim || true
  #3. the run lock — only if WE hold it (never delete another run's)
  if [ "$LOCK_HELD" = 1 ]; then
    rm -rf "$LOCK" 2>/dev/null
  fi
  #4. the status line: exactly once, always last
  if [ -z "$STATUS" ]; then
    STATUS="FAIL"; STATUS_CODE=1; STATUS_REASON="interrupted"
  fi
  note "PARTY_E2E=$STATUS"
  note "reason: $STATUS_REASON"
}
trap cleanup EXIT
trap 'STATUS="FAIL"; STATUS_CODE=1; STATUS_REASON="interrupted (signal)"; exit 130' INT TERM

note "== m6_party_e2e $(date -Is) mode=$([ "$DRY" = 1 ] && echo dry-run || echo real) run=$RUN_ID =="

# --- static gates (both modes) ---
check "script self-syntax (bash -n)" bash -n "$SELF"
check "isolated compose file present" test -f "$COMPOSE_FILE"
check "isolated compose pins NO container_name (auto project names)" \
  bash -c '! grep -q "container_name:" "$1"' _ "$COMPOSE_FILE"
check "compose removal is project-scoped with -p" \
  bash -c '! grep -E "compose .*down" "$1" | grep -v -- "-p " | grep -v "grep -q" | grep -q .' _ "$SELF"
check "party RPCs registered in main.go" \
  grep -q "partyRPCHandlers" "$ROOT/nakama-server/main.go"
check "party share RPCs registered" \
  grep -q "questShareRPCHandlers" "$ROOT/nakama-server/main.go"
check "party status ticker wired" \
  grep -q "startPartyStatusTicker" "$ROOT/nakama-server/main.go"
# T: the hook must be REGISTERED in InitModule, not merely defined —
# grepping the definition file is what let the unwired hook pass before.
check "presence-expiry hook registered in main.go" \
  grep -q "SetChatPresenceExpiredHook(" "$ROOT/nakama-server/main.go"
check "reconnect hook registered in main.go" \
  grep -q "partyReconnectHook = func" "$ROOT/nakama-server/main.go"
check "reconnect hook driven from chat_bind" \
  grep -q "partyReconnectHook(uid" "$ROOT/nakama-server/chat.go"
check "client pulls the snapshot after bind" \
  grep -q "request_snapshot()" "$CLIENT/scripts/client/chat_link.gd"
check "client reads the ApiRpc payload/status_code" \
  grep -q "status_code" "$CLIENT/scripts/client/party/party_link.gd"
check "client party link present" test -f "$CLIENT/scripts/client/party/party_link.gd"
check "client party state Go layer" \
  grep -q "apply_roster_json" "$CLIENT/scripts/client/party/party_state.gd"
check "shared kill vector" test -f "$ROOT/testdata/kill_rewards_v1.json"
check "shared status vector" test -f "$ROOT/testdata/party_status_v1.json"
check "shared wire vector" \
  test -f "$ROOT/nakama-server/internal/partywire/testdata/party_wire_v1.json"
check "shared prompt contract" \
  test -f "$ROOT/testdata/party_prompt_contract_v1.json"
check "godot client test for the wire golden" \
  test -f "$CLIENT/tests/test_party_link.gd"

# --- isolation contract (both modes): the dangerous operations are gone.
#     Each probe excludes its OWN check line (which necessarily contains
#     the pattern) — anything else matching is a real violation. ---
check "no image-name or port process kills in this script" \
  bash -c '! grep -E "taskkill" "$1" | grep -v "grep -qE" | grep -q .' _ "$SELF"
check "no database wiping in this script" \
  bash -c '! grep -E "psql|DELETE FROM" "$1" | grep -v "grep -qE" | grep -q .' _ "$SELF"
check "no volume/system reclamation in this script" \
  bash -c '! grep -E "docker volume rm|docker system prune|down -v" "$1" | grep -v "grep -qE" | grep -q .' _ "$SELF"
check "run lock guards the compose stack" \
  grep -q "LOCK_HELD" "$SELF"
check "busy port is a conflict, not a victim" \
  grep -q "port_busy" "$SELF"
# compose inventory (facts the isolation strategy above relies on)
note "-- compose isolated project (auto names: no container_name) --"
grep -E "^  [a-z_]+:" "$COMPOSE_FILE" \
  | sed 's/^[[:space:]]*/     /' | tee -a "$REPORT" >/dev/null
grep -E "M6E2E_.*_PORT" "$COMPOSE_FILE" | sed 's/^/     /' | tee -a "$REPORT" >/dev/null

# --- Go gates (both modes: pure tests, no services) ---
echo "== go vet (nakama) ==" | tee -a "$REPORT"
(cd "$ROOT/nakama-server" && go vet ./...) && note "OK   nakama vet" \
  || { note "FAIL nakama vet"; fail=1; }
echo "== go test (party packages) ==" | tee -a "$REPORT"
(cd "$ROOT/nakama-server" && go test -count=1 ./internal/party/ ./internal/partyapp/ \
  ./internal/partywire/) && note "OK   party packages" \
  || { note "FAIL party packages"; fail=1; }
echo "== go vet+test (zone game/reward/control) ==" | tee -a "$REPORT"
(cd "$ROOT/go-zone-server" && go vet ./internal/game/ ./internal/reward/ ./internal/control/ \
  && go test -count=1 ./internal/game/ ./internal/reward/ ./internal/control/) \
  && note "OK   zone packages" || { note "FAIL zone packages"; fail=1; }

if [ "$DRY" = 1 ]; then
  if [ "$fail" = 0 ]; then
    note "DRY-RUN complete: no process was started."
    note "Real mode additionally: deps → run lock → free port set →"
    note "compose config validation → compose -p m6e2e-<run> up --build →"
    note "own zones → party probe (missing ⇒ BLOCKED) → rate probe"
    note "(separate) → validated report → PARTY_E2E=*."
    STATUS="DRY-RUN"; STATUS_CODE=0; STATUS_REASON="no process was started"
    exit 0
  fi
  note "DRY-RUN complete with failures (fail=$fail). No process was started."
  STATUS="DRY-RUN"; STATUS_CODE=1; STATUS_REASON="static/go gate failures"
  exit 1
fi

# ============================ REAL MODE ============================
# A failed gate exits NOW (before any resource is taken); a missing
# environment is BLOCKED; a failed assertion is FAIL.
[ "$fail" = 0 ] || finish FAIL 1 "static/go gate failed (see above)"

# --- dependencies (BLOCKED, nothing started) ---
command -v docker >/dev/null 2>&1 || finish BLOCKED 3 "missing dependency: docker"
docker info >/dev/null 2>&1 || finish BLOCKED 3 "docker daemon not running"
command -v go >/dev/null 2>&1 || finish BLOCKED 3 "missing dependency: go"
command -v python >/dev/null 2>&1 || finish BLOCKED 3 "missing dependency: python"
command -v curl >/dev/null 2>&1 || finish BLOCKED 3 "missing dependency: curl"
command -v timeout >/dev/null 2>&1 || finish BLOCKED 3 "missing dependency: timeout"
[ -f "$GODOT" ] || finish BLOCKED 3 "Godot binary not found (GODOT=$GODOT)"
[ -f "$PROBE" ] || finish BLOCKED 3 "party probe missing: $PROBE"
note "OK   dependencies"

# --- run lock (BLOCKED: another run owns the stack) ---
mkdir -p "$(dirname "$LOCK")"
if ! mkdir "$LOCK" 2>/dev/null; then
  old_pid="$(cat "$LOCK/pid" 2>/dev/null || true)"
  if [ -n "$old_pid" ] && kill -0 "$old_pid" 2>/dev/null; then
    finish BLOCKED 3 "another run holds the lock (pid $old_pid)"
  fi
  # stale lock from a dead run: reclaim ONLY the project that dead run
  # recorded (ownership provenance = our own lock file), then retry
  note "stale run lock (pid ${old_pid:-?} is dead) — reclaiming"
  old_proj="$(cat "$LOCK/project" 2>/dev/null || true)"
  case "$old_proj" in
    m6e2e-*)
      note "reclaim: stale project $old_proj (recorded by the dead run)"
      docker compose -p "$old_proj" -f "$COMPOSE_FILE" \
        down --volumes --remove-orphans >/dev/null 2>&1 \
        && note "reclaim: stale project removed" \
        || note "WARN reclaim: stale project removal failed"
      ;;
  esac
  rm -rf "$LOCK" 2>/dev/null
  mkdir "$LOCK" 2>/dev/null || finish BLOCKED 3 "run lock unavailable"
fi
LOCK_HELD=1
echo $$ > "$LOCK/pid"
PROJ="m6e2e-$(date +%s)-$$"
echo "$PROJ" > "$LOCK/project"
note "OK   run lock ($LOCK) project=$PROJ"

# --- dynamic port gate: the first FREE candidate set wins ---
select_ports
note "OK   ports: HTTP=$M6E2E_HTTP_PORT RT=$M6E2E_RT_PORT CONSOLE=$M6E2E_CONSOLE_PORT zones=$ZA_PORT,$ZA_METRICS,$ZB_PORT,$ZB_METRICS"

export ZONE_TICKET_KEY="$KEY"
export M6E2E_HTTP_PORT M6E2E_RT_PORT M6E2E_CONSOLE_PORT
DC=(docker compose -p "$PROJ" -f "$COMPOSE_FILE")

# --- validate the RENDERED config before touching anything ---
echo "== compose config validation ==" | tee -a "$REPORT"
if ! CFG_OUT="$("${DC[@]}" config 2>&1)"; then
  printf '%s\n' "$CFG_OUT" | tail -5 | tee -a "$REPORT"
  finish FAIL 1 "compose config invalid (see above)"
fi
echo "$CFG_OUT" | grep -q "published: \"$M6E2E_HTTP_PORT\"" \
  || finish FAIL 1 "config: HTTP port $M6E2E_HTTP_PORT not published"
echo "$CFG_OUT" | grep -q "published: \"$M6E2E_RT_PORT\"" \
  || finish FAIL 1 "config: realtime port $M6E2E_RT_PORT not published"
echo "$CFG_OUT" | grep -q 'published: "5432"' \
  && finish FAIL 1 "config: postgres must NOT publish a host port (internal network only)"
echo "$CFG_OUT" | grep -q "${PROJ}_data" \
  || finish FAIL 1 "config: expected the project-scoped volume ${PROJ}_data"
echo "$CFG_OUT" | grep -q "template_" \
  && finish FAIL 1 "config: renders template_* resources — wrong compose file"
note "OK   compose config: services + ports + volume ${PROJ}_data"

# --- what exists BEFORE this run (evidence: untouched afterwards) ---
PRE_GLOBAL="$(docker ps --format '{{.Names}}' | sort | tr '\n' ' ')"
note "ledger: pre-existing containers: ${PRE_GLOBAL:-none}"

# --- our compose project (always fresh: a new -p never reuses) ---
echo "== start isolated nakama stack ($PROJ) ==" | tee -a "$REPORT"
# ownership BEFORE the attempt: a HALF-started stack must still be
# reclaimed by the trap (M6-2C-05: simulate start-failure cleanup)
STARTED_COMPOSE=1
"${DC[@]}" up -d --build postgres nakama \
  || finish FAIL 1 "compose up failed"
st=""
cid=""
_i=0
while [ "$_i" -lt "$HEALTH_TRIES" ]; do
  cid="$("${DC[@]}" ps -q nakama 2>/dev/null | head -1)"
  st=$(docker inspect -f '{{.State.Health.Status}}' "$cid" 2>/dev/null || true)
  [ "$st" = "healthy" ] && break
  sleep "$HEALTH_SLEEP"
  _i=$((_i+1))
done
note "nakama=$st"
[ "$st" = "healthy" ] || finish BLOCKED 3 "nakama never became healthy (status=$st)"

# --- the plugin THIS run built: hash + image + a live RPC answer ---
echo "== plugin build evidence ==" | tee -a "$REPORT"
# sh -c keeps the in-container path OUT of argv: Git Bash would
# MSYS-convert a leading-slash argument to a bogus Windows path
SO_SHA="$("${DC[@]}" exec -T nakama sh -c 'sha256sum /nakama/data/modules/backend.so' 2>/dev/null | awk '{print $1}')"
IMG_ID=$(docker inspect -f '{{.Image}}' "$cid" 2>/dev/null || true)
IMG_CREATED=$(docker inspect -f '{{.Created}}' "$cid" 2>/dev/null || true)
GIT_SHA=$(git -C "$ROOT" rev-parse HEAD 2>/dev/null || echo unknown)
note "plugin: sha256=${SO_SHA:-unreadable} image=${IMG_ID} created=${IMG_CREATED} git=$GIT_SHA"
[ -n "$SO_SHA" ] || finish FAIL 1 "backend.so unreadable in the container (plugin not built?)"
# POSITIVE proof: a correctly SIGNED heartbeat through /v2/rpc — only
# this build's zone_heartbeat handler accepts it and answers ok:true
# (an absent plugin answers "not found"-shaped and never ok). The
# canonical string mirrors Go's heartbeatSigInput byte for byte; the
# record is "draining" so the check zone can never be allocated.
HB_JSON=$(python - "$KEY" <<'PY'
import base64, hashlib, hmac, json, sys, time
key = sys.argv[1].encode()
# VerifyHeartbeat demands port > 0; state=draining keeps this synthetic
# record out of every allocation
zone, host, port, proto, mx, sess, tick, state = (
    "m6e2e-plugincheck", "127.0.0.1", 1, 1, 0, 1, 0, "draining")
ts = int(time.time())
sig_in = "zone|%s|%s|%d|%d|%d|%d|%d|%s|%d" % (
    zone, host, port, proto, mx, sess, tick, state, ts)
sig = base64.urlsafe_b64encode(
    hmac.new(key, sig_in.encode(), hashlib.sha256).digest()
).rstrip(b"=").decode()
inner = json.dumps({"zone_id": zone, "host": host, "port": port,
                    "protocol": proto, "max_players": mx, "sessions": sess,
                    "tick": tick, "state": state, "ts": ts, "sig": sig})
print(json.dumps(inner))  # Nakama's HTTP RPC wants a JSON *string*
PY
)
[ -n "$HB_JSON" ] || finish FAIL 1 "cannot build the plugin check heartbeat"
# /v2/rpc authenticates with Nakama's RUNTIME HTTP key (default
# "defaulthttpkey" — our stack does not override it; the SERVER key
# defaultkey is only for /v2/account/*)
RPC_OUT=$(curl -s -m5 -u "defaulthttpkey:" \
  -X POST "http://127.0.0.1:$M6E2E_HTTP_PORT/v2/rpc/zone_heartbeat" \
  -H 'Content-Type: application/json' -d "$HB_JSON" 2>/dev/null || true)
# Nakama wraps RPC output as {"payload":"<json-string>"} (M6-2C-05
# finding1): unwrap the envelope before looking for ok, or the check
# only ever sees the wrapper.
RPC_OK=$(printf '%s' "$RPC_OUT" | python -c "
import json, sys
try:
    r = json.load(sys.stdin)
    p = r.get('payload', r)
    if isinstance(p, str):
        p = json.loads(p)
    print('ok' if p.get('ok') is True else 'no')
except Exception:
    print('no')
" 2>/dev/null || echo no)
if [ "$RPC_OK" != "ok" ]; then
  finish FAIL 1 "zone_heartbeat did not answer ok — plugin missing or wrong plugin build: $RPC_OUT"
fi
note "OK   plugin RPC answers (signed heartbeat): $RPC_OUT"

NAKAMA="127.0.0.1:$M6E2E_HTTP_PORT"

# --- zone binary (per-run directory — no shared /tmp artifact) ---
echo "== build zone binary ==" | tee -a "$REPORT"
mkdir -p "$RES/bin"
(cd "$ROOT/go-zone-server" && go build -o "$RES/bin/go-zone.exe" ./cmd/go-zone) \
  || finish FAIL 1 "zone build failed"
note "OK   zone build"

# --- own zone processes (own PIDs; killed only by PID on exit) ---
echo "== start zones A/B ==" | tee -a "$REPORT"
# Nakama runs in Docker: it must reach /chat_peers + /party_status via
# host.docker.internal — a 127.0.0.1 listener is invisible in-container.
"$RES/bin/go-zone.exe" -addr "127.0.0.1:$ZA_PORT" -metrics ":$ZA_METRICS" \
  -presence-addr "host.docker.internal:$ZA_METRICS" -zone vado_gris_a \
  -ticket-key "$KEY" -nakama-addr="$NAKAMA" > "$RES/zone_a.log" 2>&1 &
ZONE_A_PID=$!
"$RES/bin/go-zone.exe" -addr "127.0.0.1:$ZB_PORT" -metrics ":$ZB_METRICS" \
  -presence-addr "host.docker.internal:$ZB_METRICS" -zone vado_gris_b \
  -ticket-key "$KEY" -nakama-addr="$NAKAMA" > "$RES/zone_b.log" 2>&1 &
ZONE_B_PID=$!
za=""; zb=""; _i=0
while [ "$_i" -lt "$ZONE_TRIES" ]; do
  za=$(curl -sf "http://127.0.0.1:$ZA_METRICS/status" 2>/dev/null || true)
  zb=$(curl -sf "http://127.0.0.1:$ZB_METRICS/status" 2>/dev/null || true)
  [ -n "$za" ] && [ -n "$zb" ] && break
  sleep "$ZONE_SLEEP"
  _i=$((_i+1))
done
if [ -z "$za" ] || [ -z "$zb" ]; then
  tail -20 "$RES/zone_a.log" 2>/dev/null | tee -a "$REPORT"
  finish BLOCKED 3 "zones never became ready"
fi
note "ledger: zone pids A=$ZONE_A_PID B=$ZONE_B_PID (own children)"
note "OK   zones ready (A,B) on $ZA_PORT/$ZB_PORT"
sleep "$HEARTBEAT_SLEEP" # heartbeats + presence rosters into Nakama

# --- the party probe (its own process; timeout kills ONLY it) ---
echo "== party probe (two clients: invite/accept/status/chat/reconnect) ==" | tee -a "$REPORT"
timeout --kill-after=30 "$PROBE_TIMEOUT" "$GODOT" --headless \
  --path "$CLIENT" -s res://tools/party_probe.gd -- \
  --host="$NAKAMA" --key="$KEY" --report="$RES/probe.json" --run-id="$RUN_ID" \
  --name-a="A$NAME_SUFFIX" --name-b="B$NAME_SUFFIX" \
  --device-a="m6pa-$RUN_ID" --device-b="m6pb-$RUN_ID" \
  --zone-a=probe_a --zone-b=probe_b \
  --query-host=host.docker.internal \
  > "$RES/probe.log" 2>&1
PROBE_RC=$?
tail -5 "$RES/probe.log" 2>/dev/null | tee -a "$REPORT"
if [ "$PROBE_RC" -eq 124 ] || [ "$PROBE_RC" -eq 137 ]; then
  finish FAIL 1 "party probe timed out after ${PROBE_TIMEOUT}s"
fi
if [ "$PROBE_RC" -ne 0 ]; then
  finish FAIL 1 "party probe exited rc=$PROBE_RC"
fi

# --- validate the probe report BY RUN ID: structure, every case, the
#     actual recipients — stale reports and zero-case reports are refused
python -I - "$RUN_ID" "$RES/probe.json" >> "$REPORT" 2>&1 <<'PY' || finish FAIL 1 "party probe report rejected (see above)"
import json, sys
run_id, path = sys.argv[1], sys.argv[2]
fails = []
try:
    with open(path, encoding="utf-8") as f:
        rep = json.load(f)
except Exception as e:  # noqa: BLE001 — any parse problem rejects the report
    print("report unreadable: %s" % e)
    sys.exit(1)
if rep.get("run_id") != run_id:
    fails.append("stale run_id %r != %r (old report)" % (rep.get("run_id"), run_id))
cases = rep.get("cases")
if not isinstance(cases, list) or len(cases) == 0:
    fails.append("zero cases: %r" % (cases,))
names = []
for i, c in enumerate(cases if isinstance(cases, list) else []):
    if not isinstance(c, dict):
        fails.append("case %d is not an object" % i)
        continue
    name = c.get("name") or c.get("id") or ("#%d" % i)
    if name in names:
        fails.append("%s: duplicate case" % name)
    names.append(name)
    if c.get("result") not in ("pass", "fail"):
        fails.append("%s: bad result %r" % (name, c.get("result")))
    rec = c.get("recipients")
    if not isinstance(rec, list):
        fails.append("%s: missing recipients (who actually received)" % name)
    exp = c.get("expect_recipients")
    if isinstance(exp, list) and isinstance(rec, list):
        # SET EQUALITY (M6-2C-04 E): expected ⊂ actual is NOT enough —
        # a report claiming fewer receivers than actually got the
        # message hides a leak, and an extra receiver hides a broadcast
        if set(map(str, exp)) != set(map(str, rec)):
            fails.append("%s: recipients %r != expected %r (set equality)"
                         % (name, sorted(map(str, rec)), sorted(map(str, exp))))
    if c.get("result") == "fail":
        fails.append("%s: case failed" % name)
if rep.get("ok") is not True:
    fails.append("report ok != true: %r" % (rep.get("ok",)))
if fails:
    print("REPORT FAILURES:")
    for f in fails:
        print(" -", f)
    sys.exit(1)
print("report valid: run_id=%s cases=%d" % (run_id, len(cases)))
PY

# --- the rate probe is judged SEPARATELY (refusals + recovery) ---
echo "== rate burst probe (separate verdict) ==" | tee -a "$REPORT"
if [ -f "$RATE_PROBE" ]; then
  timeout --kill-after=30 "$PROBE_TIMEOUT" "$GODOT" --headless \
    --path "$CLIENT" -s res://tools/rate_burst_probe.gd -- \
    --host="$NAKAMA" --key="$KEY" --report="$RES/rate.json" \
    --run-id="$RUN_ID" --query-host=host.docker.internal \
    > "$RES/rate.log" 2>&1
  RATE_RC=$?
  tail -3 "$RES/rate.log" 2>/dev/null | tee -a "$REPORT"
  if [ "$RATE_RC" -eq 124 ] || [ "$RATE_RC" -eq 137 ]; then
    note "RATE_BURST=FAIL (timed out)"
  elif [ "$RATE_RC" -ne 0 ]; then
    note "RATE_BURST=FAIL (rc=$RATE_RC)"
  elif python -I - "$RUN_ID" "$RES/rate.json" >> "$REPORT" 2>&1 <<'PY'
import json, sys
run_id, path = sys.argv[1], sys.argv[2]
try:
    with open(path, encoding="utf-8") as f:
        rep = json.load(f)
except Exception as e:  # noqa: BLE001
    print("rate report unreadable: %s" % e); sys.exit(1)
fails = []
if rep.get("run_id") != run_id:
    fails.append("stale run_id %r" % rep.get("run_id"))
# refusals AND recovery must both be present: some admitted (recovery
# after the bucket emptied) and some rate-refused (the rule fired)
if not int(rep.get("admitted", 0) or 0) > 0:
    fails.append("no admitted line (recovery not recorded)")
if not int(rep.get("rate_refused", 0) or 0) > 0:
    fails.append("no rate refusal (the rule never fired)")
if int(rep.get("other_refused", 0) or 0) != 0:
    fails.append("unexpected refusals: %r" % rep.get("other_refused"))
# M6-2C-05 §6: recovery must be PROVEN (an admitted send AFTER the
# first refusal — totals alone can't show it) and every admitted line
# must echo back exactly once with no refused line delivered
if rep.get("recovered_after_refusal") is not True:
    fails.append("no admitted send after the first refusal (recovery unproven)")
if rep.get("messages_ok") is not True:
    fails.append("message ids/delivery mismatch (echoes or refused lines)")
if rep.get("ok") is not True:
    fails.append("report ok != true")
if fails:
    print("RATE FAILURES:")
    for f in fails:
        print(" -", f)
    sys.exit(1)
print("rate report valid: admitted=%s rate_refused=%s recovered=%s messages_ok=%s" %
      (rep.get("admitted"), rep.get("rate_refused"),
       rep.get("recovered_after_refusal"), rep.get("messages_ok")))
PY
  then
    note "RATE_BURST=PASS"
  else
    note "RATE_BURST=FAIL (report rejected)"
  fi
else
  note "RATE_BURST=BLOCKED (rate_burst_probe.gd missing)"
fi

# --- verdict: written ONCE, by the trap, after the reclamation above ---
if [ "$fail" = 0 ]; then
  finish PASS 0 "all gates, the party probe and its report are green"
fi
finish FAIL 1 "see failures above"
