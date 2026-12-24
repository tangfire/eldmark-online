#!/usr/bin/env bash
# M7-02 §B: isolated real Nakama + PostgreSQL acceptance (Docker required).
#
# Runs on GitHub Actions ubuntu-latest or any trusted host with Docker. Never
# touches template_* services, existing volumes, production keys or user data.
#
# Isolation/ownership:
#   * unique compose project m7real-<timestamp>-<pid> (never template_nk_*);
#   * project-scoped PostgreSQL volume/network, no host Postgres port;
#   * loopback-only dynamic host ports; only this run's compose project and
#     Go Zone process are reclaimed on exit.
#
# Coverage (each layer labelled):
#   L1 fortress storage : real Go Zone process -fortress-store=nakama ->
#       current-commit Nakama plugin -> real PostgreSQL Storage (initial write,
#       inspect record fields, restart Zone reload, signed update/conflict/
#       bad-signature, PostgreSQL/Nakama restart on the same volume).
#   L2 player storage   : scripts/m7_real_nakama_player_probe.py drives real
#       HTTP RPCs (accounts/characters, equip/unequip, combat snapshot, signed
#       settle/level-up, merchant buy/sell/buyback, signed consume, quests/
#       progression events, daily reward, idempotency conflicts, same-name and
#       multi-character isolation, old-format save, concurrent OCC purchases)
#       then re-verifies everything after restacking the same volume.
#   L3 real UDP fixture : TestProgressionSettle/Verify over real UDP with an
#       in-process Zone fixture and the live reward settler -> real Nakama.
#
# Usage:  M7_REAL_OUT=<dir> bash scripts/m7_real_nakama_e2e.sh
# Exit:   0 PASS; 2 BLOCKED (Docker unavailable/missing tool); 1 FAIL.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
COMPOSE="$ROOT/nakama-server/docker-compose.m6e2e.yml"
PROBE="$ROOT/scripts/m7_real_nakama_probe.py"
PLAYER_PROBE="$ROOT/scripts/m7_real_nakama_player_probe.py"
OUT="${M7_REAL_OUT:-$ROOT/../test-results/m7-real-nakama/$(date +%Y%m%d-%H%M%S)}"
mkdir -p "$OUT"
LOG="$OUT/run.log"
SUMMARY="$OUT/summary.txt"
: > "$LOG"
: > "$SUMMARY"
FINAL_WRITTEN=0

note() { echo "$*" | tee -a "$LOG" | tee -a "$SUMMARY"; }
logonly() { echo "$*" >> "$LOG"; }
finish() { # status label code reason
  local status="$1" label="$2" code="$3" reason="${4:-}"
  FINAL_WRITTEN=1
  note "M7_REAL_NAKAMA=$status ($label) ${reason:+reason=$reason}"
  exit "$code"
}

PY="$(command -v python || command -v python3 || true)"
command -v docker >/dev/null 2>&1 || finish BLOCKED "docker-missing" 2 "docker CLI not found"
timeout 10 docker info >/dev/null 2>&1 || finish BLOCKED "docker-unresponsive" 2 "docker info timed out/failed"
command -v curl >/dev/null 2>&1 || finish BLOCKED "missing-curl" 2 "missing dependency: curl"
command -v timeout >/dev/null 2>&1 || finish BLOCKED "missing-timeout" 2 "missing dependency: timeout"
[ -n "$PY" ] || finish BLOCKED "missing-python" 2 "python/python3 not found"
command -v go >/dev/null 2>&1 || finish BLOCKED "missing-go" 2 "go not found"
[ -f "$COMPOSE" ] || finish FAIL "missing-compose" 1 "$COMPOSE"
[ -f "$PROBE" ] || finish FAIL "missing-probe" 1 "$PROBE"
[ -f "$PLAYER_PROBE" ] || finish FAIL "missing-player-probe" 1 "$PLAYER_PROBE"
note "OK   dependencies; docker responsive; evidence=$OUT"

KEY="$("$PY" -c 'import secrets; print(secrets.token_urlsafe(24))' | tr -d '\r')"
PORTS="$("$PY" - <<'PY'
import socket
udp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
udp.bind(("127.0.0.1", 0))
zport = udp.getsockname()[1]
tcp = []
for _ in range(4):
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    s.bind(("127.0.0.1", 0))
    tcp.append(s)
