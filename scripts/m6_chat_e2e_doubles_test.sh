#!/usr/bin/env bash
# M6-3A §D2 doubles test for scripts/m6_chat_e2e.sh: fake docker/go/
# curl/netstat/powershell + a fake Godot prove the isolated script
# never kills by name/port, never touches the user's stack, and only
# reclaims its own compose project on port conflict, startup failure and
# abnormal exit.
#
# Usage: bash scripts/m6_chat_e2e_doubles_test.sh [output-dir]
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
REAL="$ROOT/scripts/m6_chat_e2e.sh"
OUT="${1:-$ROOT/test-results/m6-3a/chat-doubles-$(date +%Y%m%d-%H%M%S)}"
mkdir -p "$OUT"
LOG="$OUT/doubles.log"
pass=0; fails=0
say() { echo "$*" | tee -a "$LOG"; }
okc() { pass=$((pass+1)); say "PASS $*"; }
bad() { fails=$((fails+1)); say "FAIL $*"; }

# static isolation: no kill-by-name, no kill-by-port, no default stack,
# no database wipe, no fixed default ports
grep -qE "taskkill|\bkillall\b|Stop-Process -Name" "$REAL" \
  && bad "static: kill by process name present" || okc "static: no kill by process name"
grep -qE "for port in|netstat.*kill|taskkill //PID" "$REAL" \
  && bad "static: kill by port present" || okc "static: no kill by port"
grep -qE "template_nk|DELETE FROM storage|docker compose up" "$REAL" \
  && bad "static: default stack / storage wipe present" || okc "static: no default stack reuse or storage wipe"
grep -qE "127\.0\.0\.1:8450|127\.0\.0\.1:24700" "$REAL" \
  && bad "static: fixed default port present" || okc "static: no fixed default ports"
grep -q "compose .*down" "$REAL" && grep -E "compose .*down" "$REAL" | grep -v -- "-p " | grep -v "grep -q" | grep -q . \
  && bad "static: unscoped compose down present" || okc "static: compose down is project-scoped"

make_fakes() { # make_fakes <case-dir> [busy-ports]
  local D="$1" busy="${2:-}" F="$1/fakebin" S="$1/state"
  mkdir -p "$F" "$S"
  cat > "$F/netstat" <<EOS
#!/usr/bin/env bash
if [ -n "$busy" ]; then
  for p in 18449 18450 18451 18459 18460 18461 18469 18470 18471 25699 25700 25701 25702 25703 25709 25710 25711 25712 25713 25719 25720 25721 25722 25723; do
    echo "  TCP    0.0.0.0:\$p           0.0.0.0:0              LISTENING       1"
  done
fi
exit 0
EOS
  cat > "$F/powershell" <<'EOS'
#!/usr/bin/env bash
echo "powershell $*" >> "$FAKE_STATE/powershell.log"
exit 0
EOS
  cat > "$F/docker" <<'EOS'
#!/usr/bin/env bash
echo "docker $*" >> "$FAKE_STATE/docker.log"
case "$1" in
  compose)
    shift
    while [ $# -gt 0 ]; do
      case "$1" in
        -p) PROJ="$2"; shift 2 ;;
        -f) shift 2 ;;
        *) break ;;
      esac
    done
    case "$1" in
      up) [ -n "${FAKE_UP_FAIL:-}" ] && exit 1; exit 0 ;;
      down) echo "compose-down proj=$PROJ args=$*" >> "$FAKE_STATE/actions.log"; exit 0 ;;
      *) exit 0 ;;
    esac ;;
  inspect) echo "healthy"; exit 0 ;;
  exec) echo "deadbeef  /nakama/data/modules/backend.so"; exit 0 ;;
  logs) echo "log line"; exit 0 ;;
  stats) echo "mem=1MB cpu=0%"; exit 0 ;;
  *) exit 0 ;;
esac
EOS
  cat > "$F/go" <<'EOS'
#!/usr/bin/env bash
echo "go $*" >> "$FAKE_STATE/go.log"
out=""; prev=""
for a in "$@"; do [ "$prev" = "-o" ] && out="$a"; prev="$a"; done
[ -n "$out" ] && { mkdir -p "$(dirname "$out")"; printf '#!/bin/sh\nexit 0\n' > "$out"; chmod +x "$out"; }
exit 0
EOS
  cat > "$F/curl" <<'EOS'
#!/usr/bin/env bash
echo "curl $*" >> "$FAKE_STATE/curl.log"
case "$*" in
  */v2/rpc/zone_heartbeat*) echo '{"payload":"{\"ok\":true}"}'; exit 0 ;;
  */status*) echo '{"zone_id":"vado_gris_a","sessions":0,"tick":1}'; exit 0 ;;
  */metrics*) echo "tick_ms=1"; exit 0 ;;
  *) exit 0 ;;
esac
EOS
  cat > "$F/godot-fake" <<'EOS'
