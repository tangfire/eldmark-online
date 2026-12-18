package main

import (
	"context"
	"encoding/json"

	"github.com/heroiclabs/nakama-common/runtime"
)

// M6-2A §6 storage: all social records live in the SAME "eldmark"
// collection as characters (keys prefixed `social:`), system-owned and
// client-invisible. The pair record is truth; the per-ref friend indexes
// and the account block list are read models maintained beside it.
//
// Writes follow read-modify-write CAS (mutateSocial): the version from
// the read when the record exists, "*" (Nakama's if-not-exists sentinel)
// when it does not — so a concurrent create is REJECTED and retried,
// never silently overwritten (which would lose a racing request).

// socialIO is the storage surface the social layer needs: characters and
// the charref/name indexes (for identity resolution) plus the social
// records themselves.
type socialIO interface {
	storageIO
	ReadSocial(ctx context.Context, key string) (value string, version string, found bool, err error)
	// WriteSocial passes version through: "*" is a conditional create
	// (fails when the record exists), a non-empty version is a
	// compare-and-swap update, "" is last-write-wins (unused here).
	WriteSocial(ctx context.Context, key, value, version string) error
	// DeleteSocial with version "" deletes unconditionally; non-empty is
	// a compare-and-swap delete.
	DeleteSocial(ctx context.Context, key, version string) error
}

// ReadSocial loads one social record (owner-less system object).
func (s *nkStorage) ReadSocial(ctx context.Context, key string) (string, string, bool, error) {
	objects, err := s.nk.StorageRead(ctx, []*runtime.StorageRead{{
		Collection: collectionCharacters,
		Key:        key,
	}})
	if err != nil {
		return "", "", false, err
	}
	if len(objects) == 0 {
		return "", "", false, nil
	}
	return objects[0].GetValue(), objects[0].GetVersion(), true, nil
}

func (s *nkStorage) WriteSocial(ctx context.Context, key, value, version string) error {
	_, err := s.nk.StorageWrite(ctx, []*runtime.StorageWrite{{
		Collection:      collectionCharacters,
		Key:             key,
		PermissionRead:  0,
		PermissionWrite: 0,
		Value:           value,
		Version:         version,
		UserID:          "", // system-owned
	}})
	return err
}

func (s *nkStorage) DeleteSocial(ctx context.Context, key, version string) error {
	return s.nk.StorageDelete(ctx, []*runtime.StorageDelete{{
		Collection: collectionCharacters,
		Key:        key,
		Version:    version,
		UserID:     "",
	}})
}

// nameIndexRecord is what the charname index stores. Nakama REQUIRES
// every storage value to be a JSON-encoded object (core_storage.go:
// valid JSON whose first byte is '{') — a bare ref string is rejected —
// so the index wraps the ref (the unit fakes validate the same rule).
type nameIndexRecord struct {
	Ref string `json:"ref"`
}

// WriteNameIndex upserts the global charname:<lower> → ref find index.
// Last writer wins on same-name collisions (SOC-13 not migrated: names
// are not globally registered-unique — SOCIAL_MIGRATION.md §7).
func (s *nkStorage) WriteNameIndex(ctx context.Context, lowerName, ref string) error {
	value, err := json.Marshal(nameIndexRecord{Ref: ref})
	if err != nil {
		return errMarshal
	}
	_, err = s.nk.StorageWrite(ctx, []*runtime.StorageWrite{{
		Collection:      collectionCharacters,
		Key:             "charname:" + lowerName,
		PermissionRead:  0,
		PermissionWrite: 0,
		Value:           string(value),
		UserID:          "",
	}})
	return err
}

// ReadNameIndex resolves a normalized display name to a charref ("" when
// absent).
func (s *nkStorage) ReadNameIndex(ctx context.Context, lowerName string) (string, bool, error) {
	objects, err := s.nk.StorageRead(ctx, []*runtime.StorageRead{{
		Collection: collectionCharacters,
		Key:        "charname:" + lowerName,
	}})
	if err != nil {
		return "", false, err
	}
	if len(objects) == 0 {
		return "", false, nil
	}
	var rec nameIndexRecord
	if err := json.Unmarshal([]byte(objects[0].GetValue()), &rec); err != nil {
		return "", false, errUnmarshal
	}
	return rec.Ref, true, nil
}

