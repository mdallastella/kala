package service

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"kala/internal/quickadd"
	"kala/internal/tags"
)

// ProjectNS is the namespace a new subtask inherits from its parent.
const ProjectNS = "project"

// TaskRef is a short reference to a related task.
type TaskRef struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Ended bool   `json:"ended"`
}

// SubtaskCount counts a task's subtasks that are not in the trash.
type SubtaskCount struct {
	Open  int `json:"open"`
	Total int `json:"total"`
}

// checkReserved rejects tags that use a relation key (parent:, blocks:,
// blockedby:), which quick-add and filters read as relations.
func checkReserved(names []string) error {
	for _, n := range names {
		if quickadd.IsReserved(n) {
			return errf(CodeInvalid, "tag %q: %q is reserved for task relations", n, strings.SplitN(n, ":", 2)[0])
		}
	}
	return nil
}

// liveTask reports an invalid error unless id is a task of the user that is
// not in the trash; it returns the task's parent.
func liveTask(ctx context.Context, q querier, userID, id int64) (sql.NullInt64, error) {
	var parent sql.NullInt64
	err := q.QueryRowContext(ctx, "SELECT parent_id FROM tasks WHERE id = ? AND user_id = ? AND deleted_at IS NULL", id, userID).Scan(&parent)
	if errors.Is(err, sql.ErrNoRows) {
		return parent, errf(CodeInvalid, "task %d not found", id)
	}
	return parent, err
}

// setParent makes taskID a subtask of parentID, or top-level when parentID is
// nil. Subtasks are one level deep: a parent can't be a subtask, and a task
// with subtasks (trashed ones included) can't become one.
func setParent(ctx context.Context, q querier, userID, taskID int64, parentID *int64) error {
	if parentID != nil {
		if *parentID == taskID {
			return errf(CodeInvalid, "a task can't be its own parent")
		}
		pp, err := liveTask(ctx, q, userID, *parentID)
		if err != nil {
			return err
		}
		if pp.Valid {
			return errf(CodeInvalid, "task %d is a subtask, and subtasks can't have subtasks", *parentID)
		}
		var children int
		if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks WHERE parent_id = ?", taskID).Scan(&children); err != nil {
			return err
		}
		if children > 0 {
			return errf(CodeInvalid, "task %d has subtasks, so it can't become a subtask", taskID)
		}
	}
	// Inherit only on attachment. Repeating the same parent must preserve a cleared date.
	_, err := q.ExecContext(ctx, `UPDATE tasks SET parent_id = ?1,
		due_date = CASE WHEN ?1 IS NOT NULL AND parent_id IS NOT ?1 AND due_date IS NULL AND ended_at IS NULL
			THEN (SELECT due_date FROM tasks WHERE id = ?1)
			ELSE due_date END
		WHERE id = ?2 AND user_id = ?3`, parentID, taskID, userID)
	return err
}

// addBlock records that blocker blocks blocked, rejecting cycles.
func addBlock(ctx context.Context, q querier, userID, blocker, blocked int64) error {
	if blocker == blocked {
		return errf(CodeInvalid, "a task can't block itself")
	}
	for _, id := range []int64{blocker, blocked} {
		if _, err := liveTask(ctx, q, userID, id); err != nil {
			return err
		}
	}
	return linkBlock(ctx, q, blocker, blocked)
}

// linkBlock also handles imported tasks, which may be in the trash.
func linkBlock(ctx context.Context, q querier, blocker, blocked int64) error {
	var cycle bool
	if err := q.QueryRowContext(ctx, `WITH RECURSIVE r(id) AS (
			SELECT blocked_id FROM task_blocks WHERE blocker_id = ?
			UNION SELECT b.blocked_id FROM task_blocks b JOIN r ON b.blocker_id = r.id)
		SELECT EXISTS (SELECT 1 FROM r WHERE id = ?)`, blocked, blocker).Scan(&cycle); err != nil {
		return err
	}
	if cycle {
		return errf(CodeInvalid, "task %d already blocks task %d (directly or through others)", blocked, blocker)
	}
	_, err := q.ExecContext(ctx, "INSERT OR IGNORE INTO task_blocks (blocker_id, blocked_id) VALUES (?, ?)", blocker, blocked)
	return err
}

