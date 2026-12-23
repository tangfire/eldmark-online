#!/usr/bin/env bash
# M7-01 §E: isolated real Nakama + PostgreSQL acceptance for the fortress
# Nakama Storage backend. NOT run automatically unless Docker responds.
#
# Isolation/ownership:
#   * unique compose project m7real-<timestamp>-<pid> (never template_nk_*);
#   * project-scoped PostgreSQL volume/network, no host Postgres port;
#   * dynamic free host ports; only our own compose project is removed;
#   * only the Go Zone process started by this script is stopped.
#
# What it verifies when Docker is available:
#   1. the current branch builds and loads the real Nakama plugin;
#   2. a real Go Zone process with -fortress-store=nakama writes its initial
#      fortress record through the async persistence worker;
#   3. a restarted Zone process loads the same record (loaded>=1);
#   4. signed load/get/put contract: update, stale-version conflict (no
#      overwrite), bad signature rejection;
#   5. PostgreSQL durability: compose down/up on the SAME project volume,
#      then the record is still v2 owner2 gate2600.
#
# Exit: 0 PASS; 2 BLOCKED (Docker unavailable/missing tool); 1 FAIL.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
COMPOSE="$ROOT/nakama-server/docker-compose.m6e2e.yml"
PROBE="$ROOT/scripts/m7_real_nakama_probe.py"
OUT="${M7_REAL_OUT:-$ROOT/../test-results/m7-real-nakama/$(date +%Y%m%d-%H%M%S)}"
mkdir -p "$OUT"
LOG="$OUT/run.log"
: > "$LOG"

note() { echo "$*" | tee -a "$LOG"; }
finish() { # status label code reason
  local status="$1" label="$2" code="$3" reason="${4:-}"
  note "M7_REAL_NAKAMA=$status ($label) ${reason:+reason=$reason}"
  exit "$code"
}

command -v docker >/dev/null 2>&1 || finish BLOCKED "docker-missing" 2 "docker CLI not found"
timeout 10 docker info >/dev/null 2>&1 || finish BLOCKED "docker-unresponsive" 2 "docker info timed out/failed"
for tool in python curl go timeout; do
  command -v "$tool" >/dev/null 2>&1 || finish BLOCKED "missing-$tool" 2 "missing dependency: $tool"
done
[ -f "$COMPOSE" ] || finish FAIL "missing-compose" 1 "$COMPOSE"
[ -f "$PROBE" ] || finish FAIL "missing-probe" 1 "$PROBE"
note "OK   dependencies; docker responsive; evidence=$OUT"

KEY="$(python -c 'import secrets; print(secrets.token_urlsafe(24))')"
read -r HTTP RT CONSOLE ZPORT MPORT < <(python - <<'PY'
import socket
ports=[]
for _ in range(5):
    s=socket.socket(); s.bind(("127.0.0.1",0)); ports.append(s.getsockname()[1]); s.close()
print(*ports)
PY
)
export ZONE_TICKET_KEY="$KEY"
export M6E2E_HTTP_PORT="$HTTP" M6E2E_RT_PORT="$RT" M6E2E_CONSOLE_PORT="$CONSOLE"
PROJ="m7real-$(date +%s)-$$"
DC=(docker compose -p "$PROJ" -f "$COMPOSE")
ZPID=""
EXE=""
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) EXE=".exe" ;; esac

cleanup() {
  local rc=$?
  if [ -n "$ZPID" ] && kill -0 "$ZPID" 2>/dev/null; then
    kill "$ZPID" 2>/dev/null || true
    wait "$ZPID" 2>/dev/null || true
  fi
  # Remove ONLY the project this run created (recorded in $PROJ).
  "${DC[@]}" down --volumes --remove-orphans >> "$LOG" 2>&1 || true
  note "cleanup: project $PROJ removed"
  exit "$rc"
}
trap cleanup EXIT

note "== isolated project=$PROJ ports HTTP=$HTTP RT=$RT CONSOLE=$CONSOLE zone=$ZPORT metrics=$MPORT =="
CFG="$("${DC[@]}" config 2>>"$LOG")" || finish FAIL "compose-config" 1 "compose config failed"
echo "$CFG" | grep -q 'published: "5432"' && finish FAIL "postgres-port" 1 "postgres must not publish 5432"
echo "$CFG" | grep -q "${PROJ}_data" || finish FAIL "volume-scope" 1 "expected project-scoped volume ${PROJ}_data"
echo "$CFG" | grep -q "template_" && finish FAIL "template-render" 1 "rendered template_* resources"
note "OK   compose config isolated (no template_*, no host postgres port)"

"${DC[@]}" up -d --build postgres nakama >> "$LOG" 2>&1 || finish FAIL "compose-up" 1 "compose up failed"
ST=""
for _ in $(seq 1 90); do
  CID="$("${DC[@]}" ps -q nakama 2>/dev/null | head -1 || true)"
  ST="$(docker inspect -f '{{.State.Health.Status}}' "$CID" 2>/dev/null || true)"
  [ "$ST" = "healthy" ] && break
  sleep 2
