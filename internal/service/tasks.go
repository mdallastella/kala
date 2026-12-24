package service

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"kala/internal/dates"
	"kala/internal/filter"
	"kala/internal/quickadd"
	"kala/internal/tags"
)

// Task is a task with its tags and tracking summary.
type Task struct {
	ID         int64      `json:"id"`
	Title      string     `json:"title"`
	Notes      string     `json:"notes"`
	Tags       []string   `json:"tags"`
	DueDate    *string    `json:"due_date"`
	RemindAt   *time.Time `json:"remind_at"`
	RemindedAt *time.Time `json:"reminded_at"`
	EndedAt    *time.Time `json:"ended_at"`
	DeletedAt  *time.Time `json:"deleted_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	// RunningSince is the start of the task's running timer, if any.
	RunningSince *time.Time `json:"running_since"`
	// TrackedSeconds is the total of the task's stopped time entries.
	TrackedSeconds int64 `json:"tracked_seconds"`
	// LastTrackedAt is the start of the task's most recent time entry.
	LastTrackedAt *time.Time `json:"last_tracked_at"`
	// Priority is the task's priority value; PriorityDerived reports that it
	// comes from the due date because the task has no priority tag.
	Priority        string `json:"priority,omitempty"`
	PriorityDerived bool   `json:"priority_derived,omitempty"`
	// ParentID is the task's parent; Parent describes it unless it is in the
	// trash.
	ParentID *int64   `json:"parent_id"`
	Parent   *TaskRef `json:"parent,omitempty"`
	// Blocks are the tasks this one blocks, BlockedBy those blocking it.
	// Blocked reports a blocker that has not ended.
	Blocks    []TaskRef `json:"blocks"`
	BlockedBy []TaskRef `json:"blocked_by"`
	Blocked   bool      `json:"blocked"`
	// Subtasks counts the task's subtasks; SubtasksTrackedSeconds is their
	// stopped tracked time.
	Subtasks               SubtaskCount `json:"subtasks"`
	SubtasksTrackedSeconds int64        `json:"subtasks_tracked_seconds"`
	// DeletedWith, for a task in the trash, is the parent whose trashing
	// trashed it: restoring or purging that parent restores or purges it.
	DeletedWith *int64 `json:"deleted_with,omitempty"`
}

// maxTitle is the longest title, in characters.
const maxTitle = 500

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// ensureTag returns the id of a tag, creating it if needed.
func ensureTag(ctx context.Context, q querier, userID int64, name string) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `INSERT INTO tags (user_id, name) VALUES (?, ?)
		ON CONFLICT (user_id, name) DO UPDATE SET name = excluded.name RETURNING id`, userID, name).Scan(&id)
	return id, err
}

const terminalExists = `EXISTS (SELECT 1 FROM task_tags tt JOIN tags g ON g.id = tt.tag_id
	JOIN namespaces n ON n.user_id = g.user_id
	JOIN namespace_values nv ON nv.namespace_id = n.id AND nv.terminal = 1
	WHERE tt.task_id = tasks.id AND (g.name = n.name || ':' || nv.value
		OR substr(g.name, 1, length(n.name) + length(nv.value) + 2) = n.name || ':' || nv.value || ':'))`

// recomputeEnded brings ended_at in line with the tasks' tags: a task has
// ended while it carries a terminal value or one of its sub-values. Newly
// ended tasks get their running timer stopped. taskIDs nil means every task
// of the user.
func (s *Service) recomputeEnded(ctx context.Context, q querier, userID int64, taskIDs []int64) error {
	scope := ""
	args := []any{userID}
	if taskIDs != nil {
		scope = " AND id IN (SELECT value FROM json_each(?))"
		args = append(args, idsJSON(taskIDs))
	}
	now := ts(s.now())
	if _, err := q.ExecContext(ctx, `UPDATE time_entries SET stopped_at = ? WHERE stopped_at IS NULL AND task_id IN (
		SELECT id FROM tasks WHERE user_id = ? AND ended_at IS NULL AND `+terminalExists+scope+`)`,
		append([]any{now}, args...)...); err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, `UPDATE tasks SET ended_at = ? WHERE user_id = ? AND ended_at IS NULL AND `+terminalExists+scope,
		append([]any{now}, args...)...); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `UPDATE tasks SET ended_at = NULL WHERE user_id = ? AND ended_at IS NOT NULL AND NOT `+terminalExists+scope, args...)
	return err
}

func taskTags(ctx context.Context, q querier, taskID int64) ([]string, error) {
	rows, err := q.QueryContext(ctx, "SELECT g.name FROM task_tags tt JOIN tags g ON g.id = tt.tag_id WHERE tt.task_id = ? ORDER BY g.name", taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// setTaskTags makes the task's tags exactly set.
func setTaskTags(ctx context.Context, q querier, userID, taskID int64, set []string) error {
	current, err := taskTags(ctx, q, taskID)
	if err != nil {
		return err
	}
	for _, t := range current {
		if !slices.Contains(set, t) {
			if _, err := q.ExecContext(ctx, `DELETE FROM task_tags WHERE task_id = ? AND tag_id = (SELECT id FROM tags WHERE user_id = ? AND name = ?)`,
				taskID, userID, t); err != nil {
				return err
			}
		}
	}
	for _, t := range set {
		if slices.Contains(current, t) {
			continue
		}
		id, err := ensureTag(ctx, q, userID, t)
		if err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx, "INSERT OR IGNORE INTO task_tags (task_id, tag_id) VALUES (?, ?)", taskID, id); err != nil {
			return err
		}
	}
	return nil
}

// mutateTags adds and removes tags on a task, enforcing namespace rules.
func (s *Service) mutateTags(ctx context.Context, q querier, rules tags.Rules, userID, taskID int64, add, remove []string) error {
	current, err := taskTags(ctx, q, taskID)
	if err != nil {
		return err
	}
	set, err := rules.Apply(current, add, remove)
	if err != nil {
		return errf(CodeInvalid, "%s", err.Error())
	}
	return setTaskTags(ctx, q, userID, taskID, set)
}

// statusTag returns the tag that closes (terminal) or reopens (default) tasks.
func statusTag(rules tags.Rules, closed bool) (string, error) {
	ns, ok := rules[StatusNS]
	if !ok {
		return "", errf(CodeInvalid, "no %q namespace is defined", StatusNS)
	}
	if closed {
		v, ok := ns.FirstTerminal()
		if !ok {
			return "", errf(CodeInvalid, "the %q namespace has no terminal value", StatusNS)
		}
		return StatusNS + ":" + v, nil
	}
	if ns.Default != "" {
		return StatusNS + ":" + ns.Default, nil
	}
	for _, v := range ns.Values {
		if !v.Terminal {
			return StatusNS + ":" + v.Value, nil
		}
	}
	return "", errf(CodeInvalid, "the %q namespace has no open value", StatusNS)
}

const taskColumns = `t.id, t.title, t.notes, t.due_date, t.remind_at, t.reminded_at, t.ended_at, t.deleted_at, t.created_at, t.updated_at,
	(SELECT e.started_at FROM time_entries e WHERE e.task_id = t.id AND e.stopped_at IS NULL),
	(SELECT COALESCE(SUM(CAST(ROUND((julianday(e.stopped_at) - julianday(e.started_at)) * 86400) AS INTEGER)), 0)
		FROM time_entries e WHERE e.task_id = t.id AND e.stopped_at IS NOT NULL),
	(SELECT MAX(e.started_at) FROM time_entries e WHERE e.task_id = t.id), t.parent_id, t.deleted_with`

func scanTasks(ctx context.Context, q querier, query string, args ...any) ([]Task, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Task{}
	var ids []int64
	for rows.Next() {
		var (
			t                                                 Task
			due, remind, reminded, closed, del, runs, tracked sql.NullString
			created, updated                                  string
			parent, deletedWith                               sql.NullInt64
		)
		if err := rows.Scan(&t.ID, &t.Title, &t.Notes, &due, &remind, &reminded, &closed, &del, &created, &updated,
			&runs, &t.TrackedSeconds, &tracked, &parent, &deletedWith); err != nil {
			return nil, err
		}
		if parent.Valid {
			t.ParentID = &parent.Int64
		}
		if deletedWith.Valid {
			t.DeletedWith = &deletedWith.Int64
		}
		t.DueDate = nullString(due)
		t.RemindAt, t.RemindedAt, t.EndedAt, t.DeletedAt = nullTime(remind), nullTime(reminded), nullTime(closed), nullTime(del)
		t.RunningSince, t.LastTrackedAt = nullTime(runs), nullTime(tracked)
		t.CreatedAt, t.UpdatedAt = parseTS(created), parseTS(updated)
		t.Tags = []string{}
		out = append(out, t)
		ids = append(ids, t.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return out, nil
	}
	if err := fillRelations(ctx, q, out); err != nil {
		return nil, err
	}
	trows, err := q.QueryContext(ctx, `SELECT tt.task_id, g.name FROM task_tags tt JOIN tags g ON g.id = tt.tag_id
		WHERE tt.task_id IN (SELECT value FROM json_each(?)) ORDER BY g.name`, idsJSON(ids))
	if err != nil {
		return nil, err
	}
	defer trows.Close()
	index := make(map[int64]int, len(out))
	for i, t := range out {
		index[t.ID] = i
	}
	for trows.Next() {
		var (
			id   int64
			name string
		)
		if err := trows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[index[id]].Tags = append(out[index[id]].Tags, name)
	}
	return out, trows.Err()
}

// fillPriority sets each task's effective priority: its priority tag or, for
// an open task without one, the value implied by its due date.
func (s *Service) fillPriority(ctx context.Context, q querier, userID int64, ts []Task) error {
	if len(ts) == 0 {
		return nil
	}
	rules, err := s.rules(ctx, q, userID)
	if err != nil {
		return err
	}
	ns := rules[filter.PriorityNS]
	if ns == nil || len(ns.Values) == 0 {
		return nil
	}
	cal, err := s.calendar(ctx, q, userID)
	if err != nil {
		return err
	}
	today := dates.On(s.now(), cal.Loc)
	for i := range ts {
		t := &ts[i]
		for _, tag := range t.Tags {
			if n, v := tags.Split(tag); n == filter.PriorityNS && v != "" {
				t.Priority = v
				break
			}
		}
		if t.Priority != "" || t.EndedAt != nil {
			continue
		}
		due := ""
		if t.DueDate != nil {
			due = *t.DueDate
		}
		t.Priority = ns.Values[min(filter.DerivedPriority(due, today), len(ns.Values)-1)].Value
		t.PriorityDerived = true
	}
	return nil
}

func (s *Service) getTask(ctx context.Context, q querier, userID, id int64, withDeleted bool) (*Task, error) {
	cond := " AND t.deleted_at IS NULL"
	if withDeleted {
		cond = ""
	}
	list, err := scanTasks(ctx, q, "SELECT "+taskColumns+" FROM tasks t WHERE t.id = ? AND t.user_id = ?"+cond, id, userID)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	if err := s.fillPriority(ctx, q, userID, list); err != nil {
		return nil, err
	}
	return &list[0], nil
}

// Task returns one task.
func (s *Service) Task(ctx context.Context, userID, id int64) (*Task, error) {
	return s.getTask(ctx, s.db, userID, id, false)
}

// ListOptions controls task listing.
type ListOptions struct {
	Query string
	Limit int
	// Deleted lists the trash instead of live tasks.
	Deleted bool
	// OpenOnly restricts the listing to tasks that have not ended, the same
	// set the user's OpenQuery matches.
	OpenOnly bool
}

// MaxList is the maximum number of tasks returned by one listing.
const MaxList = 2000

// Tasks lists tasks matching a filter query.
func (s *Service) Tasks(ctx context.Context, userID int64, opts ListOptions) ([]Task, error) {
	env, err := s.Env(ctx, userID)
	if err != nil {
		return nil, err
	}
	fq, err := filter.Compile(opts.Query, env)
	if err != nil {
		return nil, errf(CodeInvalid, "filter: %s", err.Error())
	}
	if opts.Limit <= 0 || opts.Limit > MaxList {
		opts.Limit = MaxList
	}
	deleted, order := "t.deleted_at IS NULL", fq.Order
	if opts.OpenOnly {
		deleted += " AND t.ended_at IS NULL"
	}
	if opts.Deleted {
		deleted, order = "t.deleted_at IS NOT NULL", "t.deleted_at DESC"
		fq.OrderArgs = nil
	}
	args := append([]any{userID}, fq.Args...)
	args = append(args, fq.OrderArgs...)
	args = append(args, opts.Limit)
	list, err := scanTasks(ctx, s.db, "SELECT "+taskColumns+" FROM tasks t WHERE t.user_id = ? AND "+deleted+
		" AND ("+fq.Where+") ORDER BY "+order+" LIMIT ?", args...)
	if err != nil {
		return nil, err
	}
	return list, s.fillPriority(ctx, s.db, userID, list)
}

// TaskInput creates a task. When Quick is set it is parsed with the
// quick-add syntax and merged with the other fields; its spent: token logs a
// completed time entry on the new task.
type TaskInput struct {
	Quick    string     `json:"quick,omitempty"`
	Title    string     `json:"title,omitempty"`
	Notes    string     `json:"notes,omitempty"`
	Tags     []string   `json:"tags,omitempty"`
	DueDate  *string    `json:"due_date,omitempty"`
	RemindAt *time.Time `json:"remind_at,omitempty"`
	// ParentID makes the new task a subtask; it inherits the parent's
	// project unless it names one. Blocks and BlockedBy link it to other
	// tasks.
	ParentID  *int64  `json:"parent_id,omitempty"`
	Blocks    []int64 `json:"blocks,omitempty"`
	BlockedBy []int64 `json:"blocked_by,omitempty"`

	spent *quickadd.Interval
}

// ParseQuick parses a quick-add line for a user. Its tags are checked against
// the namespace rules, so a preview fails exactly when saving would.
func (s *Service) ParseQuick(ctx context.Context, userID int64, line string) (*quickadd.Result, error) {
	return s.parseQuick(ctx, userID, line, quickadd.Parse)
}

// ParseQuickEdit is ParseQuick for a line that edits an existing task: a line
// with only tokens is valid and keeps the task's title.
func (s *Service) ParseQuickEdit(ctx context.Context, userID int64, line string) (*quickadd.Result, error) {
	return s.parseQuick(ctx, userID, line, quickadd.ParseEdit)
}

func (s *Service) parseQuick(ctx context.Context, userID int64, line string,
	parse func(string, time.Time, dates.Calendar, []string) (quickadd.Result, error)) (*quickadd.Result, error) {
	cal, err := s.calendar(ctx, s.db, userID)
	if err != nil {
		return nil, err
	}
	rules, err := s.rules(ctx, s.db, userID)
	if err != nil {
		return nil, err
	}
	var prios []string
	if ns := rules[filter.PriorityNS]; ns != nil {
		for _, v := range ns.Values {
			prios = append(prios, v.Value)
		}
	}
	res, err := parse(line, s.now(), cal, prios)
	if err != nil {
		return nil, errf(CodeInvalid, "%s", err.Error())
	}
	if _, err := rules.Apply(nil, res.Tags, nil); err != nil {
		return nil, errf(CodeInvalid, "%s", err.Error())
	}
	if refs := res.IDs(); len(refs) > 0 {
		if res.Refs, err = taskTitles(ctx, s.db, userID, refs); err != nil {
			return nil, err
		}
	}
	return &res, nil
}

func sameDueDate(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func validateDue(d *string) error {
	if d == nil {
		return nil
	}
	if _, err := dates.Parse(*d); err != nil {
		return errf(CodeInvalid, "%s", err.Error())
	}
	return nil
}

func validateTitle(t string) (string, error) {
	t = strings.TrimSpace(t)
	if t == "" {
		return "", errf(CodeInvalid, "title is required")
	}
	if utf8.RuneCountInString(t) > maxTitle {
		return "", errf(CodeInvalid, "title is too long")
	}
	return t, nil
}

func (s *Service) resolveInput(ctx context.Context, userID int64, in TaskInput) (TaskInput, error) {
	if in.Quick != "" {
		res, err := s.ParseQuick(ctx, userID, in.Quick)
		if err != nil {
			return in, err
		}
		if in.Title == "" {
			in.Title = res.Title
		}
		in.Tags = append(in.Tags, res.Tags...)
		if in.DueDate == nil && res.DueDate != "" {
			in.DueDate = &res.DueDate
		}
		if in.RemindAt == nil {
			in.RemindAt = res.RemindAt
		}
		in.spent = res.Spent
		if in.ParentID == nil {
			in.ParentID = res.ParentID
		}
		in.Blocks = append(in.Blocks, res.Blocks...)
		in.BlockedBy = append(in.BlockedBy, res.BlockedBy...)
	}
	var err error
	if in.Title, err = validateTitle(in.Title); err != nil {
		return in, err
	}
	if in.Tags, err = tags.NormalizeAll(in.Tags); err != nil {
		return in, errf(CodeInvalid, "%s", err.Error())
	}
	if err := checkReserved(in.Tags); err != nil {
		return in, err
	}
	return in, validateDue(in.DueDate)
}

func (s *Service) createTask(ctx context.Context, tx *sql.Tx, userID int64, in TaskInput) (int64, error) {
	rules, err := s.rules(ctx, tx, userID)
	if err != nil {
		return 0, err
	}
	if in.ParentID != nil {
		if _, err := liveTask(ctx, tx, userID, *in.ParentID); err != nil {
			return 0, err
		}
		if in.Tags, err = inheritProject(ctx, tx, *in.ParentID, in.Tags); err != nil {
			return 0, err
		}
	}
	set, err := rules.Apply(nil, in.Tags, nil)
	if err != nil {
		return 0, errf(CodeInvalid, "%s", err.Error())
	}
	now := ts(s.now())
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO tasks (user_id, title, notes, due_date, remind_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id`, userID, in.Title, in.Notes, in.DueDate, tsOrNil(in.RemindAt), now, now).Scan(&id); err != nil {
		return 0, err
	}
	if err := setTaskTags(ctx, tx, userID, id, set); err != nil {
		return 0, err
	}
	if err := insertSpent(ctx, tx, userID, id, in.spent); err != nil {
		return 0, err
	}
	rel := relationEdit{addBlocks: in.Blocks, addBlocked: in.BlockedBy}
	if in.ParentID != nil {
		rel.parent = Some(*in.ParentID)
	}
	if err := applyRelations(ctx, tx, userID, id, rel); err != nil {
		return 0, err
	}
	return id, s.recomputeEnded(ctx, tx, userID, []int64{id})
}