func removeBlock(ctx context.Context, q querier, blocker, blocked int64) error {
	_, err := q.ExecContext(ctx, "DELETE FROM task_blocks WHERE blocker_id = ? AND blocked_id = ?", blocker, blocked)
	return err
}

// relationEdit is the relation part of a create or a patch.
type relationEdit struct {
	parent                                           Optional[int64]
	addBlocks, removeBlocks, addBlocked, removeBlked []int64
}

func (r relationEdit) empty() bool {
	return !r.parent.Set && len(r.addBlocks)+len(r.removeBlocks)+len(r.addBlocked)+len(r.removeBlked) == 0
}

func applyRelations(ctx context.Context, q querier, userID, id int64, r relationEdit) error {
	if r.parent.Set {
		var p *int64
		if !r.parent.Null {
			p = &r.parent.Value
		}
		if err := setParent(ctx, q, userID, id, p); err != nil {
			return err
		}
	}
	for _, b := range r.removeBlocks {
		if err := removeBlock(ctx, q, id, b); err != nil {
			return err
		}
	}
	for _, b := range r.removeBlked {
		if err := removeBlock(ctx, q, b, id); err != nil {
			return err
		}
	}
	for _, b := range r.addBlocks {
		if err := addBlock(ctx, q, userID, id, b); err != nil {
			return err
		}
	}
	for _, b := range r.addBlocked {
		if err := addBlock(ctx, q, userID, b, id); err != nil {
			return err
		}
	}
	return nil
}

// inheritProject adds the parent's project tags to a new subtask's tags
// unless they already name a project.
func inheritProject(ctx context.Context, q querier, parentID int64, set []string) ([]string, error) {
	for _, t := range set {
		if ns, _ := tags.Split(t); ns == ProjectNS && strings.Contains(t, ":") {
			return set, nil
		}
	}
	parentTags, err := taskTags(ctx, q, parentID)
	if err != nil {
		return nil, err
	}
	for _, t := range parentTags {
		if ns, _ := tags.Split(t); ns == ProjectNS && strings.Contains(t, ":") && !slices.Contains(set, t) {
			set = append(set, t)
		}
	}
	return set, nil
}

// closeSubtasks gives the open subtasks of a task the closing status.
func (s *Service) closeSubtasks(ctx context.Context, tx *sql.Tx, rules tags.Rules, userID, parentID int64) error {
	ids, err := queryIDs(ctx, tx, "SELECT id FROM tasks WHERE parent_id = ? AND user_id = ? AND deleted_at IS NULL AND ended_at IS NULL", parentID, userID)
	if err != nil || len(ids) == 0 {
		return err
	}
	closed, err := statusTag(rules, true)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.mutateTags(ctx, tx, rules, userID, id, []string{closed}, nil); err != nil {
			return err
		}
	}
	return s.recomputeEnded(ctx, tx, userID, ids)
}

