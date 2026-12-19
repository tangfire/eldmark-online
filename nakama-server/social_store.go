package main

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/heroiclabs/nakama-common/runtime"
)

// M6-2A.1 §2 — one write path for every social mutation. Nakama runs a
// batched StorageWrite in a SINGLE transaction (server/core_storage.go:
// StorageWriteObjects → ExecuteInTxPgx) with per-object version CAS, so
// pair + both friend indexes + the pinned block lists commit all-or-
// nothing: a capacity refusal, a version conflict or a mid-batch fault
// can never leave a one-way friend or a stale projection behind.
//
// OCC discipline: every attempt re-reads the ENTIRE key set (fixed,
// sorted order), simulates the transition and both projections in
// memory, verifies the caps and block state against that snapshot, then
// commits with the read versions ("*" = conditional create). A rejected
// version re-reads everything and recomputes — the last-slot race is
// serialized on the shared character index itself, and a stale pair read
// can no longer commit its own indexes (the pair's version lives in the
// same transaction — the old projection-drift window is structurally
// gone).
//
// Removal writes a tombstone pair record ({"rev":N}) instead of a
// delete, so one transaction can carry the whole change; readers treat a
// missing record and a tombstone identically (old data stays valid —
// §2 "兼容旧的缺失记录").

// socialWrite is one conditional write in a batch.
type socialWrite struct {
	Key     string
	Value   string
	Version string // read version for CAS, "*" for conditional create
}

// socialIO is the storage surface the social layer needs: characters and
// the charref/name indexes (for identity resolution) plus the social
// records themselves.
type socialIO interface {
	storageIO
	ReadSocial(ctx context.Context, key string) (value string, version string, found bool, err error)
	// ReadSocialBatch loads MANY keys in ONE round trip (M6-2B.1 §2.3:
	// a say with N recipients reads all block lists at once instead of
	// one storage call per account). Missing keys come back Found=false.
	ReadSocialBatch(ctx context.Context, keys []string) (map[string]socialRead, error)
	// WriteSocialBatch commits every write in ONE transaction: a version
	// rejection anywhere rolls the whole batch back.
	WriteSocialBatch(ctx context.Context, writes []socialWrite) error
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

// ReadSocialBatch maps many keys onto ONE StorageRead call.
func (s *nkStorage) ReadSocialBatch(ctx context.Context, keys []string) (map[string]socialRead, error) {
	if len(keys) == 0 {
		return map[string]socialRead{}, nil
	}
	reads := make([]*runtime.StorageRead, 0, len(keys))
	for _, k := range keys {
		reads = append(reads, &runtime.StorageRead{
			Collection: collectionCharacters,
			Key:        k,
		})
	}
	objects, err := s.nk.StorageRead(ctx, reads)
	if err != nil {
		return nil, err
	}
	out := make(map[string]socialRead, len(keys))
	for _, k := range keys {
		out[k] = socialRead{} // default: missing
	}
	for _, o := range objects {
		out[o.GetKey()] = socialRead{Raw: o.GetValue(), Found: true}
	}
	return out, nil
}

// WriteSocialBatch maps the batch onto Nakama's transactional write.
func (s *nkStorage) WriteSocialBatch(ctx context.Context, writes []socialWrite) error {
	if len(writes) == 0 {
		return nil
	}
	// Fixed order inside the transaction as well (deadlock avoidance if
	// the backend locks rows as it applies them).
	sorted := make([]socialWrite, len(writes))
	copy(sorted, writes)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Key < sorted[j].Key })
	objs := make([]*runtime.StorageWrite, 0, len(sorted))
	for _, w := range sorted {
		objs = append(objs, &runtime.StorageWrite{
			Collection:      collectionCharacters,
			Key:             w.Key,
			PermissionRead:  0,
			PermissionWrite: 0,
			Value:           w.Value,
			Version:         w.Version,
			UserID:          "", // system-owned
		})
	}
	_, err := s.nk.StorageWrite(ctx, objs)
	return err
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

// isVersionConflict reports the OCC miss. Nakama surfaces it as
// ErrStorageRejectedVersion ("... version check failed.") or the wrapped
// status ("Storage write rejected.") — both match; anything else is a
// real failure.
func isVersionConflict(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, runtime.ErrStorageRejectedVersion) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "version") || strings.Contains(msg, "storage write rejected")
}

// --- the commit primitive -------------------------------------------------------

// socialRead is one object's read state inside a snapshot.
type socialRead struct {
	Raw     string
	Version string
	Found   bool
}

// socialSnapshot holds every key a mutation touches, read as one set.
type socialSnapshot struct {
	Objects map[string]socialRead
}