// insertSpent logs a quick-add spent: interval, if any, as a completed time
// entry on the task.
func insertSpent(ctx context.Context, tx *sql.Tx, userID, taskID int64, iv *quickadd.Interval) error {
	if iv == nil {
		return nil
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO time_entries (user_id, task_id, started_at, stopped_at) VALUES (?, ?, ?, ?)",
		userID, taskID, ts(iv.StartedAt), ts(iv.StoppedAt))
	return err
}

// CreateTask creates a task.
func (s *Service) CreateTask(ctx context.Context, userID int64, in TaskInput) (*Task, error) {
	in, err := s.resolveInput(ctx, userID, in)
	if err != nil {
		return nil, err
	}
	var id int64
	if err := s.tx(ctx, func(tx *sql.Tx) error {
		id, err = s.createTask(ctx, tx, userID, in)
		return err
	}); err != nil {
		return nil, err
	}
	kinds := []string{"tasks", "tags"}
	if in.spent != nil {
		kinds = append(kinds, "timers")
	}
	s.publish(userID, kinds...)
	return s.Task(ctx, userID, id)
}

// TaskPatch is a partial task update. Tags replaces the whole tag set;
// AddTags/RemoveTags edit it incrementally. Quick is a quick-add line: its
// title, when it has one, replaces the title, its tags are added, its due
// date and reminder are set, unless the patch sets those fields itself, and
// its spent: interval is logged as a completed time entry.
type TaskPatch struct {
	Quick      string              `json:"quick"`
	Title      Optional[string]    `json:"title"`
	Notes      Optional[string]    `json:"notes"`
	DueDate    Optional[string]    `json:"due_date"`
	RemindAt   Optional[time.Time] `json:"remind_at"`
	Tags       Optional[[]string]  `json:"tags"`
	AddTags    []string            `json:"add_tags"`
	RemoveTags []string            `json:"remove_tags"`
	// Closed closes (true) or reopens (false) the task via the status
	// namespace.
	Closed Optional[bool] `json:"closed"`
	// CloseCascade, with Closed true, also closes the task's open subtasks.
	CloseCascade bool `json:"close_cascade"`
	// ParentID sets the parent; null makes the task top-level.
	ParentID        Optional[int64] `json:"parent_id"`
	AddBlocks       []int64         `json:"add_blocks"`
	RemoveBlocks    []int64         `json:"remove_blocks"`
	AddBlockedBy    []int64         `json:"add_blocked_by"`
	RemoveBlockedBy []int64         `json:"remove_blocked_by"`

	spent *quickadd.Interval
}

