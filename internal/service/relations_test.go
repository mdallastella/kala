package service_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"kala/internal/service"
	"kala/internal/tags"
)

func ids(refs []service.TaskRef) []int64 {
	out := []int64{}
	for _, r := range refs {
		out = append(out, r.ID)
	}
	return out
}

func get(t *testing.T, s *service.Service, uid, id int64) *service.Task {
	t.Helper()
	task, err := s.Task(context.Background(), uid, id)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func TestSubtasks(t *testing.T) {
	s, c := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	parent := mustCreate(t, s, uid, service.TaskInput{Quick: "Release @kala"})
	child := mustCreate(t, s, uid, service.TaskInput{Quick: "Write notes parent:" + itoa(parent.ID)})
	if child.ParentID == nil || *child.ParentID != parent.ID || child.Parent == nil || child.Parent.Title != "Release" {
		t.Fatalf("child = %+v", child)
	}
	if !slices.Contains(child.Tags, "project:kala") {
		t.Errorf("subtask should inherit the project, got %v", child.Tags)
	}
	own := mustCreate(t, s, uid, service.TaskInput{Quick: "Other @web parent:" + itoa(parent.ID)})
	if slices.Contains(own.Tags, "project:kala") {
		t.Errorf("a subtask naming a project keeps its own, got %v", own.Tags)
	}

	// One level only, in both directions.
	if _, err := s.CreateTask(ctx, uid, service.TaskInput{Quick: "deep parent:" + itoa(child.ID)}); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("subtask of a subtask: want invalid, got %v", err)
	}
	top := mustCreate(t, s, uid, service.TaskInput{Title: "Top"})
	if _, err := s.UpdateTask(ctx, uid, parent.ID, service.TaskPatch{ParentID: service.Some(top.ID)}); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("parent becoming a subtask: want invalid, got %v", err)
	}
	if _, err := s.UpdateTask(ctx, uid, top.ID, service.TaskPatch{ParentID: service.Some(top.ID)}); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("own parent: want invalid, got %v", err)
	}
	other := register(t, s, "b@example.com")
	foreign := mustCreate(t, s, other, service.TaskInput{Title: "Theirs"})
	if _, err := s.UpdateTask(ctx, uid, top.ID, service.TaskPatch{ParentID: service.Some(foreign.ID)}); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("foreign parent: want invalid, got %v", err)
	}

	// Counts and time rollup.
	if _, err := s.UpdateTask(ctx, uid, child.ID, service.TaskPatch{Quick: "spent:30m"}); err != nil {
		t.Fatal(err)
	}
	p := get(t, s, uid, parent.ID)
	if p.Subtasks != (service.SubtaskCount{Open: 2, Total: 2}) || p.SubtasksTrackedSeconds != 1800 {
		t.Errorf("parent counts = %+v, %d", p.Subtasks, p.SubtasksTrackedSeconds)
	}

	// Unparent with an edit line, then re-parent.
	if u, err := s.UpdateTask(ctx, uid, own.ID, service.TaskPatch{Quick: "parent:none"}); err != nil || u.ParentID != nil {
		t.Fatalf("unparent: %v %+v", err, u)
	}
	if _, err := s.UpdateTask(ctx, uid, own.ID, service.TaskPatch{ParentID: service.Some(parent.ID)}); err != nil {
		t.Fatal(err)
	}

	// Plain close leaves subtasks open; cascade closes them.
	if _, err := s.UpdateTask(ctx, uid, parent.ID, service.TaskPatch{Closed: service.Some(true)}); err != nil {
		t.Fatal(err)
	}
	if p := get(t, s, uid, parent.ID); p.EndedAt == nil || p.Subtasks.Open != 2 {
		t.Errorf("plain close: %+v", p.Subtasks)
	}
	if _, err := s.UpdateTask(ctx, uid, parent.ID, service.TaskPatch{Closed: service.Some(false)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartTimer(ctx, uid, child.ID); err != nil {
		t.Fatal(err)
	}
	c.advance(time.Minute)
	if _, err := s.UpdateTask(ctx, uid, parent.ID, service.TaskPatch{Closed: service.Some(true), CloseCascade: true}); err != nil {
		t.Fatal(err)
	}
	if ch := get(t, s, uid, child.ID); ch.EndedAt == nil || ch.RunningSince != nil {
		t.Errorf("cascade close: child %+v", ch)
	}
	if p := get(t, s, uid, parent.ID); p.Subtasks.Open != 0 {
		t.Errorf("cascade close: %+v", p.Subtasks)
	}
	// Reopening the parent leaves the subtasks closed.
	if _, err := s.UpdateTask(ctx, uid, parent.ID, service.TaskPatch{Closed: service.Some(false)}); err != nil {
		t.Fatal(err)
	}
	if ch := get(t, s, uid, child.ID); ch.EndedAt == nil {
		t.Error("reopening a parent must not reopen subtasks")
	}

	// Filters.
	for q, want := range map[string][]string{
		"parent:" + itoa(parent.ID): {"Other", "Write notes"},
		"parent:none":               {"Release", "Top"},
		"subtasks:any":              {"Release"},
		"subtasks:open":             {},
	} {
		got, err := s.Tasks(ctx, uid, service.ListOptions{Query: q})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(titles(got), want) {
			t.Errorf("%s = %v, want %v", q, titles(got), want)
		}
	}
}

func TestSubtaskTrash(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	parent := mustCreate(t, s, uid, service.TaskInput{Title: "P"})
	a := mustCreate(t, s, uid, service.TaskInput{Title: "A", ParentID: &parent.ID})
	b := mustCreate(t, s, uid, service.TaskInput{Title: "B", ParentID: &parent.ID})

	// B went to the trash on its own: restoring the parent leaves it there.
	if err := s.DeleteTask(ctx, uid, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTask(ctx, uid, parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Task(ctx, uid, a.ID); err == nil {
		t.Error("subtask should go to the trash with its parent")
	}
	if _, err := s.RestoreTask(ctx, uid, parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Task(ctx, uid, a.ID); err != nil {
		t.Errorf("subtask should come back with its parent: %v", err)
	}
	if _, err := s.Task(ctx, uid, b.ID); err == nil {
		t.Error("a subtask trashed on its own stays in the trash")
	}
	// A trashed subtask still counts for the one-level rule.
	top := mustCreate(t, s, uid, service.TaskInput{Title: "Top"})
	if _, err := s.UpdateTask(ctx, uid, parent.ID, service.TaskPatch{ParentID: service.Some(top.ID)}); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("want invalid, got %v", err)
	}

	// Purging the parent purges the subtasks trashed with it.
	if err := s.DeleteTask(ctx, uid, parent.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.PurgeTask(ctx, uid, parent.ID); err != nil {
		t.Fatal(err)
	}
	trash, err := s.Tasks(ctx, uid, service.ListOptions{Deleted: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(titles(trash), []string{"B"}) {
		t.Errorf("trash = %v", titles(trash))
	}
	if bt, _ := s.RestoreTask(ctx, uid, b.ID); bt == nil || bt.ParentID != nil {
		t.Errorf("orphan should be top-level, got %+v", bt)
	}

	// Bulk delete and restore with parent and child both selected.
	p2 := mustCreate(t, s, uid, service.TaskInput{Title: "P2"})
	c2 := mustCreate(t, s, uid, service.TaskInput{Title: "C2", ParentID: &p2.ID})
	for _, op := range []string{service.BulkDelete, service.BulkRestore} {
		if err := s.Bulk(ctx, uid, service.BulkInput{IDs: []int64{c2.ID, p2.ID}, Op: op}); err != nil {
			t.Fatalf("%s: %v", op, err)
		}
	}
	if err := s.DeleteTask(ctx, uid, p2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RestoreTask(ctx, uid, p2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Task(ctx, uid, c2.ID); err != nil {
		t.Errorf("bulk delete should trash the child with its parent: %v", err)
	}
}

func TestBlocks(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	a := mustCreate(t, s, uid, service.TaskInput{Title: "A"})
	b := mustCreate(t, s, uid, service.TaskInput{Title: "B"})
	c := mustCreate(t, s, uid, service.TaskInput{Quick: "C blockedby:" + itoa(b.ID) + " blocks:" + itoa(a.ID)})
	if !slices.Equal(ids(c.BlockedBy), []int64{b.ID}) || !slices.Equal(ids(c.Blocks), []int64{a.ID}) || !c.Blocked {
		t.Fatalf("c = %+v", c)
	}
	if at := get(t, s, uid, a.ID); !at.Blocked || !slices.Equal(ids(at.BlockedBy), []int64{c.ID}) {
		t.Errorf("a = %+v", at)
	}
	// a -> b would close the cycle b -> c -> a.
	if _, err := s.UpdateTask(ctx, uid, a.ID, service.TaskPatch{AddBlocks: []int64{b.ID}}); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("cycle: want invalid, got %v", err)
	}
	if _, err := s.UpdateTask(ctx, uid, a.ID, service.TaskPatch{AddBlocks: []int64{a.ID}}); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("self: want invalid, got %v", err)
	}
	if _, err := s.CreateTask(ctx, uid, service.TaskInput{Quick: "x #blocks:1"}); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("reserved tag: want invalid, got %v", err)
	}
	if _, err := s.UpdateTask(ctx, uid, a.ID, service.TaskPatch{AddTags: []string{"blocked:waiting"}}); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("reserved tag: want invalid, got %v", err)
	}
	if _, err := s.UpdateTask(ctx, uid, a.ID, service.TaskPatch{AddTags: []string{"parent"}}); err != nil {
		t.Errorf("a bare tag named parent is fine: %v", err)
	}
	if _, err := s.RenameTag(ctx, uid, service.RenameInput{From: "parent", To: "blocks:x", Confirm: true}); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("rename into a reserved key: want invalid, got %v", err)
	}
	if _, err := s.CreateNamespace(ctx, uid, tags.Namespace{Name: "subtasks"}); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("reserved namespace: want invalid, got %v", err)
	}

	blocked := func() []string {
		got, err := s.Tasks(ctx, uid, service.ListOptions{Query: "blocked:yes"})
		if err != nil {
			t.Fatal(err)
		}
		return titles(got)
	}
	if got := blocked(); !slices.Equal(got, []string{"A", "C"}) {
		t.Errorf("blocked = %v", got)
	}
	// An ended or trashed blocker no longer blocks.
	if _, err := s.UpdateTask(ctx, uid, b.ID, service.TaskPatch{Closed: service.Some(true)}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTask(ctx, uid, c.ID); err != nil {
		t.Fatal(err)
	}
	if got := blocked(); len(got) != 0 {
		t.Errorf("blocked = %v", got)
	}
	if at := get(t, s, uid, a.ID); at.Blocked || len(at.BlockedBy) != 0 {
		t.Errorf("trashed blocker hidden: %+v", at)
	}
	if _, err := s.RestoreTask(ctx, uid, c.ID); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string][]string{
		"blocks:" + itoa(a.ID):    {"C"},
		"blockedby:" + itoa(b.ID): {"C"},
		"-blocked:yes":            {"B", "C"},
	} {
		got, err := s.Tasks(ctx, uid, service.ListOptions{Query: q})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(titles(got), want) {
			t.Errorf("%s = %v, want %v", q, titles(got), want)
		}
	}
	// Remove links with an edit line.
	u, err := s.UpdateTask(ctx, uid, c.ID, service.TaskPatch{Quick: "-blocks:" + itoa(a.ID) + " -blockedby:" + itoa(b.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if len(u.Blocks) != 0 || len(u.BlockedBy) != 0 {
		t.Errorf("after unlink: %+v", u)
	}
}

func TestRelationsExportImport(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	due := "2026-03-06"
	p := mustCreate(t, s, uid, service.TaskInput{Title: "P", DueDate: &due})
	child := mustCreate(t, s, uid, service.TaskInput{Title: "C"})
	attach := service.TaskPatch{ParentID: service.Some(p.ID), DueDate: service.Optional[string]{Set: true, Null: true}}
	if c, err := s.UpdateTask(ctx, uid, child.ID, attach); err != nil || c.DueDate != nil {
		t.Fatalf("explicit clear while attaching: %v %+v", err, c)
	}
	mustCreate(t, s, uid, service.TaskInput{Title: "B", Blocks: []int64{p.ID}})
	if err := s.DeleteTask(ctx, uid, p.ID); err != nil {
		t.Fatal(err)
	}
	ex, err := s.Export(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	other := register(t, s, "b@example.com")
	if _, err := s.Import(ctx, other, ex); err != nil {
		t.Fatal(err)
	}
	trash, err := s.Tasks(ctx, other, service.ListOptions{Deleted: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(titles(trash), []string{"C", "P"}) {
		t.Fatalf("trash = %v", titles(trash))
	}
	var np int64
	for _, x := range trash {
		if x.Title == "P" {
			np = x.ID
			if x.DueDate == nil || *x.DueDate != due {
				t.Error("import lost parent date")
			}
		} else if x.Title == "C" && x.DueDate != nil {
			t.Error("import added a date to an undated subtask")
		}
	}
	restored, err := s.RestoreTask(ctx, other, np)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Subtasks.Total != 1 || !restored.Blocked {
		t.Errorf("imported relations lost: %+v", restored)
	}
	for _, x := range trash {
		if x.Title == "C" && (x.DeletedWith == nil || *x.DeletedWith != np) {
			t.Errorf("C should be marked as trashed with P: %+v", x.DeletedWith)
		}
	}
}

func TestImportRenamesReservedTags(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	ex := &service.Export{
		Version:    service.ExportVersion,
		Namespaces: []tags.Namespace{{Name: "blocked"}},
		Tags:       []service.Tag{{Name: "parent:home"}},
		Tasks: []service.ExportTask{{
			Task:    service.Task{Title: "Old", Tags: []string{"parent:home", "blocked:waiting", "blocks"}, CreatedAt: start, UpdatedAt: start},
			Entries: []service.ExportEntry{},
		}},
	}
	if _, err := s.Import(ctx, uid, ex); err != nil {
		t.Fatal(err)
	}
	list, err := s.Tasks(ctx, uid, service.ListOptions{Query: "parent-tag:home"})
	if err != nil || len(list) != 1 {
		t.Fatalf("renamed tag: %v %v", err, list)
	}
	if want := []string{"blocked-tag:waiting", "blocks", "parent-tag:home"}; !slices.Equal(list[0].Tags, want) {
		t.Errorf("tags = %v, want %v", list[0].Tags, want)
	}
}

func TestImportRenamesReservedAvoidingCollisions(t *testing.T) {
	s, _ := newService(t)
	ctx := t.Context()
	uid := register(t, s, "collide@example.com")
	// The account already has a parent-tag namespace, and the export a bare
	// blocks-tag tag: renamed names must not merge into either.
	if _, err := s.CreateNamespace(ctx, uid, tags.Namespace{Name: "parent-tag"}); err != nil {
		t.Fatal(err)
	}
	ex := &service.Export{
		Version:    service.ExportVersion,
		Namespaces: []tags.Namespace{{Name: "parent", Exclusive: true}},
		Tasks: []service.ExportTask{{
			Task:    service.Task{Title: "Old", Tags: []string{"parent:home", "blocks:x", "blocks-tag"}, CreatedAt: start, UpdatedAt: start},
			Entries: []service.ExportEntry{},
		}},
	}
	if _, err := s.Import(ctx, uid, ex); err != nil {
		t.Fatal(err)
	}
	list, err := s.Tasks(ctx, uid, service.ListOptions{Query: "parent-tag-tag:home"})
	if err != nil || len(list) != 1 {
		t.Fatalf("renamed tag: %v %v", err, list)
	}
	if want := []string{"blocks-tag", "blocks-tag-tag:x", "parent-tag-tag:home"}; !slices.Equal(list[0].Tags, want) {
		t.Errorf("tags = %v, want %v", list[0].Tags, want)
	}
	nss, err := s.Namespaces(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, ns := range nss {
		names = append(names, ns.Name)
		if ns.Name == "parent-tag-tag" && !ns.Exclusive {
			t.Errorf("imported namespace lost its settings: %+v", ns)
		}
	}
	if !slices.Contains(names, "parent-tag-tag") || !slices.Contains(names, "parent-tag") {
		t.Errorf("namespaces = %v", names)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestBulkSetParent(t *testing.T) {
	s, _ := newService(t)
	ctx := t.Context()
	uid := register(t, s, "bulk@example.com")
	due, own := "2026-03-06", "2026-03-04"
	p := mustCreate(t, s, uid, service.TaskInput{Title: "parent", DueDate: &due})
	a := mustCreate(t, s, uid, service.TaskInput{Title: "first"})
	b := mustCreate(t, s, uid, service.TaskInput{Title: "second", DueDate: &own})
	in := service.BulkInput{IDs: []int64{a.ID, p.ID}, Op: service.BulkSetParent, ParentID: service.Some(p.ID)}
	if err := s.Bulk(ctx, uid, in); !service.IsCode(err, service.CodeInvalid) {
		t.Fatalf("self-parent: %v", err)
	}
	if get(t, s, uid, a.ID).ParentID != nil {
		t.Fatal("partial move")
	}
	in.IDs[1] = b.ID
	if err := s.Bulk(ctx, uid, in); err != nil {
		t.Fatal(err)
	}
	if get(t, s, uid, p.ID).Subtasks.Total != 2 {
		t.Fatal("missing children")
	}
	in.ParentID = service.Optional[int64]{Set: true, Null: true}
	if err := s.Bulk(ctx, uid, in); err != nil {
		t.Fatal(err)
	}
	if get(t, s, uid, p.ID).Subtasks.Total != 0 {
		t.Fatal("children still attached")
	}
	if got := get(t, s, uid, a.ID).DueDate; got == nil || *got != due {
		t.Error("undated task should keep its inherited date after detaching")
	}
	if got := get(t, s, uid, b.ID).DueDate; got == nil || *got != own {
		t.Error("dated task should keep its own date")
	}
}

func TestImportRelationIntegrity(t *testing.T) {
	s, _ := newService(t)
	ctx := t.Context()
	uid := register(t, s, "import@example.com")
	p := int64(1)
	now := time.Now()
	ex := service.Export{Version: service.ExportVersion, Tasks: []service.ExportTask{
		{Task: service.Task{ID: p, Title: "P"}, BlocksIDs: []int64{2}},
		{Task: service.Task{ID: 2, Title: "C", ParentID: &p, DeletedWith: &p, DeletedAt: &now}, BlocksIDs: []int64{p}},
	}}
	if _, err := s.Import(ctx, uid, &ex); !service.IsCode(err, service.CodeInvalid) {
		t.Fatalf("cycle through trash: %v", err)
	}
	ex.Tasks[1].BlocksIDs = nil
	if _, err := s.Import(ctx, uid, &ex); err != nil {
		t.Fatal(err)
	}
	live, err := s.Tasks(ctx, uid, service.ListOptions{})
	if err != nil || len(live) != 1 {
		t.Fatalf("expected one live task after rollback and retry: %v %v", live, err)
	}
	if err := s.PurgeTask(ctx, uid, live[0].ID); !errors.Is(err, service.ErrNotFound) {
		t.Fatalf("purge live parent: %v", err)
	}
	trash, err := s.Tasks(ctx, uid, service.ListOptions{Deleted: true})
	if err != nil || len(trash) != 1 || trash[0].DeletedWith != nil {
		t.Fatalf("expected independent trashed child: %v %v", trash, err)
	}
}

func TestSubtaskDueDates(t *testing.T) {
	s, _ := newService(t)
	ctx := t.Context()
	uid := register(t, s, "dates@example.com")
	first, next := "2026-03-06", "2026-03-13"
	reminder := time.Date(2026, 3, 5, 9, 0, 0, 0, time.UTC)
	parent := mustCreate(t, s, uid, service.TaskInput{Title: "Release", DueDate: &first})
	child := mustCreate(t, s, uid, service.TaskInput{Quick: "Notes parent:" + itoa(parent.ID), RemindAt: &reminder})
	own := mustCreate(t, s, uid, service.TaskInput{Title: "Review", ParentID: &parent.ID, DueDate: &next})
	done := mustCreate(t, s, uid, service.TaskInput{Title: "Done", ParentID: &parent.ID})
	trash := mustCreate(t, s, uid, service.TaskInput{Title: "Trash", ParentID: &parent.ID})
	check := func(id int64, want string) {
		t.Helper()
		got := get(t, s, uid, id).DueDate
		if got == nil && want != "" || got != nil && *got != want {
			t.Errorf("task %d: unexpected due date, want %q", id, want)
		}
	}
	update := func(id int64, patch service.TaskPatch) {
		t.Helper()
		if _, err := s.UpdateTask(ctx, uid, id, patch); err != nil {
			t.Fatal(err)
		}
	}
	check(child.ID, first)
	check(own.ID, next)
	update(child.ID, service.TaskPatch{DueDate: service.Optional[string]{Set: true, Null: true}})
	update(child.ID, service.TaskPatch{ParentID: service.Some(parent.ID)})
	check(child.ID, "")
	update(done.ID, service.TaskPatch{Closed: service.Some(true)})
	if err := s.DeleteTask(ctx, uid, trash.ID); err != nil {
		t.Fatal(err)
	}
	update(parent.ID, service.TaskPatch{DueDate: service.Some(first)})
	check(own.ID, next)
	update(own.ID, service.TaskPatch{DueDate: service.Some("2026-03-04")})
	check(parent.ID, first)
	check(own.ID, "2026-03-04")
	if err := s.Bulk(ctx, uid, service.BulkInput{IDs: []int64{parent.ID}, Op: service.BulkSetDue, DueDate: service.Some(next)}); err != nil {
		t.Fatal(err)
	}
	check(child.ID, next)
	check(own.ID, next)
	update(parent.ID, service.TaskPatch{DueDate: service.Optional[string]{Set: true, Null: true}})
	check(child.ID, "")
	check(own.ID, "")
	update(parent.ID, service.TaskPatch{DueDate: service.Some(next)})
	check(child.ID, next)
	check(done.ID, first)
	if _, err := s.RestoreTask(ctx, uid, trash.ID); err != nil {
		t.Fatal(err)
	}
	check(trash.ID, first)
	if got := get(t, s, uid, child.ID).RemindAt; got == nil || !got.Equal(reminder) {
		t.Errorf("reminder changed to %v", got)
	}
}