// mutateSocial runs one read-modify-write loop over a social record. apply
// receives the raw JSON ("" when absent) and returns the new value,
// whether the record must be deleted, whether anything changed, and a
// domain error. changed=false ends successfully (the state already
// satisfies the intent). Writes are atomic compare-and-swap: the version
// from the read when the record exists, "*" (Nakama's if-not-exists
// sentinel — a concurrent create is rejected, not overwritten) when it
// does not. A rejected write retries with a fresh read; socialAttempts
// bounds the loop.
func mutateSocial(ctx context.Context, io socialIO, key string,
	apply func(raw string, found bool) (out string, del bool, changed bool, err error)) error {
	var lastErr error
	for attempt := 0; attempt < socialAttempts; attempt++ {
		raw, version, found, err := io.ReadSocial(ctx, key)
		if err != nil {
			return err
		}
		out, del, changed, err := apply(raw, found)
		if err != nil {
			return err // domain errors are never retried
		}
		if !changed {
			return nil
		}
		if del {
			if !found {
				return nil // already gone
			}
			if err := io.DeleteSocial(ctx, key, version); err != nil {
				if isVersionConflict(err) {
					lastErr = ErrVersionConflict
					continue
				}
				return err
			}
			return nil
		}
		wv := version
		if !found {
			wv = "*" // conditional create: a racer's create is rejected
		}
		if err := io.WriteSocial(ctx, key, out, wv); err != nil {
			if isVersionConflict(err) {
				lastErr = ErrVersionConflict
				continue
			}
			return err
		}
		return nil // CAS success = the transition is committed
	}
	return lastErr
}

// mutatePair applies a state transition to the canonical pair record of
// (refA, refB) and then re-projects BOTH character indexes from the
// committed (or racing) state, healing any lost projection.
func mutatePair(ctx context.Context, io socialIO, refA, refB string,
	transition func(*pairRecord) (del bool, changed bool, err error),
	sumA, sumB friendEntry) error {
	key := pairKey(refA, refB)
	err := mutateSocial(ctx, io, key, func(raw string, found bool) (string, bool, bool, error) {
		rec := &pairRecord{}
		if found {
			if err := json.Unmarshal([]byte(raw), rec); err != nil {
				return "", false, false, errUnmarshal
			}
		}
		del, changed, err := transition(rec)
		if err != nil || !changed {
			return "", del, changed, err
		}
		if del {
			return "", true, true, nil
		}
		out, mErr := jsonBytes(rec)
		return out, false, true, mErr
	})
	if err != nil {
		return err
	}
	return projectPairIndexes(ctx, io, refA, refB, sumA, sumB)
}

// projectPairIndexes recomputes both characters' entries for this pair
// from the pair record, then VERIFIES the record did not change across
// the projection window. Without the verify a racing transition loses:
// the live matrix showed pair=accepted with the indexes still holding
// the loser's pending projection (both writers computed from their own
// read and the stale one landed last). On drift the whole projection
// re-runs against the fresh record; the states converge (accepted and
// delete are absorbing) so the bounded loop settles.
func projectPairIndexes(ctx context.Context, io socialIO, refA, refB string, sumA, sumB friendEntry) error {
	key := pairKey(refA, refB)
	var lastErr error
	for attempt := 0; attempt < socialAttempts; attempt++ {
		raw, _, found, err := io.ReadSocial(ctx, key)
		if err != nil {
			return err
		}
		rec := &pairRecord{}
		if found {
			if err := json.Unmarshal([]byte(raw), rec); err != nil {
				return errUnmarshal
			}
		}
		for _, side := range []struct{ me, other friendEntry }{
			{sumA, sumB}, {sumB, sumA},
		} {
			side := side
			idxKey := friendIndexKey(side.me.Ref)
			if err := mutateSocial(ctx, io, idxKey, func(raw string, found bool) (string, bool, bool, error) {
				idx := &friendIndex{}
				if found {
					if err := json.Unmarshal([]byte(raw), idx); err != nil {
						return "", false, false, errUnmarshal
					}
				}
				changed, err := idx.projectPair(rec, side.me, side.other)
				if err != nil || !changed {
					return "", false, changed, err
				}
				out, mErr := jsonBytes(idx)
				return out, false, true, mErr
			}); err != nil {
				return err
			}
		}
		// Stability check: same record state as the read we projected
		// from? Rev only ever advances on a real transition (mutateSocial
		// never rewrites an unchanged record), so equal found+state means
		// no racer slipped in between.
		raw2, _, found2, err := io.ReadSocial(ctx, key)
		if err != nil {
			return err
		}
		if found2 == found && (found && string(raw2) == string(raw) || !found) {
			return nil
		}
		lastErr = ErrVersionConflict
	}
	return lastErr
}

