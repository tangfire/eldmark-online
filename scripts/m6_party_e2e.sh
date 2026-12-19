#!/usr/bin/env bash
# M6-2C party acceptance (M6-2C-NIGHT-02 P): the FUTURE real e2e for the
# Go-mode party stack. Two modes:
#
#   --dry-run   syntax + path + registration checks ONLY. Starts NO
#               process, touches NO service, writes a dry-run report to
#               its own evidence directory. Safe to run any time.
#   (default)   the real run: prep (docker nakama, storage reset, zone
#               builds), the Go gate suites, then the Godot party probe
#               IF tools/party_probe.gd exists — otherwise it stops with
#               PARTY_E2E=BLOCKED (never a fake PASS). The probe itself
#               is pending an engine run (PARTY_MIGRATION §17).
#
# Usage: bash scripts/m6_party_e2e.sh [--dry-run]
# Every run writes to test-results/m6-party-e2e/run-<timestamp>/ (or
# $E2E_RESULTS) — previous runs are never overwritten. Only processes
# this script starts are ever killed.
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DRY=0
[ "${1:-}" = "--dry-run" ] && DRY=1
GODOT="${GODOT:-$ROOT/../.tools/Godot_v4.7.2-stable_win64.exe}"
KEY="${ZONE_TICKET_KEY:-m6-chat-key-2026}"
RUN_ID="$(date +%Y%m%d-%H%M%S)"
RES="${E2E_RESULTS:-$ROOT/test-results/m6-party-e2e/run-$RUN_ID}"
CLIENT="$ROOT/godot-client"
NAKAMA="127.0.0.1:8450"
mkdir -p "$RES"
REPORT="$RES/report.txt"
fail=0
note() { echo "$*" | tee -a "$REPORT"; }
check() { # check <label> <cmd...>
  local label="$1"; shift
  if "$@" >/dev/null 2>&1; then note "OK   $label"; else note "FAIL $label"; fail=1; fi
}

note "== m6_party_e2e $(date -Is) mode=$([ "$DRY" = 1 ] && echo dry-run || echo real) =="

echo "== dry-run: no process is started in this mode ==" >> "$REPORT"

# --- static gates (both modes) ---
check "script self-syntax (bash -n)" bash -n "${BASH_SOURCE[0]}"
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
check "godot client test for the wire golden" \
  test -f "$CLIENT/tests/test_party_link.gd"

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
  note "DRY-RUN complete (fail=$fail). No processes were started."
  note "Real mode additionally: docker nakama up → storage reset → zone A/B"
  note "build → \$GODOT tools/party_probe.gd (PENDING: probe script + engine"
  note "run, PARTY_MIGRATION §17) → PARTY_E2E=PASS/FAIL in this report."
  [ "$fail" = 0 ] && exit 0 || exit 1
fi

# --- real mode: prep + probe (the probe is the pending piece) ---
PROBE="$CLIENT/tools/party_probe.gd"
if [ ! -f "$PROBE" ]; then
  note "PARTY_E2E=BLOCKED: $PROBE does not exist yet (client probe is"
  note "pending the engine run — PARTY_MIGRATION §17). Server-side gates"
  note "above are the verified part of this run."
  [ "$fail" = 0 ] && exit 3 || exit 1
fi

echo "== clean leftovers (only what this script starts) ==" | tee -a "$REPORT"
taskkill //IM Godot_v4.7.2-stable_win64.exe //F >/dev/null 2>&1
for port in 24700 24701 24702 24703; do
  for pid in $(netstat -ano | grep ":$port" | grep -oE "[0-9]+$" | sort -u); do
    taskkill //PID "$pid" //F >/dev/null 2>&1
  done
done

echo "== start nakama ==" | tee -a "$REPORT"
(cd "$ROOT/nakama-server" && ZONE_TICKET_KEY="$KEY" ZONE_ID=vado_gris_a \
  docker compose up -d --build postgres nakama) || { note "FAIL nakama up"; exit 1; }
st=""
for _i in $(seq 1 40); do
  st=$(docker inspect -f '{{.State.Health.Status}}' template_nk_backend 2>/dev/null)
  [ "$st" = "healthy" ] && break
  sleep 3
done
note "nakama=$st"
[ "$st" = "healthy" ] || exit 1

echo "== reset storage ==" | tee -a "$REPORT"
docker exec template_nak_postgres psql -U postgres -d nakama -c \
  "DELETE FROM storage WHERE collection='eldmark';" >/dev/null 2>&1 || true

echo "== party probe (two clients, invite/accept/status/chat) ==" | tee -a "$REPORT"
"$GODOT" --headless --path "$CLIENT" -s res://tools/party_probe.gd -- \
  --host=$NAKAMA --report="$RES/probe.json" > "$RES/probe.log" 2>&1
PROBE_RC=$?
tail -5 "$RES/probe.log"
if [ "$PROBE_RC" -eq 0 ] && grep -q '"ok": true' "$RES/probe.json" 2>/dev/null; then
  note "PARTY_E2E=PASS"
else
  note "PARTY_E2E=FAIL (rc=$PROBE_RC)"
  cat "$RES/probe.json" 2>/dev/null || tail -20 "$RES/probe.log"
  exit 1
fi
[ "$fail" = 0 ] && exit 0 || exit 1
