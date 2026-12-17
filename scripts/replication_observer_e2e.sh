#!/usr/bin/env bash
# M6-1C §2 real-client replication: ONE Godot observer watches a zone that
# also holds63 Go bots (+ the zone's dummy =64 sessions), so every snapshot
# the observer applies carries63 peers + dummy =64 records — past the
#55-record single-packet budget, i.e. every frame is two MsgSnapshotPart
# datagrams. The observer reports frame completeness, per-frame unique
# net_ids, remote position changes and the grounded/airborne split; the Go
# bots report their own session integrity.
#
# Usage (from eldmark-online/): ZONE_TICKET_KEY=... bash scripts/replication_observer_e2e.sh
# Evidence lands in test-results/replication-observer/ (git-ignored).
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GODOT="${GODOT:-$ROOT/../.tools/Godot_v4.7.2-stable_win64.exe}"
KEY="${ZONE_TICKET_KEY:-m6-e2e-key-2026}"
RES="${E2E_RESULTS:-$ROOT/test-results/replication-observer}"
CLIENT="$ROOT/godot-client"
mkdir -p "$RES/watcher"

echo "== build go-zone =="
(cd "$ROOT/go-zone-server" && go build -o /tmp/go-zone.exe ./cmd/go-zone) || exit 1

echo "== clean leftovers =="
taskkill //IM Godot_v4.7.2-stable_win64.exe //F >/dev/null 2>&1
for pid in $(netstat -ano | grep ":24700" | grep -oE "[0-9]+$" | sort -u); do
  taskkill //PID "$pid" //F >/dev/null 2>&1
done
sleep 1

echo "== start zone (max64, dummy on) =="
# Capacity matches the scenario exactly:63 bots +1 Godot observer.
/tmp/go-zone.exe -addr 127.0.0.1:24700 -metrics 127.0.0.1:24701 -zone vado_gris \
  -ticket-key "$KEY" -max-players=64 -dummy \
  -nakama-addr=127.0.0.1:8450 > "$RES/zone.log" 2>&1 &
ZONE_PID=$!

echo "== start nakama =="
(cd "$ROOT/nakama-server" && ZONE_TICKET_KEY="$KEY" docker compose up -d postgres nakama) || exit 1
for i in $(seq 1 40); do
  st=$(docker inspect -f '{{.State.Health.Status}}' template_nk_backend 2>/dev/null)
  [ "$st" = "healthy" ] && break; sleep 3
done
echo "nakama=$st"
[ "$st" = "healthy" ] || { kill $ZONE_PID; exit 1; }

echo "== start63 Go bots =="
(cd "$ROOT/go-zone-server" && \
  E2E_ZONE_ADDR=127.0.0.1:24700 E2E_TICKET_KEY="$KEY" E2E_BOTS=63 E2E_BOTS_HOLD=45s \
  go test -count=1 -v -timeout 240s -run TestExternalZoneWatchBots ./internal/e2e/ \
  > "$RES/bots.log" 2>&1) &
BOTS_JOB=$!

# Wait for the roster marker so the observer's >55 wait starts near full.
joined=0
for i in $(seq 1 90); do
  if grep -q "E2E_BOTS_JOINED=63" "$RES/bots.log" 2>/dev/null; then joined=1; break; fi
  sleep 1
done
echo "bots_joined=$joined"
[ "$joined" = "1" ] || { echo "bots never joined"; tail -20 "$RES/bots.log"; kill $ZONE_PID; exit 1; }

echo "== start Godot watcher =="
"$GODOT" --path "$CLIENT" -- --nakama=127.0.0.1:8450 --device-id=watch-device-0001 \
  --name=Watcher --realm=solmarch \
  --e2e=watcher --e2e-report="$RES/watcher/report.json" \
  --e2e-shots="$RES/watcher" > "$RES/watcher/client.log" 2>&1 &
WATCH_PID=$!

# Wait for the watcher (its window is5s after the >55 mark).
for i in $(seq 1 150); do
  kill -0 $WATCH_PID 2>/dev/null || break
  sleep 1
done
kill -0 $WATCH_PID 2>/dev/null && { kill $WATCH_PID; echo "watcher timeout"; }
wait $WATCH_PID 2>/dev/null; WATCH_RC=$?

# The bots hold for E2E_BOTS_HOLD; wait for their job too.
wait $BOTS_JOB 2>/dev/null; BOTS_RC=$?

echo "== zone metrics =="
curl -s http://127.0.0.1:24701/metrics > "$RES/zone_metrics.txt" 2>/dev/null
kill $ZONE_PID 2>/dev/null

echo "== reports =="
echo "--- watcher (rc=$WATCH_RC) ---"
cat "$RES/watcher/report.json" 2>/dev/null || tail -25 "$RES/watcher/client.log"
echo "--- bots (rc=$BOTS_RC) ---"
grep -E "E2E_BOTS_JOINED|E2E_BOTS_DONE|FAIL|ok  " "$RES/bots.log" | tail -5

echo "== acceptance =="
fail=0
[ "$WATCH_RC" = "0" ] || { echo "FAIL watcher rc=$WATCH_RC"; fail=1; }
[ -f "$RES/watcher/report.json" ] || { echo "FAIL no watcher report"; fail=1; }
if [ -f "$RES/watcher/report.json" ]; then
  grep -q '"ok": true' "$RES/watcher/report.json" || { echo "FAIL watcher ok!=true"; fail=1; }
  # records_min >55 (every applied frame sharded) and a clean unique-id stream.
  grep -qE '"records_min": (5[6-9]|[6-9][0-9])' "$RES/watcher/report.json" \
    || { echo "FAIL records_min not >55"; fail=1; }
  grep -q '"dup_frames": 0' "$RES/watcher/report.json" \
    || { echo "FAIL duplicate net_id inside a frame"; fail=1; }
  grep -qE '"distinct_ids": ([6-9][0-9])' "$RES/watcher/report.json" \
    || { echo "FAIL distinct_ids <56"; fail=1; }
  grep -qE '"moved_peers": [1-9]' "$RES/watcher/report.json" \
    || { echo "FAIL no remote peer moved"; fail=1; }
fi
grep -q "E2E_BOTS_DONE" "$RES/bots.log" || { echo "FAIL bots did not finish"; fail=1; }
grep -q "failed=0" "$RES/bots.log" || { echo "FAIL bot input failures"; fail=1; }

if [ "$fail" = "0" ]; then
  echo "REPLICATION_OBSERVER=PASS"
else
  echo "REPLICATION_OBSERVER=FAIL"
fi
exit $fail