func queryIDs(ctx context.Context, q querier, query string, args ...any) ([]int64, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// fillRelations sets the parent, blocks, blocked-by and subtask fields of
// tasks scanned with taskColumns. Related tasks in the trash are left out.
func fillRelations(ctx context.Context, q querier, ts []Task) error {
	index := make(map[int64]int, len(ts))
	ids := make([]int64, 0, len(ts))
	var parents []int64
	for i := range ts {
		index[ts[i].ID] = i
		ids = append(ids, ts[i].ID)
		ts[i].Blocks, ts[i].BlockedBy = []TaskRef{}, []TaskRef{}
		if ts[i].ParentID != nil {
			parents = append(parents, *ts[i].ParentID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if len(parents) > 0 {
		refs := map[int64]TaskRef{}
		err := scanRefs(ctx, q, func(_ int64, r TaskRef) { refs[r.ID] = r },
			`SELECT id, id, title, ended_at IS NOT NULL FROM tasks
			WHERE id IN (SELECT value FROM json_each(?)) AND deleted_at IS NULL`, idsJSON(parents))
		if err != nil {
			return err
		}
		for i := range ts {
			if p := ts[i].ParentID; p != nil {
				if r, ok := refs[*p]; ok {
					ts[i].Parent = &r
				}
			}
		}
	}
	list := idsJSON(ids)
	// Each link once from the blocker's side (Blocks), once from the
	// blocked task's side (BlockedBy).
	if err := scanRefs(ctx, q, func(own int64, r TaskRef) { t := &ts[index[own]]; t.Blocks = append(t.Blocks, r) },
		`SELECT b.blocker_id, x.id, x.title, x.ended_at IS NOT NULL FROM task_blocks b JOIN tasks x ON x.id = b.blocked_id
		WHERE b.blocker_id IN (SELECT value FROM json_each(?)) AND x.deleted_at IS NULL ORDER BY x.title`, list); err != nil {
		return err
	}
	if err := scanRefs(ctx, q, func(own int64, r TaskRef) { t := &ts[index[own]]; t.BlockedBy = append(t.BlockedBy, r) },
		`SELECT b.blocked_id, x.id, x.title, x.ended_at IS NOT NULL FROM task_blocks b JOIN tasks x ON x.id = b.blocker_id
		WHERE b.blocked_id IN (SELECT value FROM json_each(?)) AND x.deleted_at IS NULL ORDER BY x.title`, list); err != nil {
		return err
	}
	for i := range ts {
		for _, r := range ts[i].BlockedBy {
			if !r.Ended {
				ts[i].Blocked = true
			}
		}
	}
	rows, err := q.QueryContext(ctx, `SELECT c.parent_id, COUNT(*), SUM(c.ended_at IS NULL),
			COALESCE(SUM((SELECT COALESCE(SUM(CAST(ROUND((julianday(e.stopped_at) - julianday(e.started_at)) * 86400) AS INTEGER)), 0)
				FROM time_entries e WHERE e.task_id = c.id AND e.stopped_at IS NOT NULL)), 0)
		FROM tasks c WHERE c.parent_id IN (SELECT value FROM json_each(?)) AND c.deleted_at IS NULL GROUP BY c.parent_id`, list)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			pid     int64
			count   SubtaskCount
			tracked int64
		)
		if err := rows.Scan(&pid, &count.Total, &count.Open, &tracked); err != nil {
			return err
		}
		if i, ok := index[pid]; ok {
			ts[i].Subtasks, ts[i].SubtasksTrackedSeconds = count, tracked
		}
	}
	return rows.Err()
}

// taskTitles returns the titles of live tasks of the user, failing on an id
// that is not one.
func taskTitles(ctx context.Context, q querier, userID int64, ids []int64) (map[int64]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, title FROM tasks WHERE user_id = ? AND deleted_at IS NULL
		AND id IN (SELECT value FROM json_each(?))`, userID, idsJSON(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var (
			id    int64
			title string
		)
		if err := rows.Scan(&id, &title); err != nil {
			return nil, err
		}
		out[id] = title
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if _, ok := out[id]; !ok {
			return nil, errf(CodeInvalid, "task %d not found", id)
		}
	}
	return out, nil
}

// scanRefs runs a query returning (owner id, task id, title, ended) rows and
// passes each to add.
func scanRefs(ctx context.Context, q querier, add func(owner int64, r TaskRef), query string, args ...any) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			owner int64
			r     TaskRef
		)
		if err := rows.Scan(&owner, &r.ID, &r.Title, &r.Ended); err != nil {
			return err
		}
		add(owner, r)
	}
	return rows.Err()
}
