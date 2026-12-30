// Package mcp exposes Kala to MCP clients (e.g. Claude) over Streamable HTTP.
// Every request carries a personal access token; the API layer authenticates
// it and this package builds a server bound to that user.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"kala/internal/auth"
	"kala/internal/service"
)

const instructions = `Kala is a task manager where projects, status and priority are all tags.

Tags are colon-separated paths: project:kala:api, status:open, priority:high, client:acme.
Namespaces such as status and priority are exclusive (one value per task); adding
status:closed replaces status:open and ends the task. A task has ended (ended_at is set)
while it carries a terminal value or a sub-value of one: with the default namespaces,
status:closed or status:cancelled. The value is the first segment
after the namespace (client:acme:ops counts as acme). An exclusive namespace accepts only
its listed values, or any value when none are listed (see list_namespaces).

Filter language (search_tasks, time_report): space-separated terms, all must match.
  project:kala        tag or any descendant      -project:     no project tag (inbox)
  project:a,b         either                     #urgent       tag without namespace
  status:pending      tasks with that status     -status:closed,cancelled  open tasks (defaults)
  timer:running       a timer is running         remind:pending  reminder not acknowledged yet
  due:today|tomorrow|overdue|week|none|any  due:<=fri  due:2026-11-01
  remind:today|due    ended:today|week|>=2026-10-01   "some words"  free text in title/notes
  parent:12|none      subtasks of 12, or top-level   blocked:yes  has a blocker that hasn't ended
  blocks:12           tasks blocking 12              blockedby:12  tasks that 12 blocks
  subtasks:open|any   has open (or any) subtasks
  Tasks default to newest first (sort:-created).
  sort:priority,due,-created   (also ended, tracked, activity, or a namespace name)
  Prefix a term with - to negate it. There is no is: term. For open tasks pass
  open_only: true to search_tasks; it follows the user's terminal values even when they
  differ from the defaults.

Quick-add syntax (create_task.quick, update_task.quick, start_timer_new_task.quick):
  Write report #client:acme @kala !high due:fri remind:thu 9:00
  #tag, @project, !priority (or !1, !2… in the priority namespace's order),
  due:<date>, remind:<date> [HH:MM] | remind:HH:MM | remind:+30m | remind:+2h
  spent:<45m|2h|1h30m> [HH:MM] logs time already spent, ending now or starting at HH:MM today
  (not with start_timer_new_task).
  due:, remind: and spent: may appear once each. On update_task the line's words replace the
  title, its tags are added, its dates are set and spent: is logged; a line with only tokens
  (e.g. "spent:1h 9:00") keeps the title.
  Dates: today, tomorrow, yesterday, mon..sun (today or the next one), +3d, +2w,
  nwd (next working day), YYYY-MM-DD.
  Relations take task ids: parent:12 (once; parent:none unparents on update_task),
  blocks:12,15 and blockedby:12 (repeatable; -blocks:12 / -blockedby:12 unlink on update_task).
  parent:, blocks:, blockedby:, blocked: and subtasks: are reserved and can't be tag namespaces.

Relations: a task has at most one parent, one level deep (a subtask can't have subtasks).
A new subtask inherits its parent's project unless it names one. Tasks report parent,
subtasks {open,total}, blocks, blocked_by and blocked (a blocker that hasn't ended).
Blocking is informational: blocked tasks can still be worked on and closed. Closing a parent
leaves its subtasks open unless close_task gets cascade: true. Deleting a parent moves its
subtasks to the trash with it, and restoring the parent restores them.`

// Handler returns the Streamable HTTP handler. Requests must already carry
// the authenticated user in their context.
func Handler(svc *service.Service) http.Handler {
	cache := mcp.NewSchemaCache()
	return mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		uid := auth.UserID(r.Context())
		if uid == 0 {
			return nil
		}
		srv := mcp.NewServer(&mcp.Implementation{Name: "kala", Version: "0.1.0"},
			&mcp.ServerOptions{Instructions: instructions, SchemaCache: cache})
		register(srv, &tools{svc: svc, uid: uid})
		return srv
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true})
}

