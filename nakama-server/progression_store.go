package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/heroiclabs/nakama-common/runtime"
)

// Character storage: ONE Nakama object per character (collection "eldmark",
// key "progress:<character_id>", owner = the user, client write denied).
// Every mutation is a read-modify-write behind an OCC version check with a
// bounded conflict-retry loop — the slice's stand-in for the original's
// (lease_id, seq) save envelope (PROGRESSION_MIGRATION.md).

const (
	collectionCharacters = "eldmark"
	charKeyPrefix        = "progress:"
	// occAttempts bounds the conflict-retry loop (concurrent settles, claims
	// and profile reads resolve within a couple of rounds in practice).
	occAttempts = 6
	// settledCap bounds the in-state grant idempotency list (oldest dropped).
	settledCap = 128
)

// storageIO is the NakamaModule surface the store needs; the unit tests
// inject a fake to script conflicts and concurrency.
type storageIO interface {
	ReadCharacter(ctx context.Context, userID, characterID string) (value string, version string, found bool, err error)
	// WriteCharacter must pass version through unchanged: "" creates
	// (unconditional), non-empty writes are compare-and-swap.
	WriteCharacter(ctx context.Context, userID, characterID, value, version string) error
	// WriteRefIndex upserts the global charref:<ref> → {user, character}
	// index (M6-2A §2.2: written BEFORE the character commit so a committed
	// ref always resolves; orphaned entries fail the resolve round trip).
	WriteRefIndex(ctx context.Context, ref, value string) error
	// ReadRefIndex resolves charref:<ref> ("" when absent).
	ReadRefIndex(ctx context.Context, ref string) (string, bool, error)
	// WriteNameIndex upserts charname:<lower> → ref (M6-2A §6 find-by-name;
	// written at name fill, before the character commit, same orphan rules).
	WriteNameIndex(ctx context.Context, lowerName, ref string) error
	// ReadNameIndex resolves a normalized name to a ref ("" when absent).
	ReadNameIndex(ctx context.Context, lowerName string) (string, bool, error)
}

// refIndexKey is the storage key of the global character reference index.
const refIndexKeyPrefix = "charref:"

// refIndexValue is what the index stores: the legacy, user-scoped key.
func refIndexValue(userID, characterID string) string {
	return `{"user_id":"` + userID + `","character_id":"` + characterID + `"}`
}

// nkStorage is the production backend over Nakama Storage.
type nkStorage struct {
	nk runtime.NakamaModule
}

func characterKey(characterID string) string { return charKeyPrefix + characterID }

func (s *nkStorage) ReadCharacter(ctx context.Context, userID, characterID string) (string, string, bool, error) {
	objects, err := s.nk.StorageRead(ctx, []*runtime.StorageRead{{
		Collection: collectionCharacters,
		Key:        characterKey(characterID),
		UserID:     userID, // owner filter: another user's object never reads
	}})
	if err != nil {
		return "", "", false, err
	}
	if len(objects) == 0 {
		return "", "", false, nil
	}
	return objects[0].GetValue(), objects[0].GetVersion(), true, nil
}

func (s *nkStorage) WriteCharacter(ctx context.Context, userID, characterID, value, version string) error {
	_, err := s.nk.StorageWrite(ctx, []*runtime.StorageWrite{{
		Collection:      collectionCharacters,
		Key:             characterKey(characterID),
		PermissionRead:  1, // owner read
		PermissionWrite: 0, // no client write, ever
		Value:           value,
		Version:         version,
		UserID:          userID,
	}})
	return err
}

// WriteRefIndex upserts the server-owned charref:<ref> index (M6-2A §2.2).
func (s *nkStorage) WriteRefIndex(ctx context.Context, ref, value string) error {
	_, err := s.nk.StorageWrite(ctx, []*runtime.StorageWrite{{
		Collection:      collectionCharacters,
		Key:             refIndexKeyPrefix + ref,
		PermissionRead:  0, // server-owned: never client-readable
		PermissionWrite: 0,
		Value:           value,
		UserID:          "", // system owner
	}})
	return err
}

// ReadRefIndex resolves charref:<ref> back to {user_id, character_id}.
func (s *nkStorage) ReadRefIndex(ctx context.Context, ref string) (string, bool, error) {
	objects, err := s.nk.StorageRead(ctx, []*runtime.StorageRead{{
		Collection: collectionCharacters,
		Key:        refIndexKeyPrefix + ref,
	}})
	if err != nil {
		return "", false, err
	}
	if len(objects) == 0 {
		return "", false, nil
	}
	return objects[0].GetValue(), true, nil
}

// isVersionConflict reports the OCC miss (Nakama phrases it around
// "version"); anything else is a real failure.
func isVersionConflict(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "version")
}

// NotFound reports a missing character when create is not allowed.
var errCharacterNotFound = fmt.Errorf("character not found")

