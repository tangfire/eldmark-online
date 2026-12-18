package e2e

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tangfire/eldmark-online/go-zone-server/internal/auth"
	"github.com/tangfire/tickfire/protocol"
)

// externalTicket signs a join ticket for an EXTERNAL zone process with the
// key that process was started with (E2E_TICKET_KEY).
func externalTicket(t testing.TB, key, characterID, name, zoneID string, expiresAt int64) string {
	t.Helper()
	claims := auth.Claims{
		UserID: "user-" + characterID, CharacterID: characterID, CharacterName: name,
		ZoneID: zoneID, IssuedAt: time.Now().Unix(), ExpiresAt: expiresAt,
		Nonce:    characterID + "-nonce-" + time.Now().Format("150405.000000000"),
		Protocol: auth.ProtocolVersion,
		Realm:    1, // explicit faction (M6-2A): join order assigns nothing
	}
	tok, err := auth.Sign(claims, []byte(key))
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// TestExternalZoneWatchBots (M6-1C §2) holds N bot sessions against an
// EXTERNAL cmd/go-zone process while a real Godot observer watches the same
// zone:63 bots + the observer =64 sessions, so the observer's snapshots
// carry63 peers + dummy =64 records — past the55-record single-packet
// budget, i.e. every frame it applies is sharded. The bots keep moving so
// the observer can prove remote position changes. Skipped unless
// E2E_ZONE_ADDR is set (the script wires the scenario); E2E_TICKET_KEY must
// match the zone's -ticket-key.
func TestExternalZoneWatchBots(t *testing.T) {
	addrStr := os.Getenv("E2E_ZONE_ADDR")
	if addrStr == "" {
		t.Skip("E2E_ZONE_ADDR unset: external-zone scenario not requested")
	}
	key := os.Getenv("E2E_TICKET_KEY")
	if key == "" {
		t.Fatal("E2E_TICKET_KEY unset: cannot sign tickets for the external zone")
	}
	botCount := 63
	if v := os.Getenv("E2E_BOTS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 63 {
			t.Fatalf("E2E_BOTS=%q invalid (1..63)", v)
		}
		botCount = n
	}
	hold := 15 * time.Second
	if v := os.Getenv("E2E_BOTS_HOLD"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			t.Fatalf("E2E_BOTS_HOLD=%q: %v", v, err)
		}
		hold = d
	}
	// The zone the tickets are minted for (M6-1A: the matrix script occupies
	// a third, capacity-limited zone with these bots).
	zoneID := os.Getenv("E2E_ZONE_ID")
	if zoneID == "" {
		zoneID = "vado_gris"
	}
	udpAddr, err := net.ResolveUDPAddr("udp", addrStr)
	if err != nil {
		t.Fatalf("resolve %s: %v", addrStr, err)
	}

	// Join every bot with handshake retries (the link may drop a packet).
	joinStart := time.Now()
	bots := make([]*bot, 0, botCount)
	selfID := make(map[*bot]uint16, botCount)
	for i := 0; i < botCount; i++ {
		name := fmt.Sprintf("Watch%02d", i)
		charID := fmt.Sprintf("char-watch-%02d", i)
		b := newBotMode(t, udpAddr, true)
		authDeadline := time.Now().Add(10 * time.Second)
		gotWelcome := false
		for time.Now().Before(authDeadline) && !gotWelcome {
			if err := b.auth(externalTicket(t, key, charID, name, zoneID,
				time.Now().Add(60*time.Second).Unix())); err != nil {
				t.Fatal(err)
			}
			if _, err := b.waitWelcome(500 * time.Millisecond); err == nil {
				gotWelcome = true
			}
		}
		if !gotWelcome {
			t.Fatalf("%s: no WELCOME from %s", name, addrStr)
		}
		readyDeadline := time.Now().Add(10 * time.Second)
		var spawn protocol.Event
		gotSpawn := false
		for time.Now().Before(readyDeadline) && !gotSpawn {
			if err := b.ready(); err != nil {
				t.Fatal(err)
			}
			if ev, err := b.waitSpawnNamed(name, 500*time.Millisecond); err == nil {
				spawn = ev
				gotSpawn = true
			}
		}
		if !gotSpawn {
			t.Fatalf("%s: no own SPAWN", name)
		}
		bots = append(bots, b)
		selfID[b] = spawn.Target
	}
	joinDur := time.Since(joinStart)
	t.Logf("joined %d bots against %s in %.1fs", botCount, addrStr, joinDur.Seconds())

	// Hold: keep the sessions live and MOVING for the observer's window.
	deadline := time.Now().Add(hold)
	var (
		wg      sync.WaitGroup
		batches atomic.Uint64
		failed  atomic.Uint64
	)
	for i, b := range bots {
		wg.Add(1)
		go func(i int, b *bot) {
			defer wg.Done()
			baseX, baseY := loadMoveFor(i)
			var nextTick, prevTick uint32
			var prevButtons uint16
			for time.Now().Before(deadline) {
				b.mu.Lock()
				var snapTick uint32
				if b.snapArrivals > 0 {
					snapTick = b.lastSnap.ServerTick
				}
				b.mu.Unlock()
				if snapTick == 0 {
					time.Sleep(5 * time.Millisecond)
					continue
				}
				if nextTick == 0 {
					nextTick = snapTick + 8
				}
				if nextTick > snapTick+25 {
					time.Sleep(2 * time.Millisecond)
					continue
				}
				tick := nextTick
				nextTick++
				// Reverse every ~60 input ticks (~1 s): a bot walking one
				// fixed direction pins against the arena walls within
				// seconds, so the observer's window would see a frozen
				// roster (moved_peers=0). Reversing keeps every session
				// demonstrably moving inside any measurement window.
				flip := 1
				if int(tick/60)%2 == 1 {
					flip = -1
				}
				moveX := int8(int(baseX) * flip)
				moveY := int8(int(baseY) * flip)
				inputs := []protocol.Input{{Tick: tick, MoveX: moveX, MoveY: moveY}}
				if prevTick > 0 && prevTick < tick {
					inputs = append([]protocol.Input{{Tick: prevTick, MoveX: moveX,
						MoveY: moveY, Buttons: prevButtons}}, inputs...)
				}
				if err := b.inputBatch(tick, inputs); err != nil {
					failed.Add(1)
					return
				}
				batches.Add(1)
				prevTick = tick
				time.Sleep(16 * time.Millisecond)
			}
		}(i, b)
	}
	// Announce readiness once for the script's ordering marker.
	fmt.Printf("E2E_BOTS_JOINED=%d addr=%s\n", botCount, addrStr)
	wg.Wait()

	// Summary for the script: every bot stayed whole (frames + integrity).
	minFrames := int(^uint(0) >> 1)
	var totalFrames int
	for _, b := range bots {
		b.mu.Lock()
		f := int(b.snapArrivals)
		viol := b.frameViolations
		b.mu.Unlock()
		if viol > 0 {
			t.Errorf("bot entity %d: %d set violations", selfID[b], viol)
		}
		if f < minFrames {
			minFrames = f
		}
		totalFrames += f
	}
	if failed.Load() > 0 {
		t.Errorf("failed input batches: %d", failed.Load())
	}
	if batches.Load() == 0 {
		t.Error("no input traffic during the hold")
	}
	fmt.Printf("E2E_BOTS_DONE frames_total=%d frames_min_per_bot=%d batches=%d failed=%d\n",
		totalFrames, minFrames, batches.Load(), failed.Load())
	t.Logf("watch bots: frames_total=%d min_per_bot=%d batches=%d failed=%d",
		totalFrames, minFrames, batches.Load(), failed.Load())
}