func (p TaskPatch) relations() relationEdit {
	return relationEdit{parent: p.ParentID, addBlocks: p.AddBlocks, removeBlocks: p.RemoveBlocks,
		addBlocked: p.AddBlockedBy, removeBlked: p.RemoveBlockedBy}
}

// resolvePatch merges a patch's quick-add line into its fields.
func (s *Service) resolvePatch(ctx context.Context, userID int64, p TaskPatch) (TaskPatch, error) {
	if p.Quick == "" {
		return p, nil
	}
	res, err := s.ParseQuickEdit(ctx, userID, p.Quick)
	if err != nil {
		return p, err
	}
	p.spent = res.Spent
	if !p.Title.Set && res.Title != "" {
		p.Title = Some(res.Title)
	}
	p.AddTags = append(p.AddTags, res.Tags...)
	if !p.DueDate.Set && res.DueDate != "" {
		p.DueDate = Some(res.DueDate)
	}
	if !p.RemindAt.Set && res.RemindAt != nil {
		p.RemindAt = Some(*res.RemindAt)
	}
	if !p.ParentID.Set {
		if res.ParentClear {
			p.ParentID = Optional[int64]{Set: true, Null: true}
		} else if res.ParentID != nil {
			p.ParentID = Some(*res.ParentID)
		}
	}
	p.AddBlocks = append(p.AddBlocks, res.Blocks...)
	p.AddBlockedBy = append(p.AddBlockedBy, res.BlockedBy...)
	p.RemoveBlocks = append(p.RemoveBlocks, res.Unblocks...)
	p.RemoveBlockedBy = append(p.RemoveBlockedBy, res.UnblockedBy...)
	p.Quick = ""
	return p, nil
}

