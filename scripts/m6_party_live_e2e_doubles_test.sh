#!/usr/bin/env bash
# M6-3A §A doubles test for scripts/m6_party_live_e2e.sh: fake
# docker/go/curl/netstat/powershell + a fake Godot on PATH drive the REAL
# script through its isolation and verdict paths WITHOUT touching any
# real service:
#
#   * happy path -> PARTY_LIVE=PASS (the invitee's expected-disconnect
#     branch — killed after its hold marker — does not fail);
#   * a normally-exiting role with a non-zero exit code FAILS even when
#     its report is valid (unexpected failure never covered by PASS);
#   * a missing role report FAILS the strict summary (7 slots);
#   * an empty build id FAILS (build/version must be recorded);
#   * a failed compose up FAILS and still reclaims only this run's project;
#   * every docker call is scoped to this run's project — never the user's
#     services (no ps/stop/kill/rm/volume rm/system prune).
#
# Usage: bash scripts/m6_party_live_e2e_doubles_test.sh [output-dir]
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
REAL="$ROOT/scripts/m6_party_live_e2e.sh"
OUT="${1:-$ROOT/test-results/m6-3a/doubles-$(date +%Y%m%d-%H%M%S)}"
mkdir -p "$OUT"
LOG="$OUT/doubles.log"
pass=0; fails=0
say() { echo "$*" | tee -a "$LOG"; }
okc() { pass=$((pass+1)); say "PASS $*"; }
bad() { fails=$((fails+1)); say "FAIL $*"; }

make_fakes() { # make_fakes <case-dir>
  local D="$1" F="$1/fakebin" S="$1/state"
  mkdir -p "$F" "$S"
  cat > "$F/netstat" <<'EOS'
#!/usr/bin/env bash
exit 0
EOS
  cat > "$F/powershell" <<'EOS'
#!/usr/bin/env bash
exit 0
EOS
  cat > "$F/docker" <<'EOS'
#!/usr/bin/env bash
echo "docker $*" >> "$FAKE_STATE/docker.log"
case "$1" in
  compose)
    shift
    # strip global options: -p <proj>, -f <file>
    while [ $# -gt 0 ]; do
      case "$1" in
        -p) PROJ="$2"; shift 2 ;;
        -f) shift 2 ;;
        *) break ;;
      esac
    done
    echo "compose-proj=$PROJ" >> "$FAKE_STATE/compose-proj.log"
    case "$1" in
      up) [ -n "${FAKE_UP_FAIL:-}" ] && exit 1; exit 0 ;;
      down) echo "compose-down proj=$PROJ args=$*" >> "$FAKE_STATE/actions.log"; exit 0 ;;
      *) exit 0 ;;
    esac ;;
  inspect) echo "healthy"; exit 0 ;;
  exec) echo "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef  /nakama/data/modules/backend.so"; exit 0 ;;
  logs) echo "chat_presence ok zone=vado_gris_a chars=1 gen=1797800000001 seq=1"; exit 0 ;;
  *) exit 0 ;;
esac
EOS
  cat > "$F/go" <<'EOS'
#!/usr/bin/env bash
echo "go $*" >> "$FAKE_STATE/go.log"
if [ "$1" = "build" ]; then
  out=""; prev=""
  for a in "$@"; do
    [ "$prev" = "-o" ] && out="$a"
    prev="$a"
  done
  [ -n "$out" ] && { mkdir -p "$(dirname "$out")"; printf '#!/bin/sh\nexit 0\n' > "$out"; chmod +x "$out"; }
  exit 0
fi
exit 0
EOS
  cat > "$F/curl" <<'EOS'
#!/usr/bin/env bash
echo "curl $*" >> "$FAKE_STATE/curl.log"
case "$*" in
  */v2/rpc/zone_heartbeat*) echo '{"payload":"{\"ok\":true}"}'; exit 0 ;;
  */status*) echo '{"zone_id":"vado_gris_a","sessions":0,"tick":1}'; exit 0 ;;
  */v2/account/authenticate/device*) echo '{"token":"tok-fake"}'; exit 0 ;;
  */v2/rpc/get_profile*) echo '{"payload":"{\"char_ref\":\"cr_fake_pre\"}"}'; exit 0 ;;
  */v2/rpc/social_request*|*/v2/rpc/social_accept*) echo '{"payload":"{\"ok\":true}"}'; exit 0 ;;
  *) exit 0 ;;
