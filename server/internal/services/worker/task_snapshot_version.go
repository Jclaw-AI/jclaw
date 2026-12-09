package worker

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/hotcache"
	"strconv"
	"time"
)

var taskSnapshotFullRebuildMaxAge = hotcache.EnvDuration("JCLAW_WORKER_TASK_SNAPSHOT_FULL_REBUILD_MS", 30*time.Minute)

const taskSnapshotHashMask = uint64(1)<<48 - 1

type taskSnapshotFingerprint struct {
	count int64
	sum   uint64
}

type taskSnapshotRowMeta struct {
	id      string
	hash    uint64
	created time.Time
	updated time.Time
}

type taskSnapshotState struct {
	data    []map[string]any
	meta    []taskSnapshotRowMeta
	gen     uint64
	checked time.Time
	built   time.Time
	fp      taskSnapshotFingerprint
	usersFP string
	recurFP string
	day     string

	seq uint64

	fullBuilds, deltaMerges, reuses uint64
}

func taskSnapshotRowHash(id string, updated time.Time) uint64 {
	sum := md5.Sum([]byte(id + "@" + strconv.FormatInt(updated.UnixMicro(), 10)))
	v, _ := strconv.ParseUint(hex.EncodeToString(sum[:6]), 16, 64)
	return v
}

func taskSnapshotMetaOf(rec TaskRecord) taskSnapshotRowMeta {
	return taskSnapshotRowMeta{id: rec.ID, hash: taskSnapshotRowHash(rec.ID, rec.UpdatedAt), created: rec.CreatedAt, updated: rec.UpdatedAt}
}

func taskSnapshotFingerprintOf(meta []taskSnapshotRowMeta) taskSnapshotFingerprint {
	fp := taskSnapshotFingerprint{count: int64(len(meta))}
	for _, m := range meta {
		fp.sum = (fp.sum + m.hash) & taskSnapshotHashMask
	}
	return fp
}

func (s *Service) taskSnapshotVersion(ctx context.Context) (taskSnapshotFingerprint, string, error) {
	var fp taskSnapshotFingerprint
	var sum int64
	var usersFP string
	err := s.db.QueryRowContext(ctx, `
/* task_snapshot_version */
SELECT
  (SELECT count(*) FROM tasks),
  (SELECT COALESCE(sum(('x' || substr(md5(btrim(COALESCE(t.legacy_id, '')) || '@' ||
          (extract(epoch FROM t.updated_at) * 1000000)::bigint::text), 1, 12))::bit(48)::bigint), 0) % 281474976710656
     FROM tasks t)::bigint,
  (SELECT COALESCE(md5(string_agg(u.id::text || ':' || COALESCE(u.username, ''), ',' ORDER BY u.id)), '') FROM users u)`).Scan(&fp.count, &sum, &usersFP)
	if err != nil {
		return taskSnapshotFingerprint{}, "", err
	}
	fp.sum = uint64(sum) & taskSnapshotHashMask
	return fp, usersFP, nil
}

func (s *Service) legacyTaskSnapshotVersioned(gen uint64) ([]map[string]any, uint64, error) {
	now := time.Now()
	st := &s.snap
	if st.data != nil && st.gen == gen && now.Sub(st.checked) < legacySnapshotTTL && !now.Before(st.checked) {
		return st.data, st.seq, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	day := workerLocalToday(now)
	version, usersFP, verr := s.taskSnapshotVersion(ctx)
	recurFP := recurringIndexFingerprint()
	if verr == nil && st.data != nil && st.usersFP == usersFP && st.recurFP == recurFP && st.day == day &&
		now.Sub(st.built) < taskSnapshotFullRebuildMaxAge && !now.Before(st.built) {
		if st.fp == version {
			st.gen, st.checked = gen, now
			st.reuses++
			return st.data, st.seq, nil
		}
		if s.mergeTaskSnapshotDelta(ctx, version) {
			st.gen, st.checked = gen, now
			st.deltaMerges++
			st.seq++
			return st.data, st.seq, nil
		}
	}
	result, err := s.queryTasksReported(ctx, "legacy-task-snapshot", TaskQuery{})
	if err != nil {
		return nil, 0, err
	}
	data := make([]map[string]any, 0, len(result.Records))
	meta := make([]taskSnapshotRowMeta, 0, len(result.Records))
	for _, rec := range result.Records {
		data = append(data, taskRecordAsLegacy(rec))
		meta = append(meta, taskSnapshotMetaOf(rec))
	}
	next := taskSnapshotState{
		data: data, meta: meta, gen: gen, checked: now, built: now,
		fp: taskSnapshotFingerprintOf(meta), day: day, recurFP: recurFP,
		seq:        st.seq + 1,
		fullBuilds: st.fullBuilds + 1, deltaMerges: st.deltaMerges, reuses: st.reuses,
	}
	if verr == nil && !result.Truncated {
		next.usersFP = usersFP
	} else {

		next.usersFP = "\x00invalid"
	}
	*st = next
	return st.data, st.seq, nil
}

func (s *Service) mergeTaskSnapshotDelta(ctx context.Context, version taskSnapshotFingerprint) bool {
	st := &s.snap
	var maxUpdated time.Time
	for _, m := range st.meta {
		if m.updated.After(maxUpdated) {
			maxUpdated = m.updated
		}
	}
	if maxUpdated.IsZero() {
		return false
	}

	limit := len(st.meta)/2 + 1
	result, err := queryTasks(ctx, s.tasks, TaskQuery{UpdatedFrom: maxUpdated, Limit: limit})
	if err != nil || result.Truncated {
		return false
	}
	pos := make(map[string]int, len(st.meta))
	created := make(map[int64]struct{}, len(st.meta))
	for i, m := range st.meta {
		pos[m.id] = i
		created[m.created.UnixMicro()] = struct{}{}
	}
	fp := st.fp
	replaced := map[int]TaskRecord{}
	added := []TaskRecord{}
	for _, rec := range result.Records {
		h := taskSnapshotRowHash(rec.ID, rec.UpdatedAt)
		if i, ok := pos[rec.ID]; ok {
			if _, dup := replaced[i]; dup || !st.meta[i].created.Equal(rec.CreatedAt) {
				return false
			}
			fp.sum = (fp.sum - st.meta[i].hash + h) & taskSnapshotHashMask
			replaced[i] = rec
			continue
		}
		if _, tie := created[rec.CreatedAt.UnixMicro()]; tie {
			return false
		}
		fp.count++
		fp.sum = (fp.sum + h) & taskSnapshotHashMask
		added = append(added, rec)
	}
	if fp != version {
		return false
	}

	data := make([]map[string]any, 0, len(st.data)+len(added))
	meta := make([]taskSnapshotRowMeta, 0, len(st.meta)+len(added))
	j := 0
	for i := range st.meta {
		for j < len(added) && added[j].CreatedAt.After(st.meta[i].created) {
			data = append(data, taskRecordAsLegacy(added[j]))
			meta = append(meta, taskSnapshotMetaOf(added[j]))
			j++
		}
		if rec, ok := replaced[i]; ok {
			data = append(data, taskRecordAsLegacy(rec))
			meta = append(meta, taskSnapshotMetaOf(rec))
		} else {
			data = append(data, st.data[i])
			meta = append(meta, st.meta[i])
		}
	}
	for ; j < len(added); j++ {
		data = append(data, taskRecordAsLegacy(added[j]))
		meta = append(meta, taskSnapshotMetaOf(added[j]))
	}
	if taskSnapshotFingerprintOf(meta) != version {
		return false
	}
	st.data, st.meta, st.fp = data, meta, version
	return true
}
