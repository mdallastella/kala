package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"kala/internal/quickadd"
	"kala/internal/tags"
)

// ExportVersion is the current export format version. Version 2 renamed the
// task field closed_at to ended_at; version 1 exports can still be imported.
const ExportVersion = 2

// Export is the portable dump of one user's data.
type Export struct {
	Version      int              `json:"version"`
	ExportedAt   time.Time        `json:"exported_at"`
	Timezone     string           `json:"timezone"`
	WorkingHours []WorkingDay     `json:"working_hours"`
	Namespaces   []tags.Namespace `json:"namespaces"`
	Tags         []Tag            `json:"tags"`
	// Views is ignored; it is accepted so exports made before saved views
	// were removed can still be imported.
	Views []json.RawMessage `json:"views,omitempty"`
	Tasks []ExportTask      `json:"tasks"`
}

// ExportTask is a task with its time entries.
type ExportTask struct {
	Task
	// ClosedAt is ended_at under its version 1 name; it is only read when
	// importing a version 1 export.
	ClosedAt *time.Time    `json:"closed_at,omitempty"`
	Entries  []ExportEntry `json:"entries"`
	// BlocksIDs are the ids of the tasks this one blocks, trash included.
	// Ids, here and in parent_id and deleted_with, refer to the ids in the
	// export.
	BlocksIDs []int64 `json:"blocks_ids,omitempty"`
}

// ExportEntry is a time entry in an export.
type ExportEntry struct {
	StartedAt time.Time  `json:"started_at"`
	StoppedAt *time.Time `json:"stopped_at"`
	Note      string     `json:"note"`
}

// Export dumps all data of a user, trash included.
func (s *Service) Export(ctx context.Context, userID int64) (*Export, error) {
	me, err := s.Me(ctx, userID)
	if err != nil {
		return nil, err
	}
	ex := &Export{Version: ExportVersion, ExportedAt: s.now(), Timezone: me.Timezone}
	if ex.WorkingHours, err = s.WorkingHours(ctx, userID); err != nil {
		return nil, err
	}
	if ex.Namespaces, err = s.Namespaces(ctx, userID); err != nil {
		return nil, err
	}
	if ex.Tags, err = s.Tags(ctx, userID); err != nil {
		return nil, err
	}
	tasks, err := scanTasks(ctx, s.db, "SELECT "+taskColumns+" FROM tasks t WHERE t.user_id = ? ORDER BY t.id", userID)
	if err != nil {
		return nil, err
	}
	entries := map[int64][]ExportEntry{}
	rows, err := s.db.QueryContext(ctx, "SELECT task_id, started_at, stopped_at, note FROM time_entries WHERE user_id = ? ORDER BY started_at", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id      int64
			e       ExportEntry
			started string
			stopped sql.NullString
		)
		if err := rows.Scan(&id, &started, &stopped, &e.Note); err != nil {
			return nil, err
		}
		e.StartedAt, e.StoppedAt = parseTS(started), nullTime(stopped)
		entries[id] = append(entries[id], e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	blocks := map[int64][]int64{}
	brows, err := s.db.QueryContext(ctx, `SELECT b.blocker_id, b.blocked_id FROM task_blocks b JOIN tasks x ON x.id = b.blocker_id
		WHERE x.user_id = ? ORDER BY b.blocker_id, b.blocked_id`, userID)
	if err != nil {
		return nil, err
	}
	defer brows.Close()
	for brows.Next() {
		var from, to int64
		if err := brows.Scan(&from, &to); err != nil {
			return nil, err
		}
		blocks[from] = append(blocks[from], to)
	}
	if err := brows.Err(); err != nil {
		return nil, err
	}
	ex.Tasks = make([]ExportTask, 0, len(tasks))
	for _, t := range tasks {
		e := entries[t.ID]
		if e == nil {
			e = []ExportEntry{}
		}
		ex.Tasks = append(ex.Tasks, ExportTask{Task: t, Entries: e, BlocksIDs: blocks[t.ID]})
	}
	return ex, nil
}

// ImportResult summarises an import.
type ImportResult struct {
	Tasks      int `json:"tasks"`
	Entries    int `json:"entries"`
	Namespaces int `json:"namespaces"`
}

// Import adds the content of an export to a user's data. Existing
// namespaces with the same name are kept; tasks are always added.
// Imported tasks keep their tags as-is (no namespace defaults are applied).
func (s *Service) Import(ctx context.Context, userID int64, ex *Export) (*ImportResult, error) {
	switch ex.Version {
	case 1:
		for i := range ex.Tasks {
			if t := &ex.Tasks[i]; t.EndedAt == nil {
				t.EndedAt = t.ClosedAt
			}
		}
	case ExportVersion:
	default:
		return nil, errf(CodeInvalid, "unsupported export version %d", ex.Version)
	}
	res := &ImportResult{}
	// newID maps export ids to the ids of the imported tasks.
	newID := map[int64]int64{}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		existing, err := s.rules(ctx, tx, userID)
		if err != nil {
			return err
		}
		// Namespaces and tags made before relation keys were reserved are
		// renamed (parent:x to parent-tag:x), into a name neither the
		// account nor the export uses.
		un, err := importUnreserver(ctx, tx, userID, existing, ex)
		if err != nil {
			return err
		}
		for _, ns := range ex.Namespaces {
			ns.Name = un.Namespace(ns.Name)
			if err := ns.Validate(); err != nil {
				return errf(CodeInvalid, "namespace %q: %s", ns.Name, err.Error())
			}
			if _, ok := existing[ns.Name]; ok {
				continue
			}
			existing[ns.Name] = &ns
			if _, err := insertNamespace(ctx, tx, userID, ns); err != nil {
				return err
			}
			res.Namespaces++
		}
		for _, t := range ex.Tags {
			name, err := tags.Normalize(un.Tag(t.Name))
			if err != nil {
				return errf(CodeInvalid, "%s", err.Error())
			}
			id, err := ensureTag(ctx, tx, userID, name)
			if err != nil {
				return err
			}
			if t.Color != nil && !validColor(*t.Color) {
				t.Color = nil
			}
			if _, err := tx.ExecContext(ctx, "UPDATE tags SET color = COALESCE(?, color), pinned = ?, position = ? WHERE id = ?",
				t.Color, t.Pinned, t.Position, id); err != nil {
				return err
			}
		}
		for _, t := range ex.Tasks {
			title, err := validateTitle(t.Title)
			if err != nil {
				return err
			}
			if err := validateDue(t.DueDate); err != nil {
				return err
			}
			set, err := tags.NormalizeAll(t.Tags)
			if err != nil {
				return errf(CodeInvalid, "%s", err.Error())
			}
			var id int64
			if err := tx.QueryRowContext(ctx, `INSERT INTO tasks (user_id, title, notes, due_date, remind_at, reminded_at, ended_at, deleted_at, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`, userID, title, t.Notes, t.DueDate, tsOrNil(t.RemindAt), tsOrNil(t.RemindedAt),
				tsOrNil(t.EndedAt), tsOrNil(t.DeletedAt), ts(t.CreatedAt), ts(t.UpdatedAt)).Scan(&id); err != nil {
				return err
			}
			for i, n := range set {
				set[i] = un.Tag(n)
			}
			if err := setTaskTags(ctx, tx, userID, id, set); err != nil {
				return err
			}
			if t.ID != 0 {
				newID[t.ID] = id
			}
			for _, e := range t.Entries {
				if e.StoppedAt != nil && !e.StoppedAt.After(e.StartedAt) {
					continue
				}
				if _, err := tx.ExecContext(ctx, "INSERT INTO time_entries (user_id, task_id, started_at, stopped_at, note) VALUES (?, ?, ?, ?, ?)",
					userID, id, ts(e.StartedAt), tsOrNil(e.StoppedAt), e.Note); err != nil {
					if uniqueViolation(err) {
						return errf(CodeInvalid, "task %q has several running timers", t.Title)
					}
					return err
				}
				res.Entries++
			}
			res.Tasks++
		}
		if err := importRelations(ctx, tx, ex.Tasks, newID); err != nil {
			return err
		}
		return s.recomputeEnded(ctx, tx, userID, nil)
	})
	if err != nil {
		return nil, err
	}
	s.publish(userID, "tasks", "tags", "timers", "namespaces")
	return res, nil
}