// --- identity resolution ------------------------------------------------------

// resolveOwnRef validates that a payload charref belongs to the SESSION
// user and loads the acting character (name + realm for checks and
// projections). Ownership never comes from the payload alone.
func resolveOwnRef(ctx context.Context, io socialIO, sessionUID, ref string) (*CharacterState, error) {
	if ref == "" {
		return nil, errSocialNoIdentity
	}
	uid, cid, ok, err := ResolveCharRef(ctx, io, ref)
	if err != nil {
		return nil, err
	}
	if !ok || uid != sessionUID {
		return nil, ErrForbiddenUser
	}
	st, found, err := peekCharacter(ctx, io, uid, cid)
	if err != nil {
		return nil, err
	}
	if !found || st.CharRef != ref {
		return nil, errSocialNoIdentity
	}
	return st, nil
}

// resolveTargetRef loads ANOTHER character for a social action. The
// caller must have already applied the direction-specific block rules —
// this function leaks nothing on its own.
func resolveTargetRef(ctx context.Context, io socialIO, ref string) (string, *CharacterState, error) {
	uid, cid, ok, err := ResolveCharRef(ctx, io, ref)
	if err != nil || !ok {
		return "", nil, errSocialNotFound
	}
	st, found, err := peekCharacter(ctx, io, uid, cid)
	if err != nil {
		return "", nil, err
	}
	if !found || st.CharRef != ref {
		return "", nil, errSocialNotFound
	}
	return uid, st, nil
}

// sameRealm reports whether two characters share a realm, resolving both
// refs server-side (M6-2B whisper/party permissions reuse this; an
// unresolvable ref is NOT same-realm). Cross-realm pairs are exactly what
// the original kept apart (social.md §1/4).
func sameRealm(ctx context.Context, io socialIO, refA, refB string) (bool, error) {
	if refA == "" || refB == "" {
		return false, nil
	}
	_, stA, err := resolveTargetRef(ctx, io, refA)
	if err != nil {
		return false, nil // unknown character: never same-realm
	}
	_, stB, err := resolveTargetRef(ctx, io, refB)
	if err != nil {
		return false, nil
	}
	return stA.Realm == stB.Realm && stA.Realm != 0, nil
}

// isBlocked reports whether EITHER account has blocked the other
// (platform.md §9.3: ignore is account-dimension and silent, so both
// directions stop invitations).
func isBlocked(ctx context.Context, io socialIO, uidA, uidB string) (bool, error) {
	if uidA == uidB {
		return false, nil
	}
	for _, pair := range [][2]string{{uidA, uidB}, {uidB, uidA}} {
		raw, _, found, err := io.ReadSocial(ctx, blockIndexKey(pair[0]))
		if err != nil {
			return false, err
		}
		if !found {
			continue
		}
		idx := &blockIndex{}
		if err := json.Unmarshal([]byte(raw), idx); err != nil {
			return false, errUnmarshal
		}
		if idx.has(pair[1]) {
			return true, nil
		}
	}
	return false, nil
}

// readBlocks loads an account's block list (missing = empty).
func readBlocks(ctx context.Context, io socialIO, uid string) (*blockIndex, error) {
	raw, _, found, err := io.ReadSocial(ctx, blockIndexKey(uid))
	if err != nil {
		return nil, err
	}
	idx := &blockIndex{}
	if found {
		if err := json.Unmarshal([]byte(raw), idx); err != nil {
			return nil, errUnmarshal
		}
	}
	return idx, nil
}

// readFriendIndex loads a character's friend index (missing = empty).
func readFriendIndex(ctx context.Context, io socialIO, ref string) (*friendIndex, error) {
	raw, _, found, err := io.ReadSocial(ctx, friendIndexKey(ref))
	if err != nil {
		return nil, err
	}
	idx := &friendIndex{}
	if found {
		if err := json.Unmarshal([]byte(raw), idx); err != nil {
			return nil, errUnmarshal
		}
	}
	return idx, nil
}