http, rt, console, mport = [s.getsockname()[1] for s in tcp]
print(http, rt, console, zport, mport)
for s in tcp:
    s.close()
udp.close()
PY
)"
read -r HTTP RT CONSOLE ZPORT MPORT <<< "$(printf '%s' "$PORTS" | tr -d '\r')"
export ZONE_TICKET_KEY="$KEY"
export M6E2E_HTTP_PORT="$HTTP" M6E2E_RT_PORT="$RT" M6E2E_CONSOLE_PORT="$CONSOLE"
PROJ="m7real-$(date +%s)-$$"
DC=(docker compose -p "$PROJ" -f "$COMPOSE")
cat > "$OUT/psql.sh" <<EOF
#!/usr/bin/env bash
exec docker compose -p "$PROJ" -f "$COMPOSE" exec -T postgres psql -U postgres -d nakama -v ON_ERROR_STOP=1
EOF
chmod +x "$OUT/psql.sh"
export M7_OLD_SAVE_PSQL="$OUT/psql.sh"
ZPID=""
EXE=""
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) EXE=".exe" ;; esac

cleanup() {
  local rc=$?
  set +e
  if [ -n "$ZPID" ] && kill -0 "$ZPID" 2>/dev/null; then
    kill "$ZPID" 2>/dev/null
    wait "$ZPID" 2>/dev/null
  fi
  # Remove ONLY the project/volume this run created (recorded in $PROJ).
  if [ "${COMPOSE_STARTED:-0}" = "1" ]; then
    "${DC[@]}" down --volumes --remove-orphans >> "$LOG" 2>&1
  fi
  echo "cleanup: project $PROJ removed" >> "$LOG"
  if [ "$FINAL_WRITTEN" = "0" ]; then
    echo "M7_REAL_NAKAMA=FAIL (unexpected) rc=$rc" >> "$SUMMARY"
  fi
  exit "$rc"
}
trap cleanup EXIT

note "== isolated project=$PROJ ports HTTP=$HTTP RT=$RT CONSOLE=$CONSOLE zone=$ZPORT metrics=$MPORT =="
CFG="$("${DC[@]}" config 2>>"$LOG")" || finish FAIL "compose-config" 1 "compose config failed"
echo "$CFG" | grep -q 'published: "5432"' && finish FAIL "postgres-port" 1 "postgres must not publish 5432"
echo "$CFG" | grep -q "${PROJ}_data" || finish FAIL "volume-scope" 1 "expected project-scoped volume ${PROJ}_data"
echo "$CFG" | grep -q "template_" && finish FAIL "template-render" 1 "rendered template_* resources"
if echo "$CFG" | grep -A4 'published:' | grep -q '"0.0.0.0"'; then
  finish FAIL "public-bind" 1 "acceptance ports must bind loopback only"
fi
note "OK   compose config isolated (no template_*, no host postgres port, loopback ports)"
note "OK   old-save fixture: legacy record seeded via SQL into the isolated throwaway PostgreSQL; reads/mutations use real Nakama RPCs"

wait_nakama_healthy() { # label
  local tag="$1" cid st=""
  for _ in $(seq 1 90); do
    cid="$("${DC[@]}" ps -q nakama 2>/dev/null | head -1 || true)"
    [ -n "$cid" ] && st="$(docker inspect -f '{{.State.Health.Status}}' "$cid" 2>/dev/null || true)"
    [ "$st" = "healthy" ] && return 0
    sleep 2
  done
  logonly "nakama health=$st at $tag"
  return 1
}

COMPOSE_STARTED=1
timeout 900 "${DC[@]}" up -d --build postgres nakama >> "$LOG" 2>&1 \
  || finish FAIL "compose-up" 1 "compose up failed (see run.log)"
wait_nakama_healthy first || finish FAIL "nakama-unhealthy" 1 "nakama did not become healthy"
SO_SHA="$("${DC[@]}" exec -T nakama sh -c 'sha256sum /nakama/data/modules/backend.so' 2>/dev/null | awk '{print $1}' || true)"
[ -n "$SO_SHA" ] || finish FAIL "plugin-missing" 1 "backend.so not found in container"
note "OK   nakama healthy; plugin sha256=$SO_SHA"

( cd "$ROOT/go-zone-server" && go build -o "$OUT/go-zone$EXE" ./cmd/go-zone ) >> "$LOG" 2>&1 \
  || finish FAIL "zone-build" 1 "go build failed"