func (s *socialSnapshot) get(key string) socialRead {
	return s.Objects[key]
}

// readSocialSet reads all keys (sorted by commitSocial) in order.
func readSocialSet(ctx context.Context, io socialIO, keys []string) (*socialSnapshot, error) {
	snap := &socialSnapshot{Objects: make(map[string]socialRead, len(keys))}
	for _, key := range keys {
		raw, version, found, err := io.ReadSocial(ctx, key)
		if err != nil {
			return nil, err
		}
		snap.Objects[key] = socialRead{Raw: raw, Version: version, Found: found}
	}
	return snap, nil
}

// commitSocial runs plan against a fresh snapshot of keys until the
// batch commit succeeds. plan returns nil writes when the transition is
// an idempotent no-op; domain errors (caps, blocks, limits) are never
// retried; a version rejection re-reads the WHOLE set and recomputes
// (§2: "遇版本冲突，重读整个集合并重新计算"). Internal retries never
// re-run the invitation gate — it lives in the caller, before this.
func commitSocial(ctx context.Context, io socialIO, keys []string,
	plan func(*socialSnapshot) ([]socialWrite, error)) error {
	sorted := make([]string, len(keys))
	copy(sorted, keys)
	sort.Strings(sorted)
	var lastErr error
	for attempt := 0; attempt < socialAttempts; attempt++ {
		snap, err := readSocialSet(ctx, io, sorted)
		if err != nil {
			return err
		}
		writes, err := plan(snap)
		if err != nil {
			return err // domain errors are never retried
		}
		if len(writes) == 0 {
			return nil // idempotent no-op
		}
		if err := io.WriteSocialBatch(ctx, writes); err != nil {
			if isVersionConflict(err) {
				lastErr = ErrVersionConflict
				continue // re-read everything, recompute
			}
			return err
		}
		return nil // one transaction = the transition is committed
	}
	if lastErr == nil {
		lastErr = ErrVersionConflict
	}
	return lastErr
}

// pairChangeSpec describes one pair mutation: the transition, the
// post-simulation verification (caps + blocks) and the block lists that
// are pinned into the transaction.
type pairChangeSpec struct {
	refA, refB string
	sumA, sumB friendEntry
	// transition mutates the pair record; del requests the tombstone.
	transition func(*pairRecord) (del bool, changed bool, err error)
	// verify checks the PRE (read) and POST (simulated) indexes plus the
	// pinned block lists. Returning an error aborts without writing.
	verify func(preA, postA, preB, postB *friendIndex, blocks map[string]*blockIndex) error
	// blockUIDs are pinned (and verified) inside the same transaction so
	// a concurrent block can never slip between the check and the commit.
	blockUIDs []string
}

func (spec pairChangeSpec) keys() []string {
	keys := []string{
		pairKey(spec.refA, spec.refB),
		friendIndexKey(spec.refA),
		friendIndexKey(spec.refB),
	}
	for _, uid := range spec.blockUIDs {
		keys = append(keys, blockIndexKey(uid))
	}
	return keys
}

