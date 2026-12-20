#!/usr/bin/env bash
# M6-2C-03 §1 — command-double verification of scripts/m6_party_e2e.sh:
# fake docker/netstat/curl/go/godot/taskkill on PATH drive the real script
# through every isolation path WITHOUT touching any real service:
#
#   port conflict / missing dependency / missing probe → BLOCKED, and
#   nothing was started; an unhealthy stack, dead zones → BLOCKED with
#   only-this-run's resources reclaimed; gate/probe/report failures and
#   a probe timeout → FAIL; the happy path → PASS with the run lock,
#   the compose stack and the zone children all reclaimed. Every run
#   must carry EXACTLY ONE PARTY_E2E= line, and the fakes must never
#   see a forbidden command (psql/volume/network/system) or a taskkill.
#
# Usage: bash scripts/m6_party_e2e_doubles_test.sh [output-dir]
# Exit: 0 = every case passed,1 = at least one failed.
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
REAL="$ROOT/scripts/m6_party_e2e.sh"
OUT="${1:-$ROOT/test-results/m6-2c-03/doubles-$(date +%Y%m%d-%H%M%S)}"
mkdir -p "$OUT"
LOG="$OUT/doubles.log"
FAKE="$OUT/fakebin"
mkdir -p "$FAKE"
pass=0; fails=0
say() { echo "$*" | tee -a "$LOG"; }
okc()  { say "PASS $*"; pass=$((pass+1)); }
bad()  { say "FAIL $*"; fails=$((fails+1)); }

# ---------------------------------------------------------------- fake bins
# Every fake records its invocation under $FAKE_STATE (per case) so the
# assertions can prove WHAT was called — and that nothing forbidden was.
cat > "$FAKE/docker" <<'EOF'
#!/usr/bin/env bash
echo "docker $*" >> "$FAKE_STATE/docker.log"
case "$1 $2" in
  "info ") exit 0 ;;
  "compose ps") cat "$FAKE_STATE/containers.txt" 2>/dev/null; exit 0 ;;
  "compose up") echo "ctr-created" > "$FAKE_STATE/containers.txt"; exit "${FAKE_UP_RC:-0}" ;;
  "compose down")
    echo "compose-down" >> "$FAKE_STATE/actions.log"
    rm -f "$FAKE_STATE/containers.txt"; exit 0 ;;
  "compose stop")
    echo "compose-stop" >> "$FAKE_STATE/actions.log"; exit 0 ;;
  "inspect -f") cat "$FAKE_STATE/health.txt" 2>/dev/null || echo healthy; exit 0 ;;
  "rm -f")
    echo "docker-rm $3" >> "$FAKE_STATE/actions.log"
    grep -v "^$3$" "$FAKE_STATE/containers.txt" > "$FAKE_STATE/c.tmp" 2>/dev/null || true
    mv "$FAKE_STATE/c.tmp" "$FAKE_STATE/containers.txt" 2>/dev/null || true
    exit 0 ;;
  "volume "*|"network "*|"system "*)
    echo "FORBIDDEN $*" >> "$FAKE_STATE/forbidden.log"; exit 1 ;;
esac
exit 0
EOF
cat > "$FAKE/netstat" <<'EOF'
#!/usr/bin/env bash
echo "netstat $*" >> "$FAKE_STATE/netstat.log"
if [ -n "${FAKE_BUSY_PORT:-}" ]; then
  echo "  TCP    0.0.0.0:$FAKE_BUSY_PORT           0.0.0.0:0              LISTENING       9999"
fi
exit 0
EOF
cat > "$FAKE/curl" <<'EOF'
#!/usr/bin/env bash
echo "curl $*" >> "$FAKE_STATE/curl.log"
case "$*" in
  */status*)
    if [ "${FAKE_ZONES_READY:-1}" = 1 ]; then echo "ok"; exit 0; else exit 22; fi ;;