type tools struct {
	svc *service.Service
	uid int64
}

func result(v any, err error) (*mcp.CallToolResult, any, error) {
	res := &mcp.CallToolResult{}
	if err != nil {
		res.SetError(err)
		return res, nil, nil
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	res.Content = []mcp.Content{&mcp.TextContent{Text: string(b)}}
	return res, nil, nil
}

type (
	idArg struct {
		ID int64 `json:"id" jsonschema:"task id"`
	}
	searchArgs struct {
		Query    string `json:"query,omitempty" jsonschema:"filter expression; empty lists everything not deleted"`
		Limit    int    `json:"limit,omitempty" jsonschema:"maximum number of tasks (default 100)"`
		OpenOnly bool   `json:"open_only,omitempty" jsonschema:"only tasks that have not ended (no terminal value)"`
	}
	createArgs struct {
		Quick     string   `json:"quick,omitempty" jsonschema:"quick-add line; parsed for title, tags and dates"`
		Title     string   `json:"title,omitempty" jsonschema:"title (overrides the one parsed from quick)"`
		Notes     string   `json:"notes,omitempty" jsonschema:"Markdown notes"`
		Tags      []string `json:"tags,omitempty" jsonschema:"extra tags"`
		DueDate   string   `json:"due_date,omitempty" jsonschema:"due date YYYY-MM-DD"`
		RemindAt  string   `json:"remind_at,omitempty" jsonschema:"reminder instant, RFC 3339"`
		ParentID  int64    `json:"parent_id,omitempty" jsonschema:"make the task a subtask of this task"`
		Blocks    []int64  `json:"blocks,omitempty" jsonschema:"ids of tasks this task blocks"`
		BlockedBy []int64  `json:"blocked_by,omitempty" jsonschema:"ids of tasks blocking this task"`
	}
	updateArgs struct {
		ID        int64   `json:"id" jsonschema:"task id"`
		Quick     string  `json:"quick,omitempty" jsonschema:"quick-add line: its words become the title, its tags are added, its dates set"`
		Title     *string `json:"title,omitempty" jsonschema:"title (overrides the one parsed from quick)"`
		Notes     *string `json:"notes,omitempty" jsonschema:"Markdown notes (replaces existing)"`
		DueDate   *string `json:"due_date,omitempty" jsonschema:"YYYY-MM-DD, or empty string to clear"`
		RemindAt  *string `json:"remind_at,omitempty" jsonschema:"RFC 3339 instant, or empty string to clear"`
		ParentID  *int64  `json:"parent_id,omitempty" jsonschema:"make the task a subtask of this task, or 0 to make it top-level"`
		Blocks    []int64 `json:"blocks,omitempty" jsonschema:"ids of tasks this task now also blocks"`
		BlockedBy []int64 `json:"blocked_by,omitempty" jsonschema:"ids of tasks that now also block this task"`
	}
	closeArgs struct {
		ID      int64 `json:"id" jsonschema:"task id"`
		Cascade bool  `json:"cascade,omitempty" jsonschema:"also close the task's open subtasks"`
	}
	linkArgs struct {
		TaskID  int64  `json:"task_id"`
		Kind    string `json:"kind" jsonschema:"parent: task_id becomes a subtask of other_id; blocks: task_id blocks other_id"`
		OtherID int64  `json:"other_id,omitempty" jsonschema:"the other task (not needed to unlink a parent)"`
	}
	tagArgs struct {
		ID   int64    `json:"id" jsonschema:"task id"`
		Tags []string `json:"tags"`
	}
	timerArgs struct {
		TaskID int64 `json:"task_id"`
	}
	quickArgs struct {
		Quick string `json:"quick" jsonschema:"quick-add line for the new task"`
	}
	rangeArgs struct {
		From   string `json:"from,omitempty" jsonschema:"RFC 3339 start (default 7 days ago)"`
		To     string `json:"to,omitempty" jsonschema:"RFC 3339 end (default 24 hours from now)"`
		TaskID int64  `json:"task_id,omitempty"`
		Query  string `json:"query,omitempty" jsonschema:"filter expression applied to the entries' tasks"`
	}
	reportArgs struct {
		rangeArgs
		Group string `json:"group,omitempty" jsonschema:"day, task, tag or a namespace name such as project (default day)"`
	}
	renameArgs struct {
		From    string `json:"from"`
		To      string `json:"to"`
		Confirm bool   `json:"confirm,omitempty" jsonschema:"apply the rename; false only previews it"`
	}
	noArgs struct{}
)

func (a rangeArgs) filter(now time.Time) (service.EntryFilter, error) {
	f := service.EntryFilter{TaskID: a.TaskID, Query: a.Query}
	f.From, f.To = service.DefaultEntryRange(now)
	var err error
	if a.From != "" {
		if f.From, err = time.Parse(time.RFC3339, a.From); err != nil {
			return f, err
		}
	}
	if a.To != "" {
		if f.To, err = time.Parse(time.RFC3339, a.To); err != nil {
			return f, err
		}
	}
	return f, nil
}

func parseInstant(s string) (*time.Time, error) {
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	return &t, err
}

func (a linkArgs) patch(link bool) (service.TaskPatch, error) {
	var p service.TaskPatch
	switch a.Kind {
	case "parent":
		if link {
			p.ParentID = service.Some(a.OtherID)
		} else {
			p.ParentID = service.Optional[int64]{Set: true, Null: true}
		}
	case "blocks":
		if a.OtherID == 0 {
			return p, errors.New("other_id is required")
		}
		if link {
			p.AddBlocks = []int64{a.OtherID}
		} else {
			p.RemoveBlocks = []int64{a.OtherID}
		}
	default:
		return p, fmt.Errorf("unknown kind %q (use parent or blocks)", a.Kind)
	}
	return p, nil
}

// closeNote warns about subtasks left open by closing a task, and hints at
// closing the parent once its last subtask is closed.
func (t *tools) closeNote(ctx context.Context, task *service.Task) string {
	if n := task.Subtasks.Open; n > 0 {
		return fmt.Sprintf("Note: %d subtask(s) are still open; call close_task with cascade: true to close them too.", n)
	}
	if task.Parent == nil || task.Parent.Ended {
		return ""
	}
	parent, err := t.svc.Task(ctx, t.uid, task.Parent.ID)
	if err != nil || parent.Subtasks.Open > 0 {
		return ""
	}
	return fmt.Sprintf("Hint: all subtasks of task %d %q are now done; it may be ready to close.", parent.ID, parent.Title)
}

func ro(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true}
}