esac
EOS
  cat > "$F/godot-fake" <<'EOS'
#!/usr/bin/env bash
# fake Godot: print_build_id, or a role report + exit code
for a in "$@"; do
  case "$a" in
    res://tools/print_build_id.gd)
      [ -n "${FAKE_EMPTY_BUILD:-}" ] && exit 0
      echo "BUILD_ID=eldmark-0.1.0-p9+dev"; exit 0 ;;
  esac
done
role=""; report=""; run=""; dev=""; name=""
for a in "$@"; do
  case "$a" in
    --party-live=*) role="${a#--party-live=}" ;;
    --e2e-report=*) report="${a#--e2e-report=}" ;;
    --e2e-run=*) run="${a#--e2e-run=}" ;;
    --device-id=*) dev="${a#--device-id=}" ;;
    --name=*) name="${a#--name=}" ;;
  esac
done
echo "[Probe] fake role=$role dev=$dev name=$name"
# the real probe writes its report BEFORE holding / exiting
if [ -z "${FAKE_NO_REPORT:-}" ] || [ "${FAKE_NO_REPORT:-}" != "$(basename "$(dirname "$report")")" ]; then
  python "$FAKE_TOOLS/make_report.py" "$role" "$dev" "$name" "$run" "$report"
fi
case "$role" in
  inviter) echo "[Probe] item10 PASS: offline/stale (fake)" ;;
  invitee) echo "[Probe] listo para cierre" ;;
esac
if [ "$role" = "invitee" ] && [ -n "${FAKE_INVITEE_RC:-}" ]; then exit "$FAKE_INVITEE_RC"; fi
rcvar="FAKE_RC_${role//-/_}"
eval "rc=\${$rcvar:-0}"
exit "$rc"
EOS
  chmod +x "$F/netstat" "$F/powershell" "$F/docker" "$F/go" "$F/curl" "$F/godot-fake"
  cat > "$D/make_report.py" <<'EOP'
import json, os, re, sys
role, dev, name, run, path = sys.argv[1:6]
REQ = {
    "inviter": [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 17, 19],
    "invitee": [1, 2, 3, 4, 5, 6, 7, 8, 15, 19],
    "invitee-rejoin": [1, 9, 11, 12, 19],
    "third": [1, 11, 12, 13, 14, 16, 17, 19],
    "inviter2": [1, 18, 19],
    "samedup": [1, 18],
}
ref = "cr_" + re.sub(r"[^a-z0-9]", "", dev.lower())
rep = {"probe": "party_live", "role": role, "run_id": run,
       "build": "eldmark-0.1.0-p9+dev", "ok": True,
       "device_id": dev, "display_name": name, "char_ref": ref,
       "errors": [], "conflicts": [], "failed_items": [], "missing_items": [],
       "findings": [{"item": i, "verdict": "PASS", "note": "doubles"} for i in REQ[role]]}
os.makedirs(os.path.dirname(path), exist_ok=True)
with open(path, "w", encoding="utf-8") as fh:
    json.dump(rep, fh, indent=2)
EOP
}