esac
exit 0
EOF
cat > "$FAKE/go" <<'EOF'
#!/usr/bin/env bash
echo "go $*" >> "$FAKE_STATE/go.log"
if [ "$1" = "build" ]; then
  out=""; prev=""
  for a in "$@"; do
    [ "$prev" = "-o" ] && out="$a"
    prev="$a"
  done
  if [ -n "$out" ]; then
    mkdir -p "$(dirname "$out")"
    # a fake zone binary: records its own pid (cleanup assertions), then
    # parks itself so the script's readiness wait sees a live child
    printf '#!/bin/sh\necho $$ >> "$0.pid"\nexec sleep 3600\n' > "$out"
    chmod +x "$out"
  fi
  exit 0
fi
exit "${FAKE_GO_RC:-0}"
EOF
cat > "$FAKE/godot" <<'EOF'
#!/usr/bin/env bash
echo "godot $*" >> "$FAKE_STATE/godot.log"
report=""; runid=""
for a in "$@"; do
  case "$a" in
    --report=*) report="${a#--report=}" ;;
    --run-id=*) runid="${a#--run-id=}" ;;
  esac
done
case "$*" in
  *rate_burst_probe*)
    mode="${FAKE_RATE:-ok}"
    [ "$mode" = "timeout" ] && { echo $$ > "$FAKE_STATE/godot.pid"; exec sleep 3600; }
    [ "$mode" = "rc1" ] && exit 1
    if [ -n "$report" ]; then
      if [ "$mode" = "stale" ]; then
        printf '{"run_id":"old-run-999","ok":true,"admitted":5,"rate_refused":3,"other_refused":0}' > "$report"
      else
        printf '{"run_id":"%s","ok":true,"admitted":5,"rate_refused":3,"other_refused":0}' "$runid" > "$report"
      fi
    fi
    exit 0 ;;
  *party_probe*)
    mode="${FAKE_PROBE:-ok}"
    [ "$mode" = "timeout" ] && { echo $$ > "$FAKE_STATE/godot.pid"; exec sleep 3600; }
    [ "$mode" = "rc1" ] && exit 1
    if [ -n "$report" ]; then
      case "$mode" in
        stale)
          printf '{"run_id":"old-run-999","ok":true,"cases":[{"name":"invite","result":"pass","recipients":["cr_a"]}]}' > "$report" ;;
        zero)
          printf '{"run_id":"%s","ok":true,"cases":[]}' "$runid" > "$report" ;;
        failcase)
          printf '{"run_id":"%s","ok":false,"cases":[{"name":"invite","result":"fail","recipients":[]}]}' "$runid" > "$report" ;;
        norecipients)
          printf '{"run_id":"%s","ok":true,"cases":[{"name":"invite","result":"pass"}]}' "$runid" > "$report" ;;
        subset)
          # expected ⊂ actual is NOT enough: recipients must EQUAL the
          # expectation (M6-2C-04 E) — a report claiming fewer receivers
          # than actually got the message hides a leak
          printf '{"run_id":"%s","ok":true,"cases":[{"name":"roster_join","result":"pass","recipients":["cr_a","cr_b"],"expect_recipients":["cr_a"]}]}' "$runid" > "$report" ;;
        *)
          printf '{"run_id":"%s","ok":true,"cases":[{"name":"invite_delivered","result":"pass","recipients":["cr_a"],"expect_recipients":["cr_a"]},{"name":"roster_join","result":"pass","recipients":["cr_a","cr_b"]}]}' "$runid" > "$report" ;;
      esac
    fi
    exit 0 ;;
esac
exit 0
EOF
# safety net: if the script under test EVER called taskkill, the fake
# records it (and fails) instead of touching a real process
cat > "$FAKE/taskkill" <<'EOF'
#!/usr/bin/env bash
echo "FORBIDDEN taskkill $*" >> "$FAKE_STATE/forbidden.log"
exit 1
EOF
chmod +x "$FAKE"/*
echo "fakes written to $FAKE" | tee -a "$LOG"

# ---------------------------------------------------------------- runner
LOCK="$ROOT/test-results/m6-party-e2e/.lock"
cleanup_leftovers() {
  # hygiene: any fake zone still parked (a case that missed its cleanup)
  local pidfile pid
  for pidfile in "$OUT"/*/res/bin/go-zone.exe.pid; do
    [ -f "$pidfile" ] || continue
    while read -r pid; do
      [ -n "$pid" ] && kill "$pid" 2>/dev/null && say "hygiene: killed leftover fake zone pid $pid"
    done < "$pidfile"
  done
  # the shared run lock must never outlive this test
  if [ -d "$LOCK" ]; then
    local opid; opid="$(cat "$LOCK/pid" 2>/dev/null || true)"
    if [ -z "$opid" ] || ! kill -0 "$opid" 2>/dev/null; then
      rm -rf "$LOCK" 2>/dev/null && say "hygiene: removed stale lock"
    fi
  fi
}
trap cleanup_leftovers EXIT