note "OK   cmd/go-zone built"

start_zone() { # tag
  local tag="$1"
  ( cd "$ROOT/go-zone-server" && exec "$OUT/go-zone$EXE" \
    -addr "127.0.0.1:$ZPORT" -metrics "127.0.0.1:$MPORT" -ticket-key "$KEY" \
    -zone vado_gris -fortress -fortress-store nakama \
    -nakama-addr "127.0.0.1:$HTTP" -nakama-server-key "${NAKAMA_SERVER_KEY:-defaultkey}" \
    -dummy=false ) > "$OUT/zone-$tag.log" 2>&1 &
  ZPID=$!
  for _ in $(seq 1 150); do
    if curl -fsS --max-time 1 "http://127.0.0.1:$MPORT/metrics" > "$OUT/metrics-$tag.txt" 2>/dev/null \
        && grep -q '^tickfire_zone_ticks ' "$OUT/metrics-$tag.txt"; then
      return 0
    fi
    sleep 0.1
  done
  return 1
}

stop_zone() {
  if [ -n "$ZPID" ]; then
    kill "$ZPID" 2>/dev/null || true
    wait "$ZPID" 2>/dev/null || true
    ZPID=""
  fi
}

wait_metric() { # tag regex
  local tag="$1" regex="$2"
  for _ in $(seq 1 150); do
    if curl -fsS --max-time 1 "http://127.0.0.1:$MPORT/metrics" > "$OUT/metrics-$tag.txt" 2>/dev/null \
        && grep -qE "$regex" "$OUT/metrics-$tag.txt"; then
      return 0
    fi
    sleep 0.1
  done
  return 1
}

fortress_metrics() { # tag
  grep -E '^game_fortress_persist_(loaded|initial|puts|put_ok|put_failed|put_conflicts) ' "$OUT/metrics-$1.txt" \
    | tr '\n' ' ' || true
}

# M7-03 §B: separate real cmd/go-zone process for the two-client UDP journey.
# The bandit is an explicitly recorded acceptance fixture (passive, 100 HP,
# 8 s respawn); real starter inventory/equip RPCs, real join_zone tickets,
# real combat and the real KillRewardSink -> real Nakama persist the rewards.
start_player_zone() { # tag [v3|v4]
  local tag="${1:-player}" mode="${2:-v3}"
  local extra=()
  if [ "$mode" = "v4" ]; then
    extra=( -event-batch -event-ack-batch )
  fi
  ( cd "$ROOT/go-zone-server" && exec "$OUT/go-zone$EXE" \
    -addr "127.0.0.1:$ZPORT" -metrics "127.0.0.1:$MPORT" -ticket-key "$KEY" \
    -zone vado_gris -dummy=false -max-players 16 -run-id "$tag" \
    -npc -npc-respawn 8s -npc-passive \
    -nakama-addr "127.0.0.1:$HTTP" -nakama-server-key "${NAKAMA_SERVER_KEY:-defaultkey}" \
    -heartbeat 2s "${extra[@]}" ) > "$OUT/zone-$tag.log" 2>&1 &
  ZPID=$!
  for _ in $(seq 1 150); do
    if curl -fsS --max-time 1 "http://127.0.0.1:$MPORT/metrics" > "$OUT/metrics-$tag-zone.txt" 2>/dev/null \
        && grep -q '^tickfire_zone_ticks ' "$OUT/metrics-$tag-zone.txt"; then
      return 0
    fi
    sleep 0.1
  done
  return 1
}

# ---------------------------------------------------------------- L1 fortress
note "== L1 fortress: real Go Zone -> real Nakama plugin -> real PostgreSQL =="
start_zone first || finish FAIL "zone-start-1" 1 "first zone did not expose metrics"
wait_metric first '^game_fortress_persist_put_ok [1-9]' \
  || finish FAIL "zone-initial-write" 1 "first zone did not persist its initial fortress state"
note "OK   first Go Zone wrote initial record: $(fortress_metrics first)"
stop_zone

if ! INSPECT_OUT="$("$PY" "$PROBE" inspect --base="http://127.0.0.1:$HTTP" \
  --server-key "${NAKAMA_SERVER_KEY:-defaultkey}" --ticket-key "$KEY" 2>"$OUT/probe-inspect.err")"; then
  logonly "$(cat "$OUT/probe-inspect.err")"
  note "FAIL probe inspect: $(tail -n 3 "$OUT/probe-inspect.err" | tr '\n' ' ' | cut -c1-500)"
  finish FAIL "probe-inspect" 1 "initial fortress record inspect failed"