// mutateCharacter runs fn over the character inside the OCC loop. With
// create=true a missing profile is created from the default (first read);
// with create=false a missing profile is a hard error (settles and claims
// only touch characters that already exist — the client reads the profile
// before entering the zone).
func mutateCharacter(ctx context.Context, io storageIO, userID, characterID string,
	create bool, fn func(*CharacterState) error) (*CharacterState, error) {
	if userID == "" || characterID == "" {
		return nil, errNoUserIdFound
	}
	var lastErr error
	for attempt := 0; attempt < occAttempts; attempt++ {
		value, version, found, err := io.ReadCharacter(ctx, userID, characterID)
		if err != nil {
			return nil, err
		}
		var st *CharacterState
		if found {
			st = &CharacterState{}
			if err := json.Unmarshal([]byte(value), st); err != nil {
				return nil, errUnmarshal
			}
			if err := st.CheckLoaded(userID); err != nil {
				return nil, err
			}
		} else {
			if !create {
				return nil, errCharacterNotFound
			}
			st = NewCharacterState(userID, characterID, "", 0)
		}
		prevRef := st.CharRef
		prevName := st.Name
		if err := fn(st); err != nil {
			return nil, err // domain errors are never retried
		}
		// Global character reference (M6-2A §2.2): bound once per character,
		// idempotent under OCC (the loser re-reads the winner's committed
		// ref and keeps it). The index is written BEFORE the character so a
		// committed ref always resolves; an orphan index entry fails the
		// resolve round trip and is inert.
		if err := bindCharRef(st); err != nil {
			return nil, err
		}
		if prevRef == "" && st.CharRef != "" {
			if err := io.WriteRefIndex(ctx, st.CharRef,
				refIndexValue(userID, characterID)); err != nil {
				return nil, err
			}
		}
		// Find-by-name index (M6-2A §6): bound once when the name first
		// lands, before the character commit — same orphan rules as the
		// charref index (a failed write aborts the commit and retries).
		if prevName == "" && st.Name != "" {
			if err := io.WriteNameIndex(ctx, lowerName(st.Name), st.CharRef); err != nil {
				return nil, err
			}
		}
		st.Normalize()
		body, err := json.Marshal(st)
		if err != nil {
			return nil, errMarshal
		}
		writeErr := io.WriteCharacter(ctx, userID, characterID, string(body), version)
		if writeErr == nil {
			return st, nil
		}
		if !isVersionConflict(writeErr) {
			return nil, writeErr
		}
		lastErr = ErrVersionConflict
		// Conflict: another writer won; re-read and re-apply fn (the
		// caller's mutation must be idempotent — settle/claim check their
		// keys inside fn, equip re-checks the container).
	}
	return nil, lastErr
}

// readCharacter loads without mutating (profile reads), still via the same
// ownership filter; create=true materializes the default profile.
func readCharacter(ctx context.Context, io storageIO, userID, characterID string,
	create bool) (*CharacterState, error) {
	return mutateCharacter(ctx, io, userID, characterID, create, func(*CharacterState) error { return nil })
}

// appendSettled records a grant id in the bounded in-state idempotency
// list; returns false when the grant was already applied (duplicate).
func appendSettled(st *CharacterState, grantID string) bool {
	for _, k := range st.SettledGrants {
		if k == grantID {
			return false
		}
	}
	st.SettledGrants = append(st.SettledGrants, grantID)
	if len(st.SettledGrants) > settledCap {
		st.SettledGrants = st.SettledGrants[len(st.SettledGrants)-settledCap:]
	}
	return true
}

// peekCharacter loads the character WITHOUT writing — the join_zone fast
// path reads a complete identity without touching the record (M6-2A §1.3:
// "后续 join_zone 只读取该角色身份"). Unlike readCharacter (which runs the
// mutate path and re-stamps), this never writes. found=false when absent.
func peekCharacter(ctx context.Context, io storageIO, userID, characterID string) (*CharacterState, bool, error) {
	value, _, found, err := io.ReadCharacter(ctx, userID, characterID)
	if err != nil || !found {
		return nil, found, err
	}
	st := &CharacterState{}
	if err := json.Unmarshal([]byte(value), st); err != nil {
		return nil, false, errUnmarshal
	}
	if err := st.CheckLoaded(userID); err != nil {
		return nil, false, err
	}
	return st, true, nil
}

// identityComplete reports whether the stored identity needs no further
// write: name, an open realm and a bound global reference are all present.
func identityComplete(st *CharacterState) bool {
	return st.Name != "" && OpenRealms[st.Realm] && st.CharRef != ""
}

// ResolveCharRef maps a global character reference back to its legacy
// (user_id, character_id) key and validates the round trip: an index entry
// whose character no longer carries the ref (orphan from an interrupted
// bind) resolves to not-found instead of a wrong character (M6-2A §2.2).
func ResolveCharRef(ctx context.Context, io storageIO, ref string) (string, string, bool, error) {
	if ref == "" {
		return "", "", false, nil
	}
	raw, ok, err := io.ReadRefIndex(ctx, ref)
	if err != nil || !ok {
		return "", "", false, err
	}
	var idx struct {
		UserID      string `json:"user_id"`
		CharacterID string `json:"character_id"`
	}
	if err := json.Unmarshal([]byte(raw), &idx); err != nil {
		return "", "", false, errUnmarshal
	}
	if idx.UserID == "" || idx.CharacterID == "" {
		return "", "", false, nil
	}
	st, found, err := peekCharacter(ctx, io, idx.UserID, idx.CharacterID)
	if err != nil || !found || st.CharRef != ref {
		return "", "", false, err // orphan or mismatched index: not found
	}
	return idx.UserID, idx.CharacterID, true, nil
}