run_case() { # run_case <name> <want_exit> <want_status> [K=V ...]
  local name="$1" want_exit="$2" want_status="$3"; shift 3
  local dir="$OUT/$name"
  rm -rf "$dir"; mkdir -p "$dir/state"
  echo "healthy" > "$dir/state/health.txt"
  : > "$dir/state/forbidden.log"
  # a HEALTH_CONTENT=... argument overrides the stack's health answer
  local a
  for a in "$@"; do
    case "$a" in
      HEALTH_CONTENT=*) echo "${a#HEALTH_CONTENT=}" > "$dir/state/health.txt" ;;
    esac
  done

  env FAKE_STATE="$dir/state" PATH="$FAKE:$PATH" \
      E2E_RESULTS="$dir/res" GODOT="$FAKE/godot" \
      PARTY_PROBE="$ROOT/testdata/party_prompt_contract_v1.json" \
      E2E_HEALTH_TRIES=2 E2E_HEALTH_SLEEP=0 \
      E2E_ZONE_TRIES=2 E2E_ZONE_SLEEP=0 E2E_HEARTBEAT_SLEEP=0 \
      "$@" bash "$REAL" > "$dir/stdout.log" 2>&1
  local rc=$?
  local report="$dir/res/report.txt"

  [ "$rc" = "$want_exit" ] && okc "$name: exit=$rc" \
    || bad "$name: exit=$rc want=$want_exit ($(tail -3 "$dir/stdout.log" | tr '\n' ' '))"
  if [ -f "$report" ]; then
    local n; n=$(grep -c "PARTY_E2E=" "$report")
    [ "$n" = 1 ] && okc "$name: exactly one PARTY_E2E line" \
      || bad "$name: PARTY_E2E lines=$n (want1)"
    grep -q "PARTY_E2E=$want_status" "$report" && okc "$name: status=$want_status" \
      || bad "$name: status != $want_status ($(grep PARTY_E2E= "$report" | tr '\n' ' '))"
  else
    bad "$name: no report at $report"
  fi
  # forbidden commands must NEVER appear (psql/volume/network/system/taskkill)
  if [ -s "$dir/state/forbidden.log" ]; then
    bad "$name: forbidden command: $(head -2 "$dir/state/forbidden.log" | tr '\n' ' ')"
  else
    okc "$name: no forbidden command"
  fi
  # the shared lock is released after every case
  [ ! -d "$LOCK" ] && okc "$name: run lock released" \
    || bad "$name: run lock leaked"
}

# ---------------------------------------------------------------- cases
say "== m6_party_e2e doubles $(date -Is) =="

# 0. the isolation contract itself must hold before anything runs
if bash "$REAL" --dry-run > "$OUT/dry-run.log" 2>&1; then
  okc "dry-run: green (isolation self-checks hold)"
else
  bad "dry-run: failed — refusing to run further cases"
  say "RESULT pass=$pass fail=$fails"; exit1
fi

# 1. a busy port is a CONFLICT: blocked, nothing started, lock released
run_case port_conflict 3 BLOCKED FAKE_BUSY_PORT=8450
if grep -q "compose up" "$OUT/port_conflict/state/docker.log" 2>/dev/null; then
  bad "port_conflict: compose was started despite the conflict"
else
  okc "port_conflict: nothing was started"
fi
grep -q "port conflict: 8450" "$OUT/port_conflict/res/report.txt" 2>/dev/null \
  && okc "port_conflict: reason names the port" \
  || bad "port_conflict: reason missing"

