#!/usr/bin/env bash
# M6-2A Phase3: friends & blocks acceptance.
#
#   1. TestSocialLive — three independent accounts (A/B on realm 1 holding
#      LIVE sessions in DIFFERENT zones, C the enemy on realm 2, D the
#      block victim): find, request/accept idempotency, concurrent
#      bidirectional convergence, decline, enemy refusal, account-level
#      silent block across a character switch, unblock, relogin — ending
#      with durable markers (A–B friends, A blocked D).
#   2. Restart the Nakama container → TestSocialLiveRestartPersist re-reads
#      the markers with fresh sessions (Postgres-backed persistence).
#   3. SocialProbe — a NORMAL Godot client drives the friends window with
#      input events only (Esc → Friends → type → find → add/cancel, enemy
#      refusal, block/unblock, accept the injected request, remove).
#
# Usage: ZONE_TICKET_KEY=... bash scripts/m6_social_e2e.sh   (from eldmark-online/)
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GODOT="${GODOT:-$ROOT/../.tools/Godot_v4.7.2-stable_win64.exe}"
KEY="${ZONE_TICKET_KEY:-m6-social-key-2026}"
RES="${E2E_RESULTS:-$ROOT/test-results/m6-social}"
CLIENT="$ROOT/godot-client"
NAKAMA="127.0.0.1:8450"
rm -rf "$RES"
mkdir -p "$RES/client"

echo "== build go-zone =="
(cd "$ROOT/go-zone-server" && go build -o /tmp/go-zone.exe ./cmd/go-zone) || exit 1

echo "== clean leftovers =="
taskkill //IM Godot_v4.7.2-stable_win64.exe //F >/dev/null 2>&1
# Zone ports only — never 8450/8449 (Docker's forwards for the container).
for port in 24700 24701 24702 24703; do
  for pid in $(netstat -ano | grep ":$port" | grep -oE "[0-9]+$" | sort -u); do
    taskkill //PID "$pid" //F >/dev/null 2>&1
  done
done
sleep 1

echo "== start nakama (plugin rebuilt with the social RPCs) =="
(cd "$ROOT/nakama-server" && ZONE_TICKET_KEY="$KEY" ZONE_ID=vado_gris_a \
  docker compose up -d --build postgres nakama) || exit 1
wait_healthy() {
  local st=""
  for _i in $(seq 1 40); do
    st=$(docker inspect -f '{{.State.Health.Status}}' template_nk_backend 2>/dev/null)
    [ "$st" = "healthy" ] && break
    sleep 3
  done
  echo "nakama=$st"
  [ "$st" = "healthy" ]
}
wait_healthy || exit 1

echo "== reset progression + social storage (fresh accounts per run) =="
docker exec template_nk_postgres psql -U postgres -d nakama -c \
  "DELETE FROM storage WHERE collection='eldmark';" >/dev/null 2>&1 || true

echo "== start zone A (24700/24701) =="
/tmp/go-zone.exe -addr 127.0.0.1:24700 -metrics 127.0.0.1:24701 -zone vado_gris_a \
  -ticket-key "$KEY" -nakama-addr=$NAKAMA > "$RES/zone_a.log" 2>&1 &
ZONE_A_PID=$!
echo "== start zone B (24702/24703) =="
/tmp/go-zone.exe -addr 127.0.0.1:24702 -metrics 127.0.0.1:24703 -zone vado_gris_b \
  -ticket-key "$KEY" -nakama-addr=$NAKAMA > "$RES/zone_b.log" 2>&1 &