// commitPairChange runs one pair transition through commitSocial.
func commitPairChange(ctx context.Context, io socialIO, spec pairChangeSpec) error {
	return commitSocial(ctx, io, spec.keys(), func(snap *socialSnapshot) ([]socialWrite, error) {
		pairRead := snap.get(pairKey(spec.refA, spec.refB))
		rec := &pairRecord{}
		if pairRead.Found {
			if err := json.Unmarshal([]byte(pairRead.Raw), rec); err != nil {
				return nil, errUnmarshal
			}
		}
		del, changed, err := spec.transition(rec)
		if err != nil || !changed {
			return nil, err // idempotent no-op → no writes at all
		}

		// Simulate both projections on deep copies (projectPair mutates
		// the slices in place).
		preA, err := parseFriendIndex(snap.get(friendIndexKey(spec.refA)))
		if err != nil {
			return nil, err
		}
		preB, err := parseFriendIndex(snap.get(friendIndexKey(spec.refB)))
		if err != nil {
			return nil, err
		}
		postA, postB := preA.clone(), preB.clone()
		// The projection must see the POST-transition relation: applyRemove
		// does not mutate the record (it requests a tombstone), so project
		// an EMPTY relation when deleting — otherwise the accepted state
		// re-adds the very friend being removed (M6-2A.1 debug: pair was
		// tombstoned while the index kept the entry).
		projRec := rec
		if del {
			projRec = &pairRecord{}
		}
		if _, err := postA.projectPair(projRec, spec.sumA, spec.sumB); err != nil {
			return nil, err
		}
		if _, err := postB.projectPair(projRec, spec.sumB, spec.sumA); err != nil {
			return nil, err
		}

		// Pinned block lists (read state) — checked BEFORE anything is
		// written; a concurrent block that commits first causes a version
		// rejection below → retry re-reads and the check refuses (§2
		// ordering: block success forbids new accepts).
		blocks := map[string]*blockIndex{}
		for _, uid := range spec.blockUIDs {
			idx, err := parseBlockIndex(snap.get(blockIndexKey(uid)))
			if err != nil {
				return nil, err
			}
			blocks[uid] = idx
		}
		if spec.verify != nil {
			if err := spec.verify(preA, postA, preB, postB, blocks); err != nil {
				return nil, err
			}
		}

		pairValue, err := pairWriteValue(rec, del)
		if err != nil {
			return nil, err
		}
		writes := []socialWrite{{Key: pairKey(spec.refA, spec.refB),
			Value: pairValue, Version: writeVersion(pairRead)}}
		if !friendIndexEqual(*preA, *postA) {
			out, err := jsonBytes(postA)
			if err != nil {
				return nil, err
			}
			writes = append(writes, socialWrite{Key: friendIndexKey(spec.refA),
				Value: out, Version: writeVersion(snap.get(friendIndexKey(spec.refA)))})
		}
		if !friendIndexEqual(*preB, *postB) {
			out, err := jsonBytes(postB)
			if err != nil {
				return nil, err
			}
			writes = append(writes, socialWrite{Key: friendIndexKey(spec.refB),
				Value: out, Version: writeVersion(snap.get(friendIndexKey(spec.refB)))})
		}
		// Pin the block lists: CAS on the read version (or create the
		// empty record with "*" so a racing block's create is rejected
		// and retried against our commit).
		for _, uid := range spec.blockUIDs {
			key := blockIndexKey(uid)
			read := snap.get(key)
			value := read.Raw
			if !read.Found {
				value = "{}"
			}
			writes = append(writes, socialWrite{Key: key, Value: value,
				Version: writeVersion(read)})
		}
		return writes, nil
	})
}

// pairWriteValue marshals the pair, or the tombstone for a removed
// relation (rev bumps so the record keeps a monotone revision).
func pairWriteValue(rec *pairRecord, del bool) (string, error) {
	if del {
		return jsonBytes(&pairRecord{Rev: rec.Rev + 1})
	}
	return jsonBytes(rec)
}

// writeVersion maps a read to the batch's version argument: the read
// version for CAS, "*" for a conditional create.
func writeVersion(read socialRead) string {
	if read.Found {
		return read.Version
	}
	return "*"
}

func parseFriendIndex(read socialRead) (*friendIndex, error) {
	idx := &friendIndex{}
	if read.Found {
		if err := json.Unmarshal([]byte(read.Raw), idx); err != nil {
			return nil, errUnmarshal
		}
	}
	return idx, nil
}

func parseBlockIndex(read socialRead) (*blockIndex, error) {
	idx := &blockIndex{}
	if read.Found {
		if err := json.Unmarshal([]byte(read.Raw), idx); err != nil {
			return nil, errUnmarshal
		}
	}
	return idx, nil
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

// blocksContain reads ONE account's block list (directional check).
func blocksContain(ctx context.Context, io socialIO, ownerUID, otherUID string) (bool, error) {
	idx, err := readBlocks(ctx, io, ownerUID)
	if err != nil {
		return false, err
	}
	return idx.has(otherUID), nil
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

// readBlocksBatch loads EVERY account account's list in ONE storage call
// (M6-2B.1 §2.3: a say with N recipients used to cost N+1 reads).
// Missing accounts come back as empty indexes — same semantics as
// readBlocks, so a committed block still applies to THIS message.
func readBlocksBatch(ctx context.Context, io socialIO, uids []string) (map[string]*blockIndex, error) {
	out := make(map[string]*blockIndex, len(uids))
	if len(uids) == 0 {
		return out, nil
	}
	keys := make([]string, 0, len(uids))
	for _, uid := range uids {
		keys = append(keys, blockIndexKey(uid))
	}
	reads, err := io.ReadSocialBatch(ctx, keys)
	if err != nil {
		return nil, err
	}
	for _, uid := range uids {
		idx := &blockIndex{}
		if r, ok := reads[blockIndexKey(uid)]; ok && r.Found {
			if err := json.Unmarshal([]byte(r.Raw), idx); err != nil {
				return nil, errUnmarshal
			}
		}
		out[uid] = idx
	}
	return out, nil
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