run_case() { # run_case <name> <expect-rc> <expect-status> [ENV=VAL ...]
  local name="$1" want_rc="$2" want_st="$3"; shift 3
  local D="$OUT/$name"
  make_fakes "$D"
  local F="$D/fakebin" S="$D/state"
  mkdir -p "$S"
  local envs=("PATH=$F:$PATH" "FAKE_STATE=$S" "FAKE_TOOLS=$D" "GODOT=$F/godot-fake" "E2E_ROLE_TIMEOUT=5")
  local e
  for e in "$@"; do envs+=("$e"); done
  ( cd "$D" && env "${envs[@]}" E2E_RESULTS="$D/res" bash "$REAL" > "$D/stdout.log" 2>&1 )
  local rc=$?
  say "--- case $name rc=$rc want=$want_rc"
  local last; last=$(grep -E "^PARTY_LIVE=" "$D/stdout.log" | tail -1)
  [ "$rc" = "$want_rc" ] && okc "$name: rc=$rc" || bad "$name: rc=$rc want $want_rc"
  echo "$last" | grep -q "^PARTY_LIVE=$want_st$" && okc "$name: status=$want_st" || bad "$name: status '$last' want $want_st"
  local n; n=$(grep -c "^PARTY_LIVE=" "$D/stdout.log")
  [ "$n" = 1 ] && okc "$name: exactly one PARTY_LIVE line" || bad "$name: PARTY_LIVE lines=$n"
}

# 1. happy path: the invitee's expected-disconnect branch (rc137 after its
#    hold marker) must NOT fail the acceptance
run_case happy 0 PASS FAKE_INVITEE_RC=137
D="$OUT/happy"
grep -q "role(s) exited non-zero" "$D/stdout.log" && bad "happy: reported rc failure" || okc "happy: no rc failure"
grep -q "^PARTY_LIVE=PASS" "$D/stdout.log" && okc "happy: summary PASS" || bad "happy: summary not PASS"
python - "$D/res/summary.json" <<'PY' && okc "happy: summary has 7 slots + version" || bad "happy: summary slots/version"
import json, sys
s = json.load(open(sys.argv[1], encoding="utf-8"))
ok = (s["verdict"] == "PASS" and sorted(s["slots"]) == sorted(
    ["inviter", "invitee", "invitee-rejoin", "third", "inviter2", "sam1", "sam2"])
    and s["build"] == "eldmark-0.1.0-p9+dev" and len(s.get("version", "")) == 40)
sys.exit(0 if ok else 1)
PY

# 2. non-zero exit of a normally-exiting role with a VALID report -> FAIL
run_case role_rc 1 FAIL FAKE_RC_third=1
grep -q "role(s) exited non-zero: third=1" "$OUT/role_rc/stdout.log" \
  && okc "role_rc: unexpected failure named" || bad "role_rc: reason missing"
[ -f "$OUT/role_rc/res/summary.json" ] && okc "role_rc: summary kept as evidence" || bad "role_rc: no summary"

# 3. a missing role report (sam2) -> strict summary FAIL
run_case missing_report 1 FAIL FAKE_NO_REPORT=sam2
grep -q "missing role reports: sam2" "$OUT/missing_report/res/summary.json" \
  && okc "missing_report: sam2 missing named" || bad "missing_report: missing slot not reported"

# 4. empty build id -> FAIL
run_case empty_build 1 FAIL FAKE_EMPTY_BUILD=1
grep -q "empty build id" "$OUT/empty_build/stdout.log" \
  && okc "empty_build: named" || bad "empty_build: reason missing"

# 5. compose up fails -> FAIL, only this run's project reclaimed
run_case up_fail 1 FAIL FAKE_UP_FAIL=1
grep -q "compose-down proj=m6live-" "$OUT/up_fail/state/actions.log" 2>/dev/null \
  && okc "up_fail: own project reclaimed" || bad "up_fail: reclaim missing"
grep -q "compose up failed" "$OUT/up_fail/stdout.log" \
  && okc "up_fail: reason named" || bad "up_fail: reason missing"

# 6. isolation: no forbidden docker subcommand in any case; project scoped
forbidden=0
for d in "$OUT"/*/; do
  [ -f "$d/state/docker.log" ] || continue
  grep -E "^docker (ps|stop|kill|rm|rmi|volume rm|network rm|system|container)" "$d/state/docker.log" \
    && { forbidden=1; bad "forbidden docker call in $(basename "$d")"; }
done
[ "$forbidden" = 0 ] && okc "isolation: no forbidden docker subcommand"
say "== RESULT pass=$pass fail=$fails =="
[ "$fails" = 0 ]