fi
note "$INSPECT_OUT"

start_zone restart || finish FAIL "zone-start-2" 1 "restarted zone did not expose metrics"
wait_metric restart '^game_fortress_persist_loaded [1-9]' \
  || finish FAIL "zone-reload" 1 "restarted Go Zone did not load the persisted record"
note "OK   restarted Go Zone loaded the record: $(fortress_metrics restart)"
stop_zone

if ! SEED_OUT="$("$PY" "$PROBE" seed --base="http://127.0.0.1:$HTTP" \
  --server-key "${NAKAMA_SERVER_KEY:-defaultkey}" --ticket-key "$KEY" 2>"$OUT/probe-seed.err")"; then
  logonly "$(cat "$OUT/probe-seed.err")"
  note "FAIL probe seed: $(tail -n 3 "$OUT/probe-seed.err" | tr '\n' ' ' | cut -c1-500)"
  finish FAIL "probe-seed" 1 "probe seed failed"
fi
note "$SEED_OUT"
NEW_VERSION="$(echo "$SEED_OUT" | sed -n 's/.*version=\([0-9][0-9]*\).*/\1/p')"
[ -n "$NEW_VERSION" ] || finish FAIL "probe-version" 1 "could not parse seeded version"

# ------------------------------------------- L2b real process + 2 UDP clients
note "== L2b real cmd/go-zone process + two independent UDP clients -> real Nakama/PostgreSQL =="
ZRUN="$(date +%s)$$"
export REAL_ZONE_E2E=1 NAKAMA_HTTP="127.0.0.1:$HTTP" ZONE_ADDR="127.0.0.1:$ZPORT" \
  ZONE_TICKET_KEY="$KEY" ZONE_METRICS_URL="http://127.0.0.1:$MPORT/metrics" \
  REAL_ZONE_RUN="$ZRUN" REAL_ZONE_EXPECT="$OUT/real_zone_expect.json"
start_player_zone || finish FAIL "player-zone-start" 1 "real player zone process did not expose metrics"
if ! ( cd "$ROOT/go-zone-server" && go test -count=1 -v -timeout 180s -run '^TestRealZoneProgression$' ./internal/e2e ) \
  > "$OUT/real-zone-phase1.log" 2>&1; then
  note "FAIL real-zone-phase1: $(grep -E 'real_zone_m7_03_test.go:[0-9]+:|^--- FAIL|^FAIL|panic:|timeout' "$OUT/real-zone-phase1.log" | tail -n 8 | tr '\n' ' ' | cut -c1-1200)"
  note "zone-player tail: $(tail -n 3 "$OUT/zone-player.log" | tr '\n' ' ' | cut -c1-400)"
  finish FAIL "real-zone-phase1" 1 "real process/two UDP client progression failed (see real-zone-phase1.log)"
fi
note "$(grep -E 'REAL_ZONE_PHASE1_OK|real zone: two hero|kill #[0-9]|real_zone_m7_03_test.go' "$OUT/real-zone-phase1.log" | sed 's/^.*real_zone_m7_03_test.go:[0-9]*: //' | tr '\n' ' ')"
curl -fsS --max-time 2 "http://127.0.0.1:$MPORT/metrics" > "$OUT/metrics-player-zone.txt" 2>/dev/null || true
note "OK   player zone metrics: $(grep -E '^(tickfire_zone_sessions|game_attacks_started|game_hits_resolved|game_deaths|tickfire_zone_inputs_rejected) ' "$OUT/metrics-player-zone.txt" | tr '\n' ' ')"
# Keep the player zone (with its 2 s heartbeat) alive through L2/L3: L3's
# join_zone must allocate the live vado_gris registry record; a stale/lost
# registry now correctly returns UNAVAILABLE instead of an empty-zone ticket.

# ---------------------------------------------------------------- L2 player
note "== L2 player: real RPCs over HTTP against real PostgreSQL =="
set +e
"$PY" "$PLAYER_PROBE" phase1 --base="http://127.0.0.1:$HTTP" \
  --server-key "${NAKAMA_SERVER_KEY:-defaultkey}" --ticket-key "$KEY" \
  --state="$OUT/player_state.json" --run-id="$PROJ" > "$OUT/player-phase1.log" 2>&1