# 2. missing dependency → blocked, nothing started (docker info as a
#    dependency probe is legitimate; compose up would not be)
run_case deps_missing 3 BLOCKED GODOT=/nonexistent/Godot_v4.7.2.exe
if grep -q "compose up" "$OUT/deps_missing/state/docker.log" 2>/dev/null; then
  bad "deps_missing: compose was started despite the missing dependency"
else
  okc "deps_missing: nothing was started"
fi

# 3. missing probe → blocked (before any resource), never a fake PASS
run_case probe_missing 3 BLOCKED PARTY_PROBE=/nonexistent/party_probe.gd
grep -q "party probe missing" "$OUT/probe_missing/res/report.txt" 2>/dev/null \
  && okc "probe_missing: reason names the probe" \
  || bad "probe_missing: reason missing"
if grep -q "compose up" "$OUT/probe_missing/state/docker.log" 2>/dev/null; then
  bad "probe_missing: compose was started despite the missing probe"
else
  okc "probe_missing: nothing was started"
fi

# 4. a failing gate exits BEFORE any resource is taken
run_case gate_fail 1 FAIL FAKE_GO_RC=1
grep -q "FAIL nakama vet" "$OUT/gate_fail/res/report.txt" 2>/dev/null \
  && okc "gate_fail: the failing gate is named" \
  || bad "gate_fail: failing gate not named"
if [ -f "$OUT/gate_fail/state/docker.log" ]; then
  bad "gate_fail: docker was invoked after a failed gate"
else
  okc "gate_fail: nothing was started"
fi

# 5. the stack never becomes healthy → BLOCKED + own stack reclaimed
run_case nakama_unhealthy 3 BLOCKED HEALTH_CONTENT=unhealthy
grep -q "compose-down" "$OUT/nakama_unhealthy/state/actions.log" 2>/dev/null \
  && okc "nakama_unhealthy: own stack reclaimed (compose down)" \
  || bad "nakama_unhealthy: stack NOT reclaimed"

# 6. zones never ready → BLOCKED + own zones + stack reclaimed
run_case zones_notready 3 BLOCKED FAKE_ZONES_READY=0
grep -q "zones never became ready" "$OUT/zones_notready/res/report.txt" 2>/dev/null \
  && okc "zones_notready: reason names the zones" \
  || bad "zones_notready: reason missing"
grep -q "compose-down" "$OUT/zones_notready/state/actions.log" 2>/dev/null \
  && okc "zones_notready: own stack reclaimed" \
  || bad "zones_notready: stack NOT reclaimed"
# the zone children this run started must be dead now
zones_dead=1
for pidfile in "$OUT/zones_notready/res/bin/go-zone.exe.pid"; do
  if [ -f "$pidfile" ]; then
    while read -r pid; do
      [ -n "$pid" ] || continue
      if kill -0 "$pid" 2>/dev/null; then zones_dead=0; kill "$pid" 2>/dev/null; fi
    done < "$pidfile"
  fi
done
[ "$zones_dead" = 1 ] && okc "zones_notready: own zone children killed" \
  || bad "zones_notready: a zone child leaked"

# 7. probe exit≠0 → FAIL (with reclamation)
run_case probe_rc1 1 FAIL FAKE_PROBE=rc1
grep -q "party probe exited rc=1" "$OUT/probe_rc1/res/report.txt" 2>/dev/null \
  && okc "probe_rc1: reason names the rc" || bad "probe_rc1: reason missing"
grep -q "compose-down" "$OUT/probe_rc1/state/actions.log" 2>/dev/null \
  && okc "probe_rc1: own stack reclaimed" || bad "probe_rc1: stack NOT reclaimed"

# 8. probe timeout → FAIL, the probe process itself is dead
run_case probe_timeout 1 FAIL FAKE_PROBE=timeout E2E_PROBE_TIMEOUT=2
grep -q "timed out" "$OUT/probe_timeout/res/report.txt" 2>/dev/null \
  && okc "probe_timeout: reason names the timeout" || bad "probe_timeout: reason missing"
if [ -f "$OUT/probe_timeout/state/godot.pid" ]; then
  gpid="$(cat "$OUT/probe_timeout/state/godot.pid")"
  if kill -0 "$gpid" 2>/dev/null; then
    bad "probe_timeout: the probe process survived the timeout"
    kill "$gpid" 2>/dev/null
  else
    okc "probe_timeout: the probe process was killed"
  fi
