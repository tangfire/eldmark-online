package main

// M6-1 multi-zone control plane: an in-memory registry of live Go Zone
// instances. Zones push status through the zone_heartbeat RPC (HMAC-signed,
// same shared key as join tickets); join_zone allocates from the registry and
// falls back to the static env configuration while it is empty (single-zone
// scripts keep working before the first heartbeat arrives).
//
// This is deliberately a slice: two local instances, no leases, no
// cross-process registry (see architecture/MULTI_ZONE_MIGRATION.md).

import (
	"errors"
	"fmt"
	"regexp"
	"sync"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

// zoneIDPattern accepts the slug shape the zones use (vado_gris_a…);
// anything else in join_zone's zone_id is an invalid argument.
var zoneIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_]{0,62}$`)

// zoneRecord is one zone instance as last reported by its heartbeat.
type zoneRecord struct {
	ZoneID     string    `json:"zone_id"`
	Host       string    `json:"host"`
	Port       int       `json:"port"`
	Protocol   uint8     `json:"protocol"`
	MaxPlayers int       `json:"max_players"`
	Sessions   int       `json:"sessions"`
	Tick       uint32    `json:"tick"`
	State      string    `json:"state"` // "live" | "draining"
	LastSeen   time.Time `json:"-"`
}

// status returns the registry-facing status: a record nobody has heard from
// in3× the heartbeat interval is lost and stops being allocatable.
func (r zoneRecord) status(now time.Time, ttl time.Duration) string {
	if now.Sub(r.LastSeen) > ttl {
		return "lost"
	}
	return r.State
}

// Allocation errors mapped to gRPC codes by mapZoneErr.
var (
	errZoneUnknown     = errors.New("unknown zone")
	errZoneUnavailable = errors.New("zone unavailable")
	errZoneFull        = errors.New("zone at capacity")
	errZoneBadArg      = errors.New("invalid zone argument")
)

const (
	// zoneHeartbeatLost is the staleness multiplier: three missed
	// heartbeats mark a zone lost (the original's3× rule, faster tick).
	zoneHeartbeatLost = 3
	// zoneHeartbeatDefaultS is the heartbeat interval the zones use unless
	// ZONE_HEARTBEAT_SECONDS says otherwise (both sides must agree with
	// the registry ttl derived from it).
	zoneHeartbeatDefaultS = 2
	// handoffSaveCap bounds the idempotency receipts kept per character.
	handoffSaveCap = 8
)

// zoneRegistry is safe for concurrent use (RPC goroutines + heartbeat).
type zoneRegistry struct {
	mu    sync.Mutex
	zones map[string]zoneRecord
	// now is injectable for tests.
	now func() time.Time
	// ttl is how long after the last heartbeat a record stays allocatable.
	ttl time.Duration
}

func newZoneRegistry(ttl time.Duration) *zoneRegistry {
	return &zoneRegistry{
		zones: make(map[string]zoneRecord),
		now:   time.Now,
		ttl:   ttl,
	}
}

// Upsert applies a heartbeat (register or refresh).
func (reg *zoneRegistry) Upsert(rec zoneRecord) {
	reg.mu.Lock()
	defer reg.mu.Unlock()
	rec.LastSeen = reg.now()
	reg.zones[rec.ZoneID] = rec
}

// List returns every known record with its computed status (sweeping
// stale entries to "lost" as it goes).
func (reg *zoneRegistry) List() []zoneRecord {
	reg.mu.Lock()
	defer reg.mu.Unlock()
	now := reg.now()
	out := make([]zoneRecord, 0, len(reg.zones))
	for _, rec := range reg.zones {
		rec.State = rec.status(now, reg.ttl)
		out = append(out, rec)
	}
	return out
}

// Allocate picks the target zone: an explicit request must exist, be live
// and have room; without one the least-loaded live non-full zone wins
// (ties break on zone id for determinism). errZoneUnavailable is returned
// when the registry has entries but none is usable — an empty registry is
// NOT an error here (the caller falls back to the static configuration).
func (reg *zoneRegistry) Allocate(explicit string) (zoneRecord, bool, error) {
	reg.mu.Lock()
	defer reg.mu.Unlock()
	now := reg.now()
	if len(reg.zones) == 0 {
		return zoneRecord{}, false, nil
	}
	if explicit != "" {
		rec, ok := reg.zones[explicit]
		if !ok {
			return zoneRecord{}, true, errZoneUnknown
		}
		if rec.status(now, reg.ttl) != "live" {
			return zoneRecord{}, true, errZoneUnavailable
		}
		if rec.MaxPlayers > 0 && rec.Sessions >= rec.MaxPlayers {
			return zoneRecord{}, true, errZoneFull
		}
		return rec, true, nil
	}
	best := zoneRecord{}
	found := false
	for _, rec := range reg.zones {
		if rec.status(now, reg.ttl) != "live" {
			continue
		}
		if rec.MaxPlayers > 0 && rec.Sessions >= rec.MaxPlayers {
			continue
		}
		if !found || rec.Sessions < best.Sessions ||
			(rec.Sessions == best.Sessions && rec.ZoneID < best.ZoneID) {
			best = rec
			found = true
		}
	}
	if !found {
		return zoneRecord{}, true, errZoneUnavailable
	}
	return best, true, nil
}

// heartbeatSigInput is the cross-repo canonical string (pinned by golden
// vectors in BOTH nakama-server and go-zone-server):
//
//	zone|zone_id|host|port|proto|max|sessions|tick|state|ts
func heartbeatSigInput(zoneID, host string, port, protocol, maxPlayers, sessions int, tick uint32, state string, ts int64) string {
	return fmt.Sprintf("zone|%s|%s|%d|%d|%d|%d|%d|%s|%d",
		zoneID, host, port, protocol, maxPlayers, sessions, tick, state, ts)
}

// mapZoneErr converts allocation/heartbeat errors to Nakama RPC codes.
func mapZoneErr(err error) error {
	switch err {
	case errZoneUnknown:
		return errZoneUnknownRPC
	case errZoneFull:
		return errZoneFullRPC
	case errZoneUnavailable:
		return errZoneUnavailableRPC
	case errZoneBadArg, ErrBadAmount, errHandoffBadSaveID:
		return errZoneBadArgRPC
	case errHandoffZoneConflict, errHandoffNoReceipt, ErrVersionConflict:
		// FAILED_PRECONDITION: well-formed request conflicting with recorded
		// state (receipt origin mismatch, legacy id without snapshot, or an
		// OCC retry budget exhausted) — the client may retry or re-save.
		return runtime.NewError(err.Error(), 9)
	case ErrForbiddenUser:
		return runtime.NewError(err.Error(), 7) // PERMISSION_DENIED
	case errCharacterNotFound:
		return runtime.NewError(err.Error(), 5) // NOT_FOUND
	case ErrRealmConflict, ErrNameConflict, ErrRealmUnset, ErrNameUnset:
		// FAILED_PRECONDITION: the stored identity and the request
		// disagree (or a legacy record is incomplete) — explicit, never
		// an overwrite and never an opaque internal error (M6-2A §1.3).
		return runtime.NewError(err.Error(), 9)
	case ErrRealmInvalid:
		return runtime.NewError(err.Error(), 3) // INVALID_ARGUMENT: closed realm
	default:
		return errInternalError
	}
}