PRC=$?
set -e
if [ "$PRC" -ne 0 ]; then
  logonly "$(cat "$OUT/player-phase1.log")"
  note "FAIL player phase1 rc=$PRC: $(grep -E 'PLAYER_PROBE_(FAIL|ERROR)' "$OUT/player-phase1.log" | tail -n 1 | cut -c1-700 || tail -n 1 "$OUT/player-phase1.log")"
  finish FAIL "player-phase1" 1 "player probe phase1 failed"
fi
note "$(grep -E '^(OK |PLAYER_PHASE1_OK)' "$OUT/player-phase1.log" || true)"

# ---------------------------------------------------------------- L3 UDP
note "== L3 real UDP + live Nakama progression (in-process Zone fixture) =="
if ! ( cd "$ROOT/go-zone-server" && \
  PROGRESSION_E2E=1 NAKAMA_HTTP="127.0.0.1:$HTTP" ZONE_TICKET_KEY="$KEY" \
  PROGRESSION_CHAR="char-prog-$PROJ" PROGRESSION_EXPECT="$OUT/progression_expect.json" \
  go test -count=1 -v -timeout 180s -run '^TestProgressionSettle$' ./internal/e2e ) \
  > "$OUT/progression-settle.log" 2>&1; then
  note "FAIL progression-settle: $(grep -E 'progression_test.go:[0-9]+:|^--- FAIL|^FAIL|panic:|timeout|^# |go: ' "$OUT/progression-settle.log" | tail -n 8 | tr '\n' ' ' | cut -c1-1200)"
  note "progression-settle tail: $(tail -n 4 "$OUT/progression-settle.log" | tr '\n' ' ' | cut -c1-500)"
  finish FAIL "progression-settle" 1 "real Nakama progression settle test failed (see run.log)"
fi
note "$(grep -E '^(--- PASS|    progression_test)' "$OUT/progression-settle.log" | tr '\n' ' ' || true)"
stop_zone

# ------------------------------------------- L2c v4 dual-batch real UDP
note "== L2c v4 dual-batch: isolated Go Zone (-event-batch -event-ack-batch) + two real UDP clients -> real Nakama/PostgreSQL =="
ZRUN_V4="${ZRUN}v4"
export REAL_ZONE_E2E=1 NAKAMA_HTTP="127.0.0.1:$HTTP" ZONE_ADDR="127.0.0.1:$ZPORT" \
  ZONE_TICKET_KEY="$KEY" ZONE_METRICS_URL="http://127.0.0.1:$MPORT/metrics" \
  REAL_ZONE_RUN="$ZRUN_V4" REAL_ZONE_EXPECT="$OUT/real_zone_v4_expect.json" REAL_ZONE_EVENT_BATCH=1
start_player_zone player-v4 v4 || finish FAIL "player-zone-v4-start" 1 "real v4 player zone process did not expose metrics"
if ! ( cd "$ROOT/go-zone-server" && go test -count=1 -v -timeout 180s -run '^TestRealZoneProgression$' ./internal/e2e ) \
  > "$OUT/real-zone-v4-phase1.log" 2>&1; then
  note "FAIL real-zone-v4-phase1: $(grep -E 'real_zone_m7_03_test.go:[0-9]+:|^--- FAIL|^FAIL|panic:|timeout' "$OUT/real-zone-v4-phase1.log" | tail -n 8 | tr '\n' ' ' | cut -c1-1200)"
  note "zone-player-v4 tail: $(tail -n 4 "$OUT/zone-player-v4.log" | tr '\n' ' ' | cut -c1-500)"
  finish FAIL "real-zone-v4-phase1" 1 "real v4 process/two UDP client progression failed (see real-zone-v4-phase1.log)"
