#!/usr/bin/env bash
# M6-2C party acceptance (M6-2C-03 §1): the FUTURE real e2e for the
# Go-mode party stack, isolated per run. Two modes:
#
#   --dry-run   syntax + path + registration + isolation-contract checks
#               ONLY. Starts NO process, touches NO service. Safe always.
#   (default)   the real run: deps → run lock → port gate → own compose
#               stack → own zone processes → the Godot party probe (and
#               the rate probe, judged SEPARATELY) → validated report →
#               PARTY_E2E=PASS|FAIL|BLOCKED. Never runs when the probe
#               script is missing (BLOCKED, never a fake PASS).
#
# Exit: 0 = PASS, 1 = FAIL (a check/assertion failed), 3 = BLOCKED
#       (the environment cannot run: missing dependency, run lock held,
#       port conflict, stack/zones never became ready, probe missing).
# The report carries EXACTLY ONE PARTY_E2E= line (written last).
#
# Resource isolation (M6-2C-03 §1) — this script may only touch what it
# itself created and can prove it owns:
#   * NO kill by image name, NO kill by port (only its own child PIDs);
#   * NO database wiping at all — probe identities are RUN-SCOPED
#     (unique names/devices derived from RUN_ID), so stale storage from
#     earlier runs can never collide with this one;
#   * a run lock (test-results/m6-party-e2e/.lock, pid-stamped) makes
#     the compose stack's FIXED container names/ports single-run-safe:
#     a busy port is reported as a conflict (BLOCKED), never freed;
#   * ownership ledger: containers are captured BEFORE `up`; on exit
#     only containers this run created are removed (`compose down` for a
#     fresh stack, `compose stop` + remove-added for a reused stopped
#     stack). Volumes are NEVER touched (persistent workspace data).
#   * every wait has a deadline; every failure exits immediately through
#     finish(); the EXIT trap always reclaims and writes the status.
#
# Probe CLI contract (tools/party_probe.gd must accept):
#   --host=<nakama> --report=<abs path> --run-id=<RUN_ID>
#   --name-a=<letters≤16> --name-b=<letters≤16>   (run-scoped: storage
#                                                 is never wiped)
#   --device-a=<id> --device-b=<id> --zone-a=<id> --zone-b=<id>
# Probe report contract (validated below):
#   {"run_id": "<echo>", "ok": true,
#    "cases": [{"name": str, "result": "pass"|"fail",
#               "recipients": [str...],            (who ACTUALLY received)
#               "expect_recipients": [str...] }]}  (optional expectation)
#   Stale run_id, a zero-case list, a missing recipients field or a
#   failed case ⇒ FAIL.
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
NAKAMA="127.0.0.1:8450"
PROBE="${PARTY_PROBE:-$CLIENT/tools/party_probe.gd}"
RATE_PROBE="$CLIENT/tools/rate_burst_probe.gd"
PROBE_TIMEOUT="${E2E_PROBE_TIMEOUT:-900}"
HEALTH_TRIES="${E2E_HEALTH_TRIES:-40}"
HEALTH_SLEEP="${E2E_HEALTH_SLEEP:-3}"
ZONE_TRIES="${E2E_ZONE_TRIES:-30}"
ZONE_SLEEP="${E2E_ZONE_SLEEP:-1}"
HEARTBEAT_SLEEP="${E2E_HEARTBEAT_SLEEP:-3}"
# fixed workspace ports (compose publishes them; zones use the chat-script
# convention) — a busy port is a CONFLICT, never a victim
PORTS="5432 8450 8449 8451 24700 24701 24702 24703"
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
PRE_CONT=""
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
in_list() { # in_list <needle> <space list>
  case " $2 " in *" $1 "*) return 0 ;; *) return 1 ;; esac
}

reclaim() { # ONLY this run's resources (the ownership ledger above)
  [ "$STARTED_COMPOSE" = 1 ] || return 0
  local post
  post="$(cd "$ROOT/nakama-server" && docker compose ps -aq 2>/dev/null || true)"
  if [ -z "$PRE_CONT" ]; then
    # fresh stack this run created: containers + its network (no -v:
    # volumes are persistent workspace data and are never deleted)
    (cd "$ROOT/nakama-server" && docker compose down 2>/dev/null) \
      && note "reclaim: compose down (stack created by this run)" \
      || note "WARN reclaim: compose down failed"
  else
    # a stopped stack existed before: restore it to stopped, remove only
    # the containers this run ADDED
    (cd "$ROOT/nakama-server" && docker compose stop 2>/dev/null) >/dev/null \
      || note "WARN reclaim: compose stop failed"
    local id
    for id in $post; do
      if ! in_list "$id" "$PRE_CONT"; then
        docker rm -f "$id" >/dev/null 2>&1 \
          && note "reclaim: removed added container ${id:0:12}"
      fi
    done
    note "reclaim: pre-existing stack restored to stopped"
  fi
}