func destructive(title string) *mcp.ToolAnnotations {
	yes := true
	return &mcp.ToolAnnotations{Title: title, DestructiveHint: &yes}
}

func register(srv *mcp.Server, t *tools) {
	mcp.AddTool(srv, &mcp.Tool{Name: "search_tasks", Description: "Search tasks with the filter language.", Annotations: ro("Search tasks")},
		func(ctx context.Context, _ *mcp.CallToolRequest, a searchArgs) (*mcp.CallToolResult, any, error) {
			if a.Limit == 0 {
				a.Limit = 100
			}
			return result(t.svc.Tasks(ctx, t.uid, service.ListOptions{Query: a.Query, Limit: a.Limit, OpenOnly: a.OpenOnly}))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "get_task", Description: "Get one task by id.", Annotations: ro("Get task")},
		func(ctx context.Context, _ *mcp.CallToolRequest, a idArg) (*mcp.CallToolResult, any, error) {
			return result(t.svc.Task(ctx, t.uid, a.ID))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "create_task", Description: "Create a task, preferably from a quick-add line."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a createArgs) (*mcp.CallToolResult, any, error) {
			in := service.TaskInput{Quick: a.Quick, Title: a.Title, Notes: a.Notes, Tags: a.Tags, Blocks: a.Blocks, BlockedBy: a.BlockedBy}
			if a.ParentID != 0 {
				in.ParentID = &a.ParentID
			}
			if a.DueDate != "" {
				in.DueDate = &a.DueDate
			}
			ra, err := parseInstant(a.RemindAt)
			if err != nil {
				return result(nil, err)
			}
			in.RemindAt = ra
			return result(t.svc.CreateTask(ctx, t.uid, in))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "update_task", Description: "Update a task's title, notes, due date or reminder, directly or from a quick-add line. Use add_tags/remove_tags to edit tags."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a updateArgs) (*mcp.CallToolResult, any, error) {
			p := service.TaskPatch{Quick: a.Quick, AddBlocks: a.Blocks, AddBlockedBy: a.BlockedBy}
			if a.ParentID != nil {
				p.ParentID = service.Optional[int64]{Set: true, Null: *a.ParentID == 0, Value: *a.ParentID}
			}
			if a.Title != nil {
				p.Title = service.Some(*a.Title)
			}
			if a.Notes != nil {
				p.Notes = service.Some(*a.Notes)
			}
			if a.DueDate != nil {
				p.DueDate = service.Optional[string]{Set: true, Null: *a.DueDate == "", Value: *a.DueDate}
			}
			if a.RemindAt != nil {
				ra, err := parseInstant(*a.RemindAt)
				if err != nil {
					return result(nil, err)
				}
				p.RemindAt = service.Optional[time.Time]{Set: true, Null: ra == nil}
				if ra != nil {
					p.RemindAt.Value = *ra
				}
			}
			return result(t.svc.UpdateTask(ctx, t.uid, a.ID, p))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "add_tags", Description: "Add tags to a task. Exclusive namespaces (status, priority) replace the previous value."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a tagArgs) (*mcp.CallToolResult, any, error) {
			return result(t.svc.UpdateTask(ctx, t.uid, a.ID, service.TaskPatch{AddTags: a.Tags}))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "remove_tags", Description: "Remove tags from a task."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a tagArgs) (*mcp.CallToolResult, any, error) {
			return result(t.svc.UpdateTask(ctx, t.uid, a.ID, service.TaskPatch{RemoveTags: a.Tags}))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "close_task", Description: "Close a task (sets its terminal status and stops its timer). " +
		"Its open subtasks stay open unless cascade is true."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a closeArgs) (*mcp.CallToolResult, any, error) {
			task, err := t.svc.UpdateTask(ctx, t.uid, a.ID, service.TaskPatch{Closed: service.Some(true), CloseCascade: a.Cascade})
			res, _, rerr := result(task, err)
			if err != nil || rerr != nil {
				return res, nil, rerr
			}
			if note := t.closeNote(ctx, task); note != "" {
				res.Content = append(res.Content, &mcp.TextContent{Text: note})
			}
			return res, nil, nil
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "reopen_task", Description: "Reopen an ended task (closed, cancelled or any terminal status)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a idArg) (*mcp.CallToolResult, any, error) {
			return result(t.svc.UpdateTask(ctx, t.uid, a.ID, service.TaskPatch{Closed: service.Some(false)}))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "link_tasks", Description: "Link two tasks: make task_id a subtask of other_id (kind parent), or record that task_id blocks other_id (kind blocks)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a linkArgs) (*mcp.CallToolResult, any, error) {
			p, err := a.patch(true)
			if err != nil {
				return result(nil, err)
			}
			return result(t.svc.UpdateTask(ctx, t.uid, a.TaskID, p))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "unlink_tasks", Description: "Remove a link: make task_id top-level (kind parent), or record that task_id no longer blocks other_id (kind blocks)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a linkArgs) (*mcp.CallToolResult, any, error) {
			p, err := a.patch(false)
			if err != nil {
				return result(nil, err)
			}
			return result(t.svc.UpdateTask(ctx, t.uid, a.TaskID, p))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "delete_task", Description: "Move a task to the trash (restorable for 30 days). Its subtasks go to the trash with it.", Annotations: destructive("Delete task")},
		func(ctx context.Context, _ *mcp.CallToolRequest, a idArg) (*mcp.CallToolResult, any, error) {
			return result(map[string]bool{"deleted": true}, t.svc.DeleteTask(ctx, t.uid, a.ID))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "restore_task", Description: "Restore a task from the trash."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a idArg) (*mcp.CallToolResult, any, error) {
			return result(t.svc.RestoreTask(ctx, t.uid, a.ID))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "start_timer", Description: "Start tracking time on a task (reopens it if it has ended). Several timers can run at once."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a timerArgs) (*mcp.CallToolResult, any, error) {
			return result(t.svc.StartTimer(ctx, t.uid, a.TaskID))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "start_timer_new_task", Description: "Create a task from a quick-add line and start its timer."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a quickArgs) (*mcp.CallToolResult, any, error) {
			return result(t.svc.StartTimerNewTask(ctx, t.uid, service.TaskInput{Quick: a.Quick}))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "stop_timer", Description: "Stop the running timer of a task."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a timerArgs) (*mcp.CallToolResult, any, error) {
			return result(t.svc.StopTimer(ctx, t.uid, a.TaskID))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "list_active_timers", Description: "List running timers.", Annotations: ro("Active timers")},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, any, error) {
			return result(t.svc.ActiveTimers(ctx, t.uid))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "list_time_entries", Description: "List time entries overlapping a range.", Annotations: ro("Time entries")},
		func(ctx context.Context, _ *mcp.CallToolRequest, a rangeArgs) (*mcp.CallToolResult, any, error) {
			f, err := a.filter(t.svc.Now())
			if err != nil {
				return result(nil, err)
			}
			return result(t.svc.TimeEntries(ctx, t.uid, f))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "delete_time_entry", Description: "Permanently delete a time entry.", Annotations: destructive("Delete time entry")},
		func(ctx context.Context, _ *mcp.CallToolRequest, a idArg) (*mcp.CallToolResult, any, error) {
			return result(map[string]bool{"deleted": true}, t.svc.DeleteTimeEntry(ctx, t.uid, a.ID))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "time_report", Description: "Total tracked time grouped by day, task, tag or namespace.", Annotations: ro("Time report")},
		func(ctx context.Context, _ *mcp.CallToolRequest, a reportArgs) (*mcp.CallToolResult, any, error) {
			f, err := a.filter(t.svc.Now())
			if err != nil {
				return result(nil, err)
			}
			return result(t.svc.TimeReport(ctx, t.uid, f, a.Group))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "list_tags", Description: "List all tags with open/total task counts.", Annotations: ro("List tags")},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, any, error) {
			return result(t.svc.Tags(ctx, t.uid))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "rename_tag", Description: "Rename a tag and its whole subtree, merging into existing tags. Preview first, then call again with confirm=true."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a renameArgs) (*mcp.CallToolResult, any, error) {
			return result(t.svc.RenameTag(ctx, t.uid, service.RenameInput{From: a.From, To: a.To, Confirm: a.Confirm}))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "list_namespaces", Description: "List namespace definitions (values, exclusivity, defaults, terminal values).", Annotations: ro("Namespaces")},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, any, error) {
			return result(t.svc.Namespaces(ctx, t.uid))
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "today_briefing", Description: "Today's briefing (overdue, due today, reminders) and wrap-up (open due tasks, next working day, running timers).", Annotations: ro("Today")},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, any, error) {
			b, err := t.svc.Briefing(ctx, t.uid)
			if err != nil {
				return result(nil, err)
			}
			w, err := t.svc.Wrapup(ctx, t.uid)
			return result(map[string]any{"briefing": b, "wrapup": w}, err)
		})
}