fi
note "OK   v4 phase1: $(grep -E 'protocol mode v4|REAL_ZONE_PHASE1_OK|kill #[0-9]' "$OUT/real-zone-v4-phase1.log" | sed 's/^.*real_zone_m7_03_test.go:[0-9]*: //' | tr '\n' ' ')"
curl -fsS --max-time 2 "http://127.0.0.1:$MPORT/metrics" > "$OUT/metrics-player-v4-zone.txt" 2>/dev/null || true
note "OK   v4 server metrics: $(grep -E '^(tickfire_zone_event_single_datagrams|tickfire_zone_event_batch_datagrams|tickfire_zone_event_batch_events|tickfire_zone_event_ack_datagrams|tickfire_zone_event_ack_batch_datagrams|tickfire_zone_event_ack_items|tickfire_zone_event_batch_encode_errors|tickfire_zone_events_queue_rejected|tickfire_zone_kick_overflow|tickfire_zone_event_ack_batches_throttled) ' "$OUT/metrics-player-v4-zone.txt" | tr '\n' ' ')"
"$PY" - "$OUT/metrics-player-v4-zone.txt" <<'PYCHECK' || finish FAIL "player-zone-v4-metrics" 1 "v4 server metrics missing batch/ack non-zero"
import sys
vals = {}
for line in open(sys.argv[1], encoding="utf-8", errors="replace"):
    p = line.split()
    if len(p) == 2 and not p[0].startswith("#"):
        try: vals[p[0]] = int(float(p[1]))
        except ValueError: pass
need = ["tickfire_zone_event_batch_datagrams", "tickfire_zone_event_batch_events",
        "tickfire_zone_event_ack_batch_datagrams", "tickfire_zone_event_ack_items"]
if any(vals.get(k, 0) <= 0 for k in need):
    print("v4 metric non-zero check failed:", {k: vals.get(k) for k in need})
    sys.exit(1)
for k in ["tickfire_zone_event_batch_encode_errors", "tickfire_zone_events_queue_rejected",
          "tickfire_zone_kick_overflow", "tickfire_zone_event_ack_batches_throttled"]:
    if vals.get(k, 0) != 0:
        print("v4 error metric non-zero:", k, vals.get(k)); sys.exit(1)
PYCHECK
stop_zone
unset REAL_ZONE_EVENT_BATCH

# ---------------------------------------------------------------- restart
note "== PostgreSQL + Nakama restart on the SAME project volume =="
"${DC[@]}" down >> "$LOG" 2>&1 || finish FAIL "compose-down" 1 "compose down failed"
"${DC[@]}" up -d postgres nakama >> "$LOG" 2>&1 || finish FAIL "compose-up-2" 1 "compose up after restart failed"
wait_nakama_healthy second || finish FAIL "nakama-unhealthy-2" 1 "nakama did not become healthy after restart"
SO_SHA2="$("${DC[@]}" exec -T nakama sh -c 'sha256sum /nakama/data/modules/backend.so' 2>/dev/null | awk '{print $1}' || true)"
[ "$SO_SHA2" = "$SO_SHA" ] || finish FAIL "plugin-sha-changed" 1 "plugin sha changed across restart"
note "OK   nakama healthy after restart; plugin sha unchanged"

if ! VERIFY_OUT="$("$PY" "$PROBE" verify --base="http://127.0.0.1:$HTTP" \
  --server-key "${NAKAMA_SERVER_KEY:-defaultkey}" --ticket-key "$KEY" \
  --version "$NEW_VERSION" --owner 2 --gate 2600 2>"$OUT/probe-verify.err")"; then
  logonly "$(cat "$OUT/probe-verify.err")"
  note "FAIL probe verify: $(tail -n 3 "$OUT/probe-verify.err" | tr '\n' ' ' | cut -c1-500)"
  finish FAIL "probe-verify" 1 "fortress record did not survive PostgreSQL/Nakama restart"
fi
note "$VERIFY_OUT"

set +e
"$PY" "$PLAYER_PROBE" phase2 --base="http://127.0.0.1:$HTTP" \
  --server-key "${NAKAMA_SERVER_KEY:-defaultkey}" --ticket-key "$KEY" \
  --state="$OUT/player_state.json" --run-id="$PROJ" > "$OUT/player-phase2.log" 2>&1
PRC=$?
set -e
if [ "$PRC" -ne 0 ]; then
  logonly "$(cat "$OUT/player-phase2.log")"
  note "FAIL player phase2 rc=$PRC: $(grep -E 'PLAYER_PROBE_(FAIL|ERROR)' "$OUT/player-phase2.log" | tail -n 1 | cut -c1-700 || tail -n 1 "$OUT/player-phase2.log")"
  finish FAIL "player-phase2" 1 "player probe phase2 failed"
fi
note "$(grep -E '^(OK |SKIP |PLAYER_PHASE2_OK)' "$OUT/player-phase2.log" || true)"