// UpdateTask applies a patch.
func (s *Service) UpdateTask(ctx context.Context, userID, id int64, p TaskPatch) (*Task, error) {
	p, err := s.resolvePatch(ctx, userID, p)
	if err != nil {
		return nil, err
	}
	err = s.tx(ctx, func(tx *sql.Tx) error { return s.updateTask(ctx, tx, userID, id, p) })
	if err != nil {
		return nil, err
	}
	s.publish(userID, "tasks", "tags", "timers")
	return s.Task(ctx, userID, id)
}

func (s *Service) updateTask(ctx context.Context, tx *sql.Tx, userID, id int64, p TaskPatch) error {
	// Only the due date and the reminder can be cleared with null.
	if err := cmp.Or(p.Title.notNull("title"), p.Notes.notNull("notes"), p.Tags.notNull("tags"), p.Closed.notNull("closed")); err != nil {
		return err
	}
	current, err := s.getTask(ctx, tx, userID, id, false)
	if err != nil {
		return err
	}
	var (
		sets []string
		args []any
	)
	if p.Title.Set {
		t, err := validateTitle(p.Title.Value)
		if err != nil {
			return err
		}
		sets, args = append(sets, "title = ?"), append(args, t)
	}
	if p.Notes.Set {
		sets, args = append(sets, "notes = ?"), append(args, p.Notes.Value)
	}
	now := ts(s.now())
	if p.DueDate.Set {
		var due *string
		if !p.DueDate.Null {
			due = &p.DueDate.Value
			if err := validateDue(due); err != nil {
				return err
			}
		}
		sets, args = append(sets, "due_date = ?"), append(args, due)
		if !sameDueDate(current.DueDate, due) {
			if _, err := tx.ExecContext(ctx, `UPDATE tasks SET due_date = ?1, updated_at = ?2
				WHERE parent_id = ?3 AND user_id = ?4 AND deleted_at IS NULL AND ended_at IS NULL
				AND due_date IS NOT ?1`, due, now, id, userID); err != nil {
				return err
			}
		}
	}
	if p.RemindAt.Set {
		var v any
		if !p.RemindAt.Null {
			v = ts(p.RemindAt.Value)
		}
		sets, args = append(sets, "remind_at = ?", "reminded_at = NULL"), append(args, v)
	}
	// Apply the explicit date (including a clear) after any inheritance from a new parent.
	if rel := p.relations(); !rel.empty() {
		if err := applyRelations(ctx, tx, userID, id, rel); err != nil {
			return err
		}
	}
	sets, args = append(sets, "updated_at = ?"), append(args, now)
	// sets only contains constant column assignments; values are bound.
	if _, err := tx.ExecContext(ctx, "UPDATE tasks SET "+strings.Join(sets, ", ")+" WHERE id = ?", append(args, id)...); err != nil { //nolint:gosec // see above
		return err
	}
	if err := insertSpent(ctx, tx, userID, id, p.spent); err != nil {
		return err
	}
	if !p.Tags.Set && len(p.AddTags) == 0 && len(p.RemoveTags) == 0 && !p.Closed.Set && p.spent == nil {
		return nil
	}
	rules, err := s.rules(ctx, tx, userID)
	if err != nil {
		return err
	}
	if p.Tags.Set {
		set, err := tags.NormalizeAll(p.Tags.Value)
		if err != nil {
			return errf(CodeInvalid, "%s", err.Error())
		}
		if err := checkReserved(set); err != nil {
			return err
		}
		if set, err = rules.Apply(nil, set, nil); err != nil {
			return errf(CodeInvalid, "%s", err.Error())
		}
		if err := setTaskTags(ctx, tx, userID, id, set); err != nil {
			return err
		}
	}
	add, err := tags.NormalizeAll(p.AddTags)
	if err != nil {
		return errf(CodeInvalid, "%s", err.Error())
	}
	if err := checkReserved(add); err != nil {
		return err
	}
	remove, err := tags.NormalizeAll(p.RemoveTags)
	if err != nil {
		return errf(CodeInvalid, "%s", err.Error())
	}
	if p.Closed.Set {
		t, err := statusTag(rules, p.Closed.Value)
		if err != nil {
			return err
		}
		add = append(add, t)
	}
	if len(add) > 0 || len(remove) > 0 {
		if err := s.mutateTags(ctx, tx, rules, userID, id, add, remove); err != nil {
			return err
		}
	}
	if p.Closed.Set && p.Closed.Value && p.CloseCascade {
		if err := s.closeSubtasks(ctx, tx, rules, userID, id); err != nil {
			return err
		}
	}
	return s.recomputeEnded(ctx, tx, userID, []int64{id})
}

