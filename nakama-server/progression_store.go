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
		if err := fn(st); err != nil {
			return nil, err // domain errors are never retried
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