if ! ( cd "$ROOT/go-zone-server" && \
  PROGRESSION_E2E=1 NAKAMA_HTTP="127.0.0.1:$HTTP" ZONE_TICKET_KEY="$KEY" \
  PROGRESSION_CHAR="char-prog-$PROJ" PROGRESSION_EXPECT="$OUT/progression_expect.json" \
  go test -count=1 -v -timeout 180s -run '^TestProgressionVerify$' ./internal/e2e ) \
  > "$OUT/progression-verify.log" 2>&1; then
  note "FAIL progression-verify: $(grep -E 'progression_test.go:[0-9]+:|^--- FAIL|^FAIL|panic:|timeout|^# |go: ' "$OUT/progression-verify.log" | tail -n 8 | tr '\n' ' ' | cut -c1-1200)"
  note "progression-verify tail: $(tail -n 4 "$OUT/progression-verify.log" | tr '\n' ' ' | cut -c1-500)"
  finish FAIL "progression-verify" 1 "real Nakama progression verify test failed (see run.log)"
fi
note "$(grep -E '^(--- PASS|    progression_test)' "$OUT/progression-verify.log" | tr '\n' ' ' || true)"

if ! ( cd "$ROOT/go-zone-server" && \
  REAL_ZONE_E2E=1 NAKAMA_HTTP="127.0.0.1:$HTTP" ZONE_TICKET_KEY="$KEY" \
  ZONE_ADDR="127.0.0.1:$ZPORT" REAL_ZONE_RUN="$ZRUN" REAL_ZONE_EXPECT="$OUT/real_zone_expect.json" \
  go test -count=1 -v -timeout 120s -run '^TestRealZoneProgressionVerify$' ./internal/e2e ) \
  > "$OUT/real-zone-phase2.log" 2>&1; then
  note "FAIL real-zone-phase2: $(grep -E 'real_zone_m7_03_test.go:[0-9]+:|^--- FAIL|^FAIL|panic:|timeout' "$OUT/real-zone-phase2.log" | tail -n 8 | tr '\n' ' ' | cut -c1-1200)"
  finish FAIL "real-zone-verify" 1 "real process/two UDP client restart readback failed (see real-zone-phase2.log)"
fi
note "$(grep -E 'REAL_ZONE_PHASE2_OK|restart verify' "$OUT/real-zone-phase2.log" | sed 's/^.*real_zone_m7_03_test.go:[0-9]*: //' | tr '\n' ' ')"

if ! ( cd "$ROOT/go-zone-server" && \
  REAL_ZONE_E2E=1 NAKAMA_HTTP="127.0.0.1:$HTTP" ZONE_TICKET_KEY="$KEY" \
  ZONE_ADDR="127.0.0.1:$ZPORT" REAL_ZONE_RUN="$ZRUN_V4" REAL_ZONE_EXPECT="$OUT/real_zone_v4_expect.json" \
  REAL_ZONE_EVENT_BATCH=1 \
  go test -count=1 -v -timeout 120s -run '^TestRealZoneProgressionVerify$' ./internal/e2e ) \
  > "$OUT/real-zone-v4-phase2.log" 2>&1; then
  note "FAIL real-zone-v4-phase2: $(grep -E 'real_zone_m7_03_test.go:[0-9]+:|^--- FAIL|^FAIL|panic:|timeout' "$OUT/real-zone-v4-phase2.log" | tail -n 8 | tr '\n' ' ' | cut -c1-1200)"
  finish FAIL "real-zone-v4-verify" 1 "real v4 process/two UDP client restart readback failed (see real-zone-v4-phase2.log)"
fi
note "OK   v4 phase2: $(grep -E 'REAL_ZONE_PHASE2_OK|restart verify' "$OUT/real-zone-v4-phase2.log" | sed 's/^.*real_zone_m7_03_test.go:[0-9]*: //' | tr '\n' ' ')"

start_zone after_pg || finish FAIL "zone-start-after-pg" 1 "zone after PostgreSQL restart did not expose metrics"
wait_metric after_pg '^game_fortress_persist_loaded [1-9]' \
  || finish FAIL "zone-reload-after-pg" 1 "zone did not load fortress state after PostgreSQL restart"
note "OK   Go Zone after PostgreSQL restart loaded record: $(fortress_metrics after_pg)"
stop_zone

finish PASS "all" 0