// importUnreserver picks the renames for reserved namespaces, avoiding tag
// roots and namespace names in the account and in the export.
func importUnreserver(ctx context.Context, tx *sql.Tx, userID int64, existing tags.Rules, ex *Export) (quickadd.Unreserver, error) {
	used := map[string]bool{}
	for name := range existing {
		used[name] = true
	}
	rows, err := tx.QueryContext(ctx, "SELECT name FROM tags WHERE user_id = ?", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		used[quickadd.TagRoot(name)] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	addTag := func(name string) {
		// Invalid names are rejected later, when the tag is imported.
		if n, err := tags.Normalize(name); err == nil {
			used[quickadd.TagRoot(n)] = true
		}
	}
	for _, ns := range ex.Namespaces {
		used[strings.ToLower(ns.Name)] = true
	}
	for _, t := range ex.Tags {
		addTag(t.Name)
	}
	for _, t := range ex.Tasks {
		for _, name := range t.Tags {
			addTag(name)
		}
	}
	return quickadd.NewUnreserver(func(name string) bool { return used[name] }), nil
}

// importRelations links imported tasks as the export did. Links to tasks
// missing from the export are dropped, and so is a parent that is itself a
// subtask, keeping subtasks one level deep.
func importRelations(ctx context.Context, tx *sql.Tx, tasks []ExportTask, newID map[int64]int64) error {
	isChild := map[int64]bool{}
	trashed := map[int64]bool{}
	for _, t := range tasks {
		trashed[t.ID] = t.DeletedAt != nil
		if t.ParentID != nil {
			if _, ok := newID[*t.ParentID]; ok {
				isChild[t.ID] = true
			}
		}
	}
	for _, t := range tasks {
		id, ok := newID[t.ID]
		if !ok {
			continue
		}
		if t.ParentID != nil {
			if p, ok := newID[*t.ParentID]; ok && !isChild[*t.ParentID] {
				var with *int64
				if t.DeletedAt != nil && trashed[*t.ParentID] && t.DeletedWith != nil && *t.DeletedWith == *t.ParentID {
					with = &p
				}
				if _, err := tx.ExecContext(ctx, "UPDATE tasks SET parent_id = ?, deleted_with = ? WHERE id = ?", p, with, id); err != nil {
					return err
				}
			}
		}
		for _, b := range t.BlocksIDs {
			if to, ok := newID[b]; ok && to != id {
				if err := linkBlock(ctx, tx, id, to); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