cleanup() {
  #1. this run's zone children (own PIDs only — never a name or a port)
  [ -n "$ZONE_A_PID" ] && kill "$ZONE_A_PID" 2>/dev/null
  [ -n "$ZONE_B_PID" ] && kill "$ZONE_B_PID" 2>/dev/null
  #2. compose ownership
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
check "run lock guards the fixed-name compose stack" \
  grep -q "LOCK_HELD" "$SELF"
check "busy port is a conflict, not a victim" \
  grep -q "port_busy" "$SELF"
# compose inventory (facts the isolation strategy above relies on)
note "-- compose fixed resources (single-instance: lock + port gate) --"
grep -E "container_name:|^[[:space:]]+- \"" "$ROOT/nakama-server/docker-compose.yml" \
  | sed 's/^[[:space:]]*/     /' | tee -a "$REPORT" >/dev/null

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
    note "Real mode additionally: deps → run lock → port gate → compose up"
    note "(own containers) → own zones → party probe (missing ⇒ BLOCKED) →"
    note "rate probe (judged separately) → validated report → PARTY_E2E=*."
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
[ -f "$PROBE" ] || finish BLOCKED 3 "party probe missing: $PROBE (engine pending, §17)"
note "OK   dependencies"

# --- run lock (BLOCKED: another run owns the fixed-name stack) ---
mkdir -p "$(dirname "$LOCK")"
if ! mkdir "$LOCK" 2>/dev/null; then
  old_pid="$(cat "$LOCK/pid" 2>/dev/null || true)"
  if [ -n "$old_pid" ] && kill -0 "$old_pid" 2>/dev/null; then
    finish BLOCKED 3 "another run holds the lock (pid $old_pid)"
  fi
  # stale lock from a dead run: reclaim OUR domain and retry once
  note "stale run lock (pid ${old_pid:-?} is dead) — reclaiming"
  rm -rf "$LOCK" 2>/dev/null
  mkdir "$LOCK" 2>/dev/null || finish BLOCKED 3 "run lock unavailable"
fi
LOCK_HELD=1
echo $$ > "$LOCK/pid"
note "OK   run lock ($LOCK)"

# --- port gate: a busy port is a conflict, never a victim ---
for p in $PORTS; do
  if port_busy "$p"; then
    finish BLOCKED 3 "port conflict: $p is already in use (never killed)"
  fi
done
note "OK   ports free ($PORTS)"

# --- ownership ledger: what existed BEFORE this run touched anything ---
export ZONE_TICKET_KEY="$KEY" # compose interpolation needs it (ps/up/down)
PRE_CONT="$(cd "$ROOT/nakama-server" && docker compose ps -aq 2>/dev/null || true)"
note "ledger: pre-existing compose containers: ${PRE_CONT:-none}"

# --- compose stack (this run's, or the stopped one — never rebuilt
#     when reused, never wiped either way) ---
echo "== start nakama stack ==" | tee -a "$REPORT"
if [ -z "$PRE_CONT" ]; then
  (cd "$ROOT/nakama-server" && docker compose up -d --build postgres nakama) \
    || finish FAIL 1 "compose up failed"
else
  note "reusing the stopped stack as-is (no rebuild, no wipe)"
  (cd "$ROOT/nakama-server" && docker compose up -d postgres nakama) \
    || finish FAIL 1 "compose up (reuse) failed"
fi
STARTED_COMPOSE=1
st=""
_i=0
while [ "$_i" -lt "$HEALTH_TRIES" ]; do
  st=$(docker inspect -f '{{.State.Health.Status}}' template_nk_backend 2>/dev/null || true)
  [ "$st" = "healthy" ] && break
  sleep "$HEALTH_SLEEP"
  _i=$((_i+1))
done
note "nakama=$st"
[ "$st" = "healthy" ] || finish BLOCKED 3 "nakama never became healthy (status=$st)"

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
"$RES/bin/go-zone.exe" -addr 127.0.0.1:24700 -metrics :24701 \
  -presence-addr host.docker.internal:24701 -zone vado_gris_a \
  -ticket-key "$KEY" -nakama-addr="$NAKAMA" > "$RES/zone_a.log" 2>&1 &
ZONE_A_PID=$!
"$RES/bin/go-zone.exe" -addr 127.0.0.1:24702 -metrics :24703 \
  -presence-addr host.docker.internal:24703 -zone vado_gris_b \
  -ticket-key "$KEY" -nakama-addr="$NAKAMA" > "$RES/zone_b.log" 2>&1 &
ZONE_B_PID=$!
za=""; zb=""; _i=0
while [ "$_i" -lt "$ZONE_TRIES" ]; do
  za=$(curl -sf http://127.0.0.1:24701/status 2>/dev/null || true)
  zb=$(curl -sf http://127.0.0.1:24703/status 2>/dev/null || true)
  [ -n "$za" ] && [ -n "$zb" ] && break
  sleep "$ZONE_SLEEP"
  _i=$((_i+1))
done
if [ -z "$za" ] || [ -z "$zb" ]; then
  tail -20 "$RES/zone_a.log" 2>/dev/null | tee -a "$REPORT"
  finish BLOCKED 3 "zones never became ready"
fi
note "ledger: zone pids A=$ZONE_A_PID B=$ZONE_B_PID (own children)"
note "OK   zones ready (A,B)"
sleep "$HEARTBEAT_SLEEP" # heartbeats + presence rosters into Nakama

# --- the party probe (its own process; timeout kills ONLY it) ---
echo "== party probe (two clients: invite/accept/status/chat/reconnect) ==" | tee -a "$REPORT"
timeout --kill-after=30 "$PROBE_TIMEOUT" "$GODOT" --headless \
  --path "$CLIENT" -s res://tools/party_probe.gd -- \
  --host="$NAKAMA" --key="$KEY" --report="$RES/probe.json" --run-id="$RUN_ID" \
  --name-a="A$NAME_SUFFIX" --name-b="B$NAME_SUFFIX" \
  --device-a="m6pa-$RUN_ID" --device-b="m6pb-$RUN_ID" \
  --zone-a=probe_a --zone-b=probe_b \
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
for i, c in enumerate(cases if isinstance(cases, list) else []):
    if not isinstance(c, dict):
        fails.append("case %d is not an object" % i)
        continue
    name = c.get("name") or c.get("id") or ("#%d" % i)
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
    fails.append("report ok != true: %r" % (rep.get("ok"),))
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
    --run-id="$RUN_ID" \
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
print("rate report valid: admitted=%s rate_refused=%s" %
      (rep.get("admitted"), rep.get("rate_refused")))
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