#!/usr/bin/env bash
# fake Godot: chat_probe writes a report + exit code from the environment
for a in "$@"; do
  case "$a" in
    --report=*) rep="${a#--report=}" ;;
  esac
done
echo "[Probe] fake godot"
if [ -n "${rep:-}" ]; then
  mkdir -p "$(dirname "$rep")"
  printf '{"ok":%s,"has_session":%s,"echoed":%s}' \
    "${FAKE_PROBE_OK:-true}" "${FAKE_PROBE_OK:-true}" "${FAKE_PROBE_OK:-true}" > "$rep"
fi
[ -n "${FAKE_PROBE_FAIL:-}" ] && exit 1
exit 0
EOS
  chmod +x "$F/netstat" "$F/powershell" "$F/docker" "$F/go" "$F/curl" "$F/godot-fake"
}

run_case() { # run_case <name> <want_rc> <busy_ports> [ENV=VAL...]
  local name="$1" want_rc="$2" busy="$3"; shift 3
  local D="$OUT/$name"
  make_fakes "$D" "$busy"
  local envs=("PATH=$D/fakebin:$PATH" "FAKE_STATE=$D/state" "GODOT=$D/fakebin/godot-fake")
  local e; for e in "$@"; do envs+=("$e"); done
  ( cd "$D" && env "${envs[@]}" E2E_RESULTS="$D/res" bash "$REAL" > "$D/stdout.log" 2>&1 )
  local rc=$?
  say "--- case $name rc=$rc want=$want_rc"
  [ "$rc" = "$want_rc" ] && okc "$name: rc=$rc" || bad "$name: rc=$rc want $want_rc"
}

# 1. every candidate port busy -> BLOCKED (exit 3), nothing started
run_case port_conflict 3 busy
grep -q "BLOCKED no free nakama port set" "$OUT/port_conflict/stdout.log" \
  && okc "port_conflict: BLOCKED named" || bad "port_conflict: not BLOCKED"
[ ! -f "$OUT/port_conflict/state/docker.log" ] && okc "port_conflict: docker never called" || bad "port_conflict: docker was called"
[ ! -f "$OUT/port_conflict/state/go.log" ] && okc "port_conflict: go never called" || bad "port_conflict: go was called"
grep -q "^CHAT_E2E=FAIL" "$OUT/port_conflict/stdout.log" && okc "port_conflict: status FAIL line" || bad "port_conflict: no status line"

# 2. compose up fails -> FAIL + only own project reclaimed
run_case up_fail 1 "" FAKE_UP_FAIL=1
grep -q "compose up failed" "$OUT/up_fail/stdout.log" && okc "up_fail: reason named" || bad "up_fail: reason missing"
grep -q "compose-down proj=m6chat-" "$OUT/up_fail/state/actions.log" 2>/dev/null \
  && okc "up_fail: own project reclaimed" || bad "up_fail: reclaim missing"
grep -q "^CHAT_E2E=FAIL" "$OUT/up_fail/stdout.log" && okc "up_fail: status FAIL line" || bad "up_fail: no status line"

# 3. probe fails (abnormal exit) -> FAIL, cleanup still reclaims own project
run_case probe_fail 1 "" FAKE_PROBE_FAIL=1 FAKE_PROBE_OK=false
grep -q "CHAT_PHASE0=FAIL" "$OUT/probe_fail/stdout.log" && okc "probe_fail: phase0 FAIL" || bad "probe_fail: phase0 not FAIL"
grep -q "compose-down proj=m6chat-" "$OUT/probe_fail/state/actions.log" 2>/dev/null \
  && okc "probe_fail: own project reclaimed" || bad "probe_fail: reclaim missing"
grep -q "^CHAT_E2E=FAIL" "$OUT/probe_fail/stdout.log" && okc "probe_fail: status FAIL line" || bad "probe_fail: no status line"

# 4. isolation across every case: no forbidden docker subcommand, no
#    template_* container touched, no fixed default port hit by curl
forbidden=0
for d in "$OUT"/*/; do
  [ -f "$d/state/docker.log" ] || continue
  if grep -qE "^docker (ps|stop|kill|rm|rmi|volume|network|system|container)" "$d/state/docker.log"; then
    forbidden=1; bad "forbidden docker call in $(basename "$d")"
  fi
  if grep -q "template_" "$d/state/docker.log"; then
    forbidden=1; bad "template container referenced in $(basename "$d")"
  fi
  [ -f "$d/state/curl.log" ] && grep -qE "127\.0\.0\.1:(8450|24700)\b" "$d/state/curl.log" \
    && { forbidden=1; bad "fixed default port hit in $(basename "$d")"; }
done
[ "$forbidden" = 0 ] && okc "isolation: no forbidden docker call, template ref or fixed default port"
say "== RESULT pass=$pass fail=$fails =="
[ "$fails" = 0 ]