else
  bad "probe_timeout: no probe pid recorded"
fi

# 9. report validation: stale run_id → FAIL
run_case report_stale 1 FAIL FAKE_PROBE=stale
grep -q "stale run_id" "$OUT/report_stale/res/report.txt" 2>/dev/null \
  && okc "report_stale: stale report rejected" || bad "report_stale: rejection missing"

# 10. report validation: zero cases → FAIL
run_case report_zero 1 FAIL FAKE_PROBE=zero
grep -q "zero cases" "$OUT/report_zero/res/report.txt" 2>/dev/null \
  && okc "report_zero: zero-case report rejected" || bad "report_zero: rejection missing"

# 11. report validation: a failed case → FAIL
run_case report_failcase 1 FAIL FAKE_PROBE=failcase
grep -q "case failed" "$OUT/report_failcase/res/report.txt" 2>/dev/null \
  && okc "report_failcase: failed case rejected" || bad "report_failcase: rejection missing"

# 12. report validation: missing recipients → FAIL
run_case report_norecipients 1 FAIL FAKE_PROBE=norecipients
grep -q "missing recipients" "$OUT/report_norecipients/res/report.txt" 2>/dev/null \
  && okc "report_norecipients: missing recipients rejected" \
  || bad "report_norecipients: rejection missing"

# 12b. report validation: expected ⊂ actual must FAIL (set equality)
run_case report_subset 1 FAIL FAKE_PROBE=subset
grep -q "expected" "$OUT/report_subset/res/report.txt" 2>/dev/null \
  && okc "report_subset: subset recipients rejected" \
  || bad "report_subset: rejection missing"

# 13. the rate probe is judged SEPARATELY: a stale rate report fails
#     RATE_BURST without poisoning the party verdict
run_case rate_stale 0 PASS FAKE_PROBE=ok FAKE_RATE=stale
grep -q "PARTY_E2E=PASS" "$OUT/rate_stale/res/report.txt" 2>/dev/null \
  && okc "rate_stale: party verdict stays PASS" \
  || bad "rate_stale: party verdict wrong"
grep -q "RATE_BURST=FAIL" "$OUT/rate_stale/res/report.txt" 2>/dev/null \
  && okc "rate_stale: rate verdict is its own FAIL line" \
  || bad "rate_stale: rate verdict missing/wrong"

# 14. happy path: everything green, everything reclaimed
run_case happy 0 PASS FAKE_PROBE=ok FAKE_RATE=ok
report="$OUT/happy/res/report.txt"
grep -q "PARTY_E2E=PASS" "$report" && okc "happy: PARTY_E2E=PASS" \
  || bad "happy: not PASS"
grep -q "RATE_BURST=PASS" "$report" && okc "happy: RATE_BURST=PASS" \
  || bad "happy: rate verdict missing"
grep -q "report valid: run_id=" "$report" && okc "happy: report validated by run id" \
  || bad "happy: report validation missing"
grep -q "compose-down" "$OUT/happy/state/actions.log" 2>/dev/null \
  && okc "happy: own stack reclaimed" || bad "happy: stack NOT reclaimed"
if [ -f "$OUT/happy/res/bin/go-zone.exe.pid" ]; then
  hd=1
  while read -r pid; do
    [ -n "$pid" ] || continue
    if kill -0 "$pid" 2>/dev/null; then hd=0; kill "$pid" 2>/dev/null; fi
  done < "$OUT/happy/res/bin/go-zone.exe.pid"
  [ "$hd" = 1 ] && okc "happy: own zone children killed" \
    || bad "happy: a zone child leaked"
else
  bad "happy: zone pid file missing"
fi
if [ -s "$OUT/happy/state/forbidden.log" ]; then
  bad "happy: forbidden command: $(head -2 "$OUT/happy/state/forbidden.log" | tr '\n' ' ')"
else
  okc "happy: no forbidden command"
fi

say "== RESULT pass=$pass fail=$fails =="
[ "$fails" = 0 ] || exit 1
exit 0