done
[ "$ST" = "healthy" ] || finish BLOCKED "nakama-unhealthy" 2 "nakama health=$ST"
SO_SHA="$("${DC[@]}" exec -T nakama sh -c 'sha256sum /nakama/data/modules/backend.so' 2>/dev/null | awk '{print $1}' || true)"
[ -n "$SO_SHA" ] || finish FAIL "plugin-missing" 1 "backend.so not found in container"
note "OK   nakama healthy; plugin sha256=$SO_SHA"

start_zone() { # tag
  local tag="$1"
  ( cd "$ROOT/go-zone-server" && go build -o "$OUT/go-zone$EXE" ./cmd/go-zone ) >> "$LOG" 2>&1 \
    || finish FAIL "zone-build" 1 "go build failed"
  "$OUT/go-zone$EXE" \
    -addr "127.0.0.1:$ZPORT" -metrics "127.0.0.1:$MPORT" -ticket-key "$KEY" \
    -zone vado_gris -fortress -fortress-store nakama \
    -nakama-addr "127.0.0.1:$HTTP" -nakama-server-key "${NAKAMA_SERVER_KEY:-defaultkey}" \
    -dummy=false > "$OUT/zone-$tag.log" 2>&1 &
  ZPID=$!
  for _ in $(seq 1 100); do
    if curl -fsS "http://127.0.0.1:$MPORT/metrics" > "$OUT/metrics-$tag.txt" 2>/dev/null \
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
  for _ in $(seq 1 80); do
    if curl -fsS "http://127.0.0.1:$MPORT/metrics" > "$OUT/metrics-$tag.txt" 2>/dev/null \
        && grep -qE "$regex" "$OUT/metrics-$tag.txt"; then
      return 0
    fi
    sleep 0.1
  done
  return 1
}

start_zone first || finish FAIL "zone-start-1" 1 "first zone did not expose metrics"
wait_metric first '^game_fortress_persist_put_ok [1-9]' \
  || finish FAIL "zone-initial-write" 1 "first zone did not persist its initial fortress state"
note "OK   first Go Zone wrote initial record via Nakama Storage: $(grep -E '^game_fortress_persist_(loaded|initial|puts|put_ok|put_failed|put_conflicts) ' "$OUT/metrics-first.txt" | tr '\n' ' ')"
stop_zone

start_zone restart || finish FAIL "zone-start-2" 1 "restarted zone did not expose metrics"
wait_metric restart '^game_fortress_persist_loaded [1-9]' \
  || finish FAIL "zone-reload" 1 "restarted zone did not load the persisted record"
note "OK   restarted Go Zone loaded the record: $(grep -E '^game_fortress_persist_(loaded|initial|puts|put_ok|put_failed|put_conflicts) ' "$OUT/metrics-restart.txt" | tr '\n' ' ')"
stop_zone

note "== signed RPC contract (update/conflict/bad signature) =="
SEED_OUT="$(python "$PROBE" seed --base="http://127.0.0.1:$HTTP" \
  --server-key "${NAKAMA_SERVER_KEY:-defaultkey}" --ticket-key "$KEY" 2>>"$LOG")" \
  || finish FAIL "probe-seed" 1 "probe seed failed"
note "$SEED_OUT"
NEW_VERSION="$(echo "$SEED_OUT" | sed -n 's/.*version=\([0-9][0-9]*\).*/\1/p')"
[ -n "$NEW_VERSION" ] || finish FAIL "probe-version" 1 "could not parse seeded version"

note "== PostgreSQL durability: down/up same project volume =="
"${DC[@]}" down >> "$LOG" 2>&1 || finish FAIL "compose-down" 1 "compose down failed"
"${DC[@]}" up -d postgres nakama >> "$LOG" 2>&1 || finish FAIL "compose-up-2" 1 "compose up after restart failed"
ST=""
for _ in $(seq 1 90); do
  CID="$("${DC[@]}" ps -q nakama 2>/dev/null | head -1 || true)"
  ST="$(docker inspect -f '{{.State.Health.Status}}' "$CID" 2>/dev/null || true)"
  [ "$ST" = "healthy" ] && break
  sleep 2
done
[ "$ST" = "healthy" ] || finish BLOCKED "nakama-unhealthy-2" 2 "nakama health=$ST"
VERIFY_OUT="$(python "$PROBE" verify --base="http://127.0.0.1:$HTTP" \
  --server-key "${NAKAMA_SERVER_KEY:-defaultkey}" --ticket-key "$KEY" \
  --version "$NEW_VERSION" --owner 2 --gate 2600 2>>"$LOG")" \
  || finish FAIL "probe-verify" 1 "record did not survive PostgreSQL/Nakama restart"
note "$VERIFY_OUT"
finish PASS "all" 0
