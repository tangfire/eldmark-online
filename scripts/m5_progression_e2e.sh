#!/usr/bin/env bash
# M5-3 progression persistence E2E: login -> profile -> zone kill ->
# HMAC settle -> Nakama Storage, then a real Nakama/PostgreSQL restart and
# a re-login that must read the same totals.
# Usage: ZONE_TICKET_KEY=... bash scripts/m5_progression_e2e.sh   (from eldmark-online/)
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
KEY="${ZONE_TICKET_KEY:-m5-prog-key}"
NAKAMA_HTTP="${NAKAMA_HTTP:-127.0.0.1:8450}"
EXPECT="$ROOT/test-results/progression/expect.json"
# Fresh character per run: the volume persists, so a fixed id would start
# the second run with a non-zero profile.
PROGRESSION_CHAR="char-prog-$(date +%s)"
export PROGRESSION_CHAR
mkdir -p "$(dirname "$EXPECT")"

echo "== build go-zone =="
(cd "$ROOT/go-zone-server" && go build -o /tmp/go-zone.exe ./cmd/go-zone) || exit 1

echo "== clean leftovers =="
taskkill //IM Godot_v4.7.2-stable_win64.exe //F >/dev/null 2>&1
for pid in $(netstat -ano | grep ":24700" | grep -oE "[0-9]+$" | sort -u); do
  taskkill //PID "$pid" //F >/dev/null 2>&1
done
sleep 1

echo "== build & start nakama (plugin with progression RPCs) =="
(cd "$ROOT/nakama-server" && ZONE_TICKET_KEY="$KEY" docker compose up -d --build postgres nakama) || exit 1
for i in $(seq 1 60); do
  st=$(docker inspect -f '{{.State.Health.Status}}' template_nk_backend 2>/dev/null)
  [ "$st" = "healthy" ] && break; sleep 3
done
echo "nakama=$st"
[ "$st" = "healthy" ] || exit 1

echo "== phase1: settle (login -> profile -> zone kill -> storage) =="
(cd "$ROOT/go-zone-server" && \
  PROGRESSION_E2E=1 NAKAMA_HTTP="$NAKAMA_HTTP" ZONE_TICKET_KEY="$KEY" \
  PROGRESSION_EXPECT="$EXPECT" \
  go test -count=1 -v -run 'TestProgressionSettle' ./internal/e2e/) || exit 1

echo "== restart Nakama + PostgreSQL (same volume) =="
(cd "$ROOT/nakama-server" && ZONE_TICKET_KEY="$KEY" docker compose down) || exit 1
sleep 2
(cd "$ROOT/nakama-server" && ZONE_TICKET_KEY="$KEY" docker compose up -d postgres nakama) || exit 1
for i in $(seq 1 60); do
  st=$(docker inspect -f '{{.State.Health.Status}}' template_nk_backend 2>/dev/null)
  [ "$st" = "healthy" ] && break; sleep 3
done
echo "nakama_after_restart=$st"
[ "$st" = "healthy" ] || exit 1

echo "== phase2: verify after restart (fresh login, same totals) =="
(cd "$ROOT/go-zone-server" && \
  PROGRESSION_E2E=1 NAKAMA_HTTP="$NAKAMA_HTTP" ZONE_TICKET_KEY="$KEY" \
  PROGRESSION_EXPECT="$EXPECT" \
  go test -count=1 -v -run 'TestProgressionVerify' ./internal/e2e/) || exit 1

echo "== progression E2E OK =="