// DeleteTask moves a task to the trash, stopping its timer. Its subtasks
// go to the trash with it.
func (s *Service) DeleteTask(ctx context.Context, userID, id int64) error {
	err := s.tx(ctx, func(tx *sql.Tx) error { return s.deleteTask(ctx, tx, userID, id) })
	if err == nil {
		s.publish(userID, "tasks", "tags", "timers")
	}
	return err
}

func (s *Service) deleteTask(ctx context.Context, tx *sql.Tx, userID, id int64) error {
	now := ts(s.now())
	res, err := tx.ExecContext(ctx, "UPDATE tasks SET deleted_at = ?, updated_at = ? WHERE id = ? AND user_id = ? AND deleted_at IS NULL", now, now, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, "UPDATE tasks SET deleted_at = ?, updated_at = ?, deleted_with = ? WHERE parent_id = ? AND user_id = ? AND deleted_at IS NULL",
		now, now, id, id, userID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE time_entries SET stopped_at = ? WHERE stopped_at IS NULL
		AND (task_id = ? OR task_id IN (SELECT id FROM tasks WHERE deleted_with = ?))`, now, id, id)
	return err
}

// RestoreTask takes a task out of the trash, with the subtasks that went to
// the trash with it.
func (s *Service) RestoreTask(ctx context.Context, userID, id int64) (*Task, error) {
	err := s.tx(ctx, func(tx *sql.Tx) error { return s.restoreTask(ctx, tx, userID, id) })
	if err != nil {
		return nil, err
	}
	s.publish(userID, "tasks", "tags")
	return s.Task(ctx, userID, id)
}

func (s *Service) restoreTask(ctx context.Context, tx *sql.Tx, userID, id int64) error {
	now := ts(s.now())
	res, err := tx.ExecContext(ctx, "UPDATE tasks SET deleted_at = NULL, deleted_with = NULL, updated_at = ? WHERE id = ? AND user_id = ? AND deleted_at IS NOT NULL",
		now, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_, err = tx.ExecContext(ctx, "UPDATE tasks SET deleted_at = NULL, deleted_with = NULL, updated_at = ? WHERE deleted_with = ? AND user_id = ? AND deleted_at IS NOT NULL",
		now, id, userID)
	return err
}

// PurgeTask permanently deletes a task from the trash, with the subtasks
// that went to the trash with it.
func (s *Service) PurgeTask(ctx context.Context, userID, id int64) error {
	err := s.tx(ctx, func(tx *sql.Tx) error {
		// Deleting the parent clears parent_id but preserves deleted_with.
		res, err := tx.ExecContext(ctx, "DELETE FROM tasks WHERE id = ? AND user_id = ? AND deleted_at IS NOT NULL", id, userID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM tasks WHERE deleted_with = ? AND user_id = ? AND deleted_at IS NOT NULL", id, userID)
		return err
	})
	if err != nil {
		return err
	}
	s.publish(userID, "tasks", "tags")
	return nil
}

// TrashRetention is how long deleted tasks are kept.
const TrashRetention = 30 * 24 * time.Hour

// PurgeExpired deletes trashed tasks past retention and stale refresh tokens
// for every user.
func (s *Service) PurgeExpired(ctx context.Context) error {
	now := s.now()
	if _, err := s.db.ExecContext(ctx, "DELETE FROM tasks WHERE deleted_at IS NOT NULL AND deleted_at < ?", ts(now.Add(-TrashRetention))); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM refresh_tokens WHERE expires_at < ? OR revoked_at < ?", ts(now), ts(now.Add(-7*24*time.Hour)))
	return err
}

// Bulk operations.
const (
	BulkAddTags    = "add_tags"
	BulkRemoveTags = "remove_tags"
	BulkSetParent  = "set_parent"
	BulkSetDue     = "set_due"
	BulkSetRemind  = "set_remind"
	BulkClose      = "close"
	BulkReopen     = "reopen"
	BulkDelete     = "delete"
	BulkRestore    = "restore"
)

// BulkInput applies one operation to several tasks atomically.
type BulkInput struct {
	IDs      []int64             `json:"ids"`
	Op       string              `json:"op"`
	ParentID Optional[int64]     `json:"parent_id"`
	Tags     []string            `json:"tags,omitempty"`
	DueDate  Optional[string]    `json:"due_date"`
	RemindAt Optional[time.Time] `json:"remind_at"`
	// Cascade, for close, also closes the tasks' open subtasks.
	Cascade bool `json:"cascade"`
}

// Bulk applies an operation to many tasks in one transaction.
func (s *Service) Bulk(ctx context.Context, userID int64, in BulkInput) error {
	if len(in.IDs) == 0 {
		return errf(CodeInvalid, "no task ids")
	}
	if len(in.IDs) > MaxList {
		return errf(CodeInvalid, "too many tasks")
	}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		ids := in.IDs
		if in.Op == BulkDelete || in.Op == BulkRestore {
			// Parents first, so their subtasks go to the trash with them.
			var err error
			if ids, err = parentsFirst(ctx, tx, userID, ids); err != nil {
				return err
			}
		}
		for _, id := range ids {
			var err error
			switch in.Op {
			case BulkAddTags:
				err = s.updateTask(ctx, tx, userID, id, TaskPatch{AddTags: in.Tags})
			case BulkRemoveTags:
				err = s.updateTask(ctx, tx, userID, id, TaskPatch{RemoveTags: in.Tags})
			case BulkSetParent:
				if !in.ParentID.Set {
					return errf(CodeInvalid, "parent_id is required (null clears it)")
				}
				err = s.updateTask(ctx, tx, userID, id, TaskPatch{ParentID: in.ParentID})
			case BulkSetDue:
				if !in.DueDate.Set {
					return errf(CodeInvalid, "due_date is required (null clears it)")
				}
				err = s.updateTask(ctx, tx, userID, id, TaskPatch{DueDate: in.DueDate})
			case BulkSetRemind:
				if !in.RemindAt.Set {
					return errf(CodeInvalid, "remind_at is required (null clears it)")
				}
				err = s.updateTask(ctx, tx, userID, id, TaskPatch{RemindAt: in.RemindAt})
			case BulkClose:
				err = s.updateTask(ctx, tx, userID, id, TaskPatch{Closed: Some(true), CloseCascade: in.Cascade})
			case BulkReopen:
				err = s.updateTask(ctx, tx, userID, id, TaskPatch{Closed: Some(false)})
			case BulkDelete:
				err = s.deleteTask(ctx, tx, userID, id)
				if errors.Is(err, ErrNotFound) && trashedWith(ctx, tx, userID, id, in.IDs) {
					err = nil // went to the trash with its parent
				}
			case BulkRestore:
				err = s.restoreTask(ctx, tx, userID, id)
				if errors.Is(err, ErrNotFound) && restoredWith(ctx, tx, userID, id, in.IDs) {
					err = nil // restored with its parent
				}
			default:
				return errf(CodeInvalid, "unknown bulk op %q", in.Op)
			}
			if err != nil {
				if errors.Is(err, ErrNotFound) {
					return errf(CodeNotFound, "task %d not found", id)
				}
				var de *Error
				if errors.As(err, &de) {
					return &Error{Code: de.Code, Message: fmt.Sprintf("task %d: %s", id, de.Message)}
				}
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.publish(userID, "tasks", "tags", "timers")
	}
	return err
}

// parentsFirst orders ids so that tasks whose parent is also listed come
// last.
func parentsFirst(ctx context.Context, q querier, userID int64, ids []int64) ([]int64, error) {
	children, err := queryIDs(ctx, q, `SELECT id FROM tasks WHERE user_id = ?1 AND id IN (SELECT value FROM json_each(?2))
		AND parent_id IN (SELECT value FROM json_each(?2))`, userID, idsJSON(ids))
	if err != nil {
		return nil, err
	}
	out := slices.Clone(ids)
	slices.SortStableFunc(out, func(a, b int64) int {
		return cmp.Compare(boolInt(slices.Contains(children, a)), boolInt(slices.Contains(children, b)))
	})
	return out, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// trashedWith reports that a task is in the trash because one of ids, its
// parent, was trashed.
func trashedWith(ctx context.Context, q querier, userID, id int64, ids []int64) bool {
	var with sql.NullInt64
	err := q.QueryRowContext(ctx, "SELECT deleted_with FROM tasks WHERE id = ? AND user_id = ? AND deleted_at IS NOT NULL", id, userID).Scan(&with)
	return err == nil && with.Valid && slices.Contains(ids, with.Int64)
}

// restoredWith reports that a live task's parent is one of ids, so restoring
// the parent may have restored it.
func restoredWith(ctx context.Context, q querier, userID, id int64, ids []int64) bool {
	var parent sql.NullInt64
	err := q.QueryRowContext(ctx, "SELECT parent_id FROM tasks WHERE id = ? AND user_id = ? AND deleted_at IS NULL", id, userID).Scan(&parent)
	return err == nil && parent.Valid && slices.Contains(ids, parent.Int64)
}