ZONE_B_PID=$!
a=""; b=""
for _i in $(seq 1 30); do
  a=$(curl -sf http://127.0.0.1:24701/status 2>/dev/null || true)
  b=$(curl -sf http://127.0.0.1:24703/status 2>/dev/null || true)
  [ -n "$a" ] && [ -n "$b" ] && break
  sleep 1
done
[ -n "$a" ] && [ -n "$b" ] || { echo "zones not serving"; kill $ZONE_A_PID $ZONE_B_PID 2>/dev/null; exit 1; }
sleep 3 # heartbeats into the registry

echo "== phase 1: live account matrix (cross-zone sessions) =="
(cd "$ROOT/go-zone-server" && \
  MULTI_ZONE_E2E=1 NAKAMA_HTTP=$NAKAMA ZONE_TICKET_KEY="$KEY" \
  E2E_TICKET_KEY="$KEY" \
  E2E_ZONE_ADDR=127.0.0.1:24700 E2E_ZONE_ADDR_B=127.0.0.1:24702 \
  go test -count=1 -run 'TestSocialLive$|TestSocialLiveLimits$|TestSocialLiveCapacityRace$' -v ./internal/e2e/) \
  > "$RES/matrix.log" 2>&1 || { echo "MATRIX=FAIL"; tail -30 "$RES/matrix.log"; kill $ZONE_A_PID $ZONE_B_PID 2>/dev/null; exit 1; }
# "(" pins the exact test: TestSocialLive must not match the Limits name.
grep -q -- "--- PASS: TestSocialLive (" "$RES/matrix.log" || { echo "MATRIX=FAIL"; tail -30 "$RES/matrix.log"; exit 1; }
grep -q -- "--- PASS: TestSocialLiveLimits (" "$RES/matrix.log" || { echo "LIMITS=FAIL"; tail -30 "$RES/matrix.log"; exit 1; }
grep -q -- "--- PASS: TestSocialLiveCapacityRace (" "$RES/matrix.log" || { echo "CAPACITY=FAIL"; tail -30 "$RES/matrix.log"; exit 1; }
echo "MATRIX=PASS"
echo "LIMITS=PASS"
echo "CAPACITY=PASS"

echo "== phase 2: restart Nakama, markers must survive =="
docker restart template_nk_backend >/dev/null || exit 1
wait_healthy || exit 1
(cd "$ROOT/go-zone-server" && \
  MULTI_ZONE_E2E=1 NAKAMA_HTTP=$NAKAMA ZONE_TICKET_KEY="$KEY" \
  go test -count=1 -run 'TestSocialLiveRestartPersist$' -v ./internal/e2e/) \
  > "$RES/persist.log" 2>&1 || { echo "PERSIST=FAIL"; tail -30 "$RES/persist.log"; exit 1; }
grep -q -- "--- PASS: TestSocialLiveRestartPersist (" "$RES/persist.log" || { echo "PERSIST=FAIL"; tail -30 "$RES/persist.log"; exit 1; }
echo "PERSIST=PASS"

echo "== phase 3: arrange the probe's counterparties =="
# The probe logs in as MenuAna with --device-id=menu-ana-0001: pre-create
# that account's character and have the existing SocialBoris send the
# incoming request BEFORE the client starts (deterministic UI state).
python -I - "$NAKAMA" "$RES" <<'PY' || exit 1
import json, sys, urllib.request, urllib.error, base64, time
host, res_dir = sys.argv[1], sys.argv[2]
BASIC = "Basic " + base64.b64encode(b"defaultkey:").decode()

def post(url, body, headers):
    req = urllib.request.Request(url, data=json.dumps(body).encode(),
                                 headers=headers)
    with urllib.request.urlopen(req, timeout=10) as r:
        return json.load(r)

def auth(device):
    out = post(f"http://{host}/v2/account/authenticate/device?create=true",
               {"id": device}, {"Authorization": BASIC,
                                "Content-Type": "application/json"})
    return out["token"]

def rpc(token, rid, payload):
    # Nakama's HTTP RPC body is the payload as a JSON *string*.
    env = post(f"http://{host}/v2/rpc/{rid}", json.dumps(payload),
               {"Authorization": "Bearer " + token,
                "Content-Type": "application/json"})
    inner = env.get("payload", "")
    return json.loads(inner) if inner else {}

tok_a = auth("menu-ana-0001")
# The client derives its character id as "char-" + display name
# (nakama_flow.gd): the SAME id here or the probe logs into a SECOND
# MenuAna character and the arranged request lands on the wrong one.
rpc(tok_a, "get_profile", {"character_id": "char-MenuAna",
                           "character_name": "MenuAna", "realm": 1})
tok_b = auth("soc-boris-0001")
found = rpc(tok_b, "social_find", {"name": "MenuAna"})
if not found.get("found"):
    sys.exit("MenuAna not findable after get_profile")
ref_a = found["char_ref"]
mine = rpc(tok_b, "social_find", {"name": "SocialBoris"})
if not mine.get("found"):
    sys.exit("SocialBoris not found")
ref_b = mine["char_ref"]
rpc(tok_b, "social_request", {"actor_ref": ref_b, "char_ref": ref_a})
listing = rpc(tok_b, "social_list", {"actor_ref": ref_b})
incoming = [e for e in listing.get("outgoing", []) if e.get("ref") == ref_a]
if not incoming:
    sys.exit("B->MenuAna request did not land")
open(res_dir + "/arrange.json", "w").write(json.dumps(
    {"ref_menu_ana": ref_a, "ref_boris": ref_b}, indent=2))
print("arranged: Boris -> MenuAna pending")
PY

echo "== phase 4: hold Boris in zone B while the probe runs =="
# The probe plays MenuAna in zone A; Boris holds a LIVE session in zone B
# the whole time, so the accept it clicks completes a cross-zone
# friendship through the normal menus (M6-2A §3.3).
HOLD_FLAG="$RES/probe_done.flag"
rm -f "$HOLD_FLAG"
(cd "$ROOT/go-zone-server" && \
  MULTI_ZONE_E2E=1 NAKAMA_HTTP=$NAKAMA ZONE_TICKET_KEY="$KEY" \
  E2E_TICKET_KEY="$KEY" E2E_ZONE_ADDR_B=127.0.0.1:24702 \
  E2E_HOLD_FLAG="$HOLD_FLAG" \
  go test -count=1 -run 'TestSocialHoldProbePeer$' -v ./internal/e2e/) \
  > "$RES/hold.log" 2>&1 &
HOLD_PID=$!
# Wait until the peer is actually IN the zone before starting the probe.
for _i in $(seq 1 40); do
  grep -q "Boris held in zone B" "$RES/hold.log" 2>/dev/null && break
  kill -0 $HOLD_PID 2>/dev/null || break
  sleep 1
done
grep -q "Boris held in zone B" "$RES/hold.log" 2>/dev/null || { echo "HOLD=FAIL (peer never joined)"; tail -20 "$RES/hold.log"; kill $HOLD_PID 2>/dev/null; exit 1; }

echo "== phase 5: normal player through the friends window =="
"$GODOT" --path "$CLIENT" -- --nakama=$NAKAMA --device-id=menu-ana-0001 \
  --name=MenuAna --realm=vardheim --zone=vado_gris_a \
  --social-probe --e2e-report="$RES/client/report.json" \
  --e2e-shots="$RES/client" > "$RES/client/client.log" 2>&1
PROBE_RC=$?
echo "probe rc=$PROBE_RC"
touch "$HOLD_FLAG"
wait $HOLD_PID
HOLD_RC=$?
echo "hold rc=$HOLD_RC"
grep -q -- "--- PASS: TestSocialHoldProbePeer (" "$RES/hold.log" || { echo "HOLD=FAIL"; tail -20 "$RES/hold.log"; exit 1; }
echo "HOLD=PASS"

curl -s http://127.0.0.1:24701/status > "$RES/zone_a_status.json" 2>/dev/null
curl -s http://127.0.0.1:24703/status > "$RES/zone_b_status.json" 2>/dev/null
kill $ZONE_A_PID $ZONE_B_PID 2>/dev/null

echo "== report =="
cat "$RES/client/report.json" 2>/dev/null || tail -40 "$RES/client/client.log"
echo
echo "== screenshots =="
ls -1 "$RES/client"/*.png 2>/dev/null

# --- acceptance gates -------------------------------------------------------
if [ "$PROBE_RC" -eq 0 ] && [ "$HOLD_RC" -eq 0 ] && \
  grep -q '"ok": true' "$RES/client/report.json" 2>/dev/null && \
  grep -q '"probe": "social_menu"' "$RES/client/report.json" 2>/dev/null && \
  [ -f "$RES/client/01_world.png" ] && \
  [ -f "$RES/client/03_window.png" ] && \
  [ -f "$RES/client/02_outgoing.png" ] && \
  [ -f "$RES/client/03_enemy_refused.png" ] && \
  [ -f "$RES/client/04_blocked.png" ] && \
  [ -f "$RES/client/05_unblocked.png" ] && \
  [ -f "$RES/client/06_incoming.png" ] && \
  [ -f "$RES/client/07_friends.png" ] && \
  [ -f "$RES/client/08_removed.png" ]; then
  echo "SOCIAL_E2E=PASS"
  exit 0
fi
echo "SOCIAL_E2E=FAIL"
exit 1
