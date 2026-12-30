package service_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kala/internal/events"
	"kala/internal/service"
	"kala/internal/store"
	"kala/internal/tags"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

// Wednesday 2026-10-21 10:00 in Europe/Rome.
var start = time.Date(2026, 10, 21, 8, 0, 0, 0, time.UTC)

func newService(t *testing.T) (*service.Service, *clock) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	c := &clock{t: start}
	return service.New(db, events.NewHub(), c.now), c
}

func register(t *testing.T, s *service.Service, email string) int64 {
	t.Helper()
	u, err := s.Register(context.Background(), email, "password123", "Europe/Rome", true)
	if err != nil {
		t.Fatal(err)
	}
	return u.ID
}

func mustCreate(t *testing.T, s *service.Service, uid int64, in service.TaskInput) *service.Task {
	t.Helper()
	task, err := s.CreateTask(context.Background(), uid, in)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func titles(ts []service.Task) []string {
	out := []string{}
	for _, t := range ts {
		out = append(out, t.Title)
	}
	slices.Sort(out)
	return out
}

func TestSignupGate(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	if _, err := s.Register(ctx, "a@example.com", "password123", "UTC", false); err != nil {
		t.Fatalf("first user must always register: %v", err)
	}
	if _, err := s.Register(ctx, "b@example.com", "password123", "UTC", false); !service.IsCode(err, service.CodeDenied) {
		t.Fatalf("want denied, got %v", err)
	}
	if _, err := s.Register(ctx, "a@example.com", "password123", "UTC", true); !service.IsCode(err, service.CodeConflict) {
		t.Fatalf("want conflict for duplicate email, got %v", err)
	}
}

func TestQuickAddAndNamespaces(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")

	task := mustCreate(t, s, uid, service.TaskInput{Quick: "Write report #client:acme @kala !1 due:fri remind:thu 9:30"})
	if task.Title != "Write report" {
		t.Errorf("title = %q", task.Title)
	}
	want := []string{"client:acme", "priority:high", "project:kala", "status:open"}
	if !slices.Equal(task.Tags, want) {
		t.Errorf("tags = %v, want %v", task.Tags, want)
	}
	if task.DueDate == nil || *task.DueDate != "2026-10-23" {
		t.Errorf("due = %v", task.DueDate)
	}
	if task.RemindAt == nil || !task.RemindAt.Equal(time.Date(2026, 10, 22, 7, 30, 0, 0, time.UTC)) {
		t.Errorf("remind = %v", task.RemindAt)
	}

	// Exclusive replacement and terminal status.
	task, err := s.UpdateTask(ctx, uid, task.ID, service.TaskPatch{AddTags: []string{"status:closed", "priority:low"}})
	if err != nil {
		t.Fatal(err)
	}
	want = []string{"client:acme", "priority:low", "project:kala", "status:closed"}
	if !slices.Equal(task.Tags, want) || task.EndedAt == nil {
		t.Fatalf("tags = %v closed = %v", task.Tags, task.EndedAt)
	}
	// Removing the status falls back to the default.
	task, err = s.UpdateTask(ctx, uid, task.ID, service.TaskPatch{RemoveTags: []string{"status:closed"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(task.Tags, "status:open") || task.EndedAt != nil {
		t.Fatalf("tags = %v closed = %v", task.Tags, task.EndedAt)
	}
	if _, err := s.UpdateTask(ctx, uid, task.ID, service.TaskPatch{AddTags: []string{"status:bogus"}}); !service.IsCode(err, service.CodeInvalid) {
		t.Fatalf("undefined exclusive value: want invalid, got %v", err)
	}
	if _, err := s.UpdateTask(ctx, uid, task.ID, service.TaskPatch{Tags: service.Some([]string{"status:open", "status:closed"})}); !service.IsCode(err, service.CodeInvalid) {
		t.Fatalf("two exclusive values: want invalid, got %v", err)
	}
}

func TestExclusiveNamespaceWithoutValues(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	exclusive := func() error {
		_, err := s.CreateNamespace(ctx, uid, tags.Namespace{Name: "client", Exclusive: true})
		return err
	}

	mustCreate(t, s, uid, service.TaskInput{Title: "sub-values", Tags: []string{"client:fimi", "client:fimi:ops"}})
	two := mustCreate(t, s, uid, service.TaskInput{Title: "two", Tags: []string{"client:fimi", "client:acme"}})
	if err := exclusive(); !service.IsCode(err, service.CodeConflict) {
		t.Fatalf("task with two clients: want conflict, got %v", err)
	}
	if _, err := s.UpdateTask(ctx, uid, two.ID, service.TaskPatch{RemoveTags: []string{"client:acme"}}); err != nil {
		t.Fatal(err)
	}
	bare := mustCreate(t, s, uid, service.TaskInput{Title: "bare", Tags: []string{"client"}})
	if err := exclusive(); !service.IsCode(err, service.CodeConflict) {
		t.Fatalf("task with a bare tag: want conflict, got %v", err)
	}
	if _, err := s.UpdateTask(ctx, uid, bare.ID, service.TaskPatch{RemoveTags: []string{"client"}}); err != nil {
		t.Fatal(err)
	}
	if err := exclusive(); err != nil {
		t.Fatal(err)
	}

	// Any value is accepted, and a new head replaces the old one.
	task, err := s.UpdateTask(ctx, uid, two.ID, service.TaskPatch{AddTags: []string{"client:newco"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(task.Tags, []string{"client:newco", "status:open"}) {
		t.Fatalf("tags = %v", task.Tags)
	}
}

func TestNamespaceNames(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")

	ns, err := s.CreateNamespace(ctx, uid, tags.Namespace{Name: " #Client", Exclusive: true, Default: "Acme", Values: []tags.Value{{Value: "Acme"}, {Value: "initech"}}})
	if err != nil {
		t.Fatal(err)
	}
	if ns.Name != "client" || ns.Default != "acme" || ns.Values[0].Value != "acme" {
		t.Fatalf("stored %+v, want it normalised", ns)
	}
	// The namespace applies to the lowercase tags tasks carry.
	if _, err := s.CreateTask(ctx, uid, service.TaskInput{Title: "t", Tags: []string{"client:other"}}); !service.IsCode(err, service.CodeInvalid) {
		t.Fatalf("undefined value of an exclusive namespace: want invalid, got %v", err)
	}
	if _, err := s.CreateNamespace(ctx, uid, tags.Namespace{Name: "CLIENT"}); !service.IsCode(err, service.CodeConflict) {
		t.Fatalf("same name in another case: want conflict, got %v", err)
	}
	for _, name := range []string{"Due", "a:b", "two words", ""} {
		if _, err := s.CreateNamespace(ctx, uid, tags.Namespace{Name: name}); !service.IsCode(err, service.CodeInvalid) {
			t.Errorf("namespace %q: want invalid, got %v", name, err)
		}
	}
}

func TestNullFields(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	task := mustCreate(t, s, uid, service.TaskInput{Title: "t", Notes: "n", Tags: []string{"status:closed", "x"}, DueDate: new("2026-10-30")})

	// null only clears the fields that can be empty.
	for _, body := range []string{`{"closed": null}`, `{"tags": null}`, `{"title": null}`, `{"notes": null}`} {
		var p service.TaskPatch
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateTask(ctx, uid, task.ID, p); !service.IsCode(err, service.CodeInvalid) {
			t.Errorf("%s: want invalid, got %v", body, err)
		}
	}
	got, err := s.Task(ctx, uid, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.EndedAt == nil || !slices.Equal(got.Tags, []string{"status:closed", "x"}) || got.Notes != "n" {
		t.Fatalf("rejected patches changed the task: %+v", got)
	}
	var p service.TaskPatch
	if err := json.Unmarshal([]byte(`{"due_date": null, "remind_at": null}`), &p); err != nil {
		t.Fatal(err)
	}
	if got, err = s.UpdateTask(ctx, uid, task.ID, p); err != nil || got.DueDate != nil {
		t.Fatalf("clearing the due date: %v %v", got, err)
	}

	var m service.TagMeta
	if err := json.Unmarshal([]byte(`{"name": "x", "pinned": null}`), &m); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTagMeta(ctx, uid, m); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("pinned null: want invalid, got %v", err)
	}

	entry, err := s.CreateTimeEntry(ctx, uid, service.EntryInput{TaskID: task.ID, StartedAt: service.Some(start.Add(-time.Hour)), StoppedAt: service.Some(start)})
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"started_at": null}`, `{"note": null}`, `{"stopped_at": null}`} {
		var in service.EntryInput
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateTimeEntry(ctx, uid, entry.ID, in); !service.IsCode(err, service.CodeInvalid) {
			t.Errorf("entry %s: want invalid, got %v", body, err)
		}
	}
}

func TestDayReportSplitsAtMidnight(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com") // Europe/Rome
	task := mustCreate(t, s, uid, service.TaskInput{Title: "t"})
	rome, _ := time.LoadLocation("Europe/Rome")
	from := time.Date(2026, 10, 19, 23, 0, 0, 0, rome)
	to := time.Date(2026, 10, 21, 2, 0, 0, 0, rome)
	if _, err := s.CreateTimeEntry(ctx, uid, service.EntryInput{TaskID: task.ID, StartedAt: service.Some(from), StoppedAt: service.Some(to)}); err != nil {
		t.Fatal(err)
	}
	rep, err := s.TimeReport(ctx, uid, service.EntryFilter{From: from.Add(-time.Hour), To: to.Add(time.Hour)}, "day")
	if err != nil {
		t.Fatal(err)
	}
	want := []service.ReportRow{
		{Key: "2026-10-19", Label: "2026-10-19", Seconds: 3600},
		{Key: "2026-10-20", Label: "2026-10-20", Seconds: 24 * 3600},
		{Key: "2026-10-21", Label: "2026-10-21", Seconds: 2 * 3600},
	}
	if !slices.Equal(rep.Rows, want) || rep.Total != 27*3600 {
		t.Fatalf("rows = %+v total = %d", rep.Rows, rep.Total)
	}
}

func TestLongTitle(t *testing.T) {
	s, _ := newService(t)
	uid := register(t, s, "a@example.com")
	ctx := context.Background()
	// The limit counts characters, as the importer's truncation does.
	if _, err := s.CreateTask(ctx, uid, service.TaskInput{Title: strings.Repeat("è", 500)}); err != nil {
		t.Fatalf("500 accented characters: %v", err)
	}
	if _, err := s.CreateTask(ctx, uid, service.TaskInput{Title: strings.Repeat("è", 501)}); !service.IsCode(err, service.CodeInvalid) {
		t.Fatalf("501 characters: want invalid, got %v", err)
	}
}

func TestReportCountsEveryEntry(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	// More one-minute entries than one listing returns.
	n := service.MaxEntries + 10
	from := start.Add(-time.Duration(n) * time.Hour)
	entries := make([]service.ExportEntry, n)
	for i := range entries {
		at, stop := from.Add(time.Duration(i)*time.Hour), from.Add(time.Duration(i)*time.Hour+time.Minute)
		entries[i] = service.ExportEntry{StartedAt: at, StoppedAt: &stop}
	}
	task := service.ExportTask{Entries: entries}
	task.Title, task.CreatedAt, task.UpdatedAt = "t", from, from
	if _, err := s.Import(ctx, uid, &service.Export{Version: service.ExportVersion, Tasks: []service.ExportTask{task}}); err != nil {
		t.Fatal(err)
	}
	f := service.EntryFilter{From: from, To: start}
	list, err := s.TimeEntries(ctx, uid, f)
	if err != nil || len(list) != service.MaxEntries {
		t.Fatalf("listing: %d entries, %v", len(list), err)
	}
	rep, err := s.TimeReport(ctx, uid, f, "task")
	if err != nil || rep.Total != int64(n)*60 {
		t.Fatalf("report total = %d, want %d (%v)", rep.Total, n*60, err)
	}
}

func TestTimers(t *testing.T) {
	s, c := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	a := mustCreate(t, s, uid, service.TaskInput{Title: "A"})
	b := mustCreate(t, s, uid, service.TaskInput{Title: "B", Tags: []string{"project:x"}})

	if _, err := s.StartTimer(ctx, uid, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartTimer(ctx, uid, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartTimer(ctx, uid, a.ID); !service.IsCode(err, service.CodeConflict) {
		t.Fatalf("second timer on same task: want conflict, got %v", err)
	}
	active, err := s.ActiveTimers(ctx, uid)
	if err != nil || len(active) != 2 {
		t.Fatalf("active = %v, %v", active, err)
	}

	c.advance(30 * time.Minute)
	closed, err := s.UpdateTask(ctx, uid, a.ID, service.TaskPatch{Closed: service.Some(true)})
	if err != nil {
		t.Fatal(err)
	}
	if closed.RunningSince != nil || closed.TrackedSeconds != 1800 {
		t.Fatalf("closing must stop the timer: running=%v tracked=%d", closed.RunningSince, closed.TrackedSeconds)
	}

	c.advance(30 * time.Minute)
	reopened, err := s.StartTimer(ctx, uid, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.EndedAt != nil || !slices.Contains(reopened.Tags, "status:open") {
		t.Fatalf("starting a timer must reopen: %+v", reopened)
	}
	c.advance(15 * time.Minute)
	if _, err := s.StopAllTimers(ctx, uid); err != nil {
		t.Fatal(err)
	}

	rep, err := s.TimeReport(ctx, uid, service.EntryFilter{From: start.Add(-time.Hour), To: c.t.Add(time.Hour)}, "project")
	if err != nil {
		t.Fatal(err)
	}
	// A: 30m + 15m, B: 75m.
	if rep.Total != 120*60 {
		t.Errorf("total = %d", rep.Total)
	}
	got := map[string]int64{}
	for _, r := range rep.Rows {
		got[r.Key] = r.Seconds
	}
	if got["project:x"] != 75*60 || got[service.NoValue] != 45*60 {
		t.Errorf("rows = %+v", rep.Rows)
	}

	// Deleted tasks disappear from reports.
	if err := s.DeleteTask(ctx, uid, b.ID); err != nil {
		t.Fatal(err)
	}
	rep, _ = s.TimeReport(ctx, uid, service.EntryFilter{From: start.Add(-time.Hour), To: c.t.Add(time.Hour)}, "day")
	if rep.Total != 45*60 {
		t.Errorf("total after delete = %d", rep.Total)
	}
}

func TestFilters(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	api := mustCreate(t, s, uid, service.TaskInput{Quick: "api work @kala:api due:today"})
	mustCreate(t, s, uid, service.TaskInput{Quick: "web work @kala:web due:yesterday !high"})
	mustCreate(t, s, uid, service.TaskInput{Quick: "other @infra due:+3d remind:+2h"})
	mustCreate(t, s, uid, service.TaskInput{Quick: "loose idea #someday"})
	done := mustCreate(t, s, uid, service.TaskInput{Quick: "finished @kala"})
	if _, err := s.UpdateTask(ctx, uid, done.ID, service.TaskPatch{Closed: service.Some(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartTimer(ctx, uid, api.ID); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		q    string
		want []string
	}{
		{"project:kala", []string{"api work", "finished", "web work"}},
		{"project:kala -status:closed,cancelled", []string{"api work", "web work"}},
		{"project:kala:api,infra", []string{"api work", "other"}},
		{"-project: -status:closed,cancelled", []string{"loose idea"}},
		{"#someday", []string{"loose idea"}},
		{"-status:closed,cancelled due:<=today", []string{"api work", "web work"}},
		{"due:overdue", []string{"web work"}},
		{"due:week", []string{"api work", "other"}},
		{"due:none -status:closed,cancelled", []string{"loose idea"}},
		{"priority:high", []string{"web work"}},
		{`"work"`, []string{"api work", "web work"}},
		{"-work -status:closed,cancelled", []string{"loose idea", "other"}},
		{"ended:today", []string{"finished"}},
		{"ended:<=today sort:-ended", []string{"finished"}},
		{"remind:pending", []string{"other"}},
		{"timer:running", []string{"api work"}},
		{"-timer:running project:kala", []string{"finished", "web work"}},
	}
	for _, tc := range cases {
		got, err := s.Tasks(ctx, uid, service.ListOptions{Query: tc.q})
		if err != nil {
			t.Errorf("%q: %v", tc.q, err)
			continue
		}
		if !slices.Equal(titles(got), tc.want) {
			t.Errorf("%q = %v, want %v", tc.q, titles(got), tc.want)
		}
	}

	sorted, err := s.Tasks(ctx, uid, service.ListOptions{Query: "-status:closed,cancelled sort:priority,due"})
	if err != nil {
		t.Fatal(err)
	}
	// "api work" has no priority tag but is due today, so it ranks as high.
	var order []string
	for _, task := range sorted {
		order = append(order, task.Title+"="+task.Priority)
		if want := !slices.Contains(task.Tags, "priority:"+task.Priority); task.PriorityDerived != want {
			t.Errorf("%s: derived = %v", task.Title, task.PriorityDerived)
		}
	}
	if want := []string{"web work=high", "api work=high", "other=medium", "loose idea=low"}; !slices.Equal(order, want) {
		t.Errorf("priority sort = %v, want %v", order, want)
	}
	if closed, _ := s.Task(ctx, uid, done.ID); closed.Priority != "" {
		t.Errorf("closed task priority = %q", closed.Priority)
	}
	for _, bad := range []string{"due:whenever", "is:open", "is:closed", "is:running", "-is:open", "closed:today", "timer:stopped", "sort:closed"} {
		if _, err := s.Tasks(ctx, uid, service.ListOptions{Query: bad}); !service.IsCode(err, service.CodeInvalid) {
			t.Errorf("%q: want invalid, got %v", bad, err)
		}
	}
	open, err := s.Tasks(ctx, uid, service.ListOptions{OpenOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"api work", "loose idea", "other", "web work"}; !slices.Equal(titles(open), want) {
		t.Errorf("open only = %v, want %v", titles(open), want)
	}
}

// TestEndedAndOpenQuery checks that every terminal value, its sub-values and
// terminal values outside status end a task, and that OpenQuery and OpenOnly
// agree with ended_at.
func TestEndedAndOpenQuery(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")

	q, err := s.OpenQuery(ctx, uid)
	if err != nil || q != "-status:closed,cancelled" {
		t.Fatalf("default open query = %q, %v", q, err)
	}

	won := mustCreate(t, s, uid, service.TaskInput{Title: "won"})
	if _, err := s.StartTimer(ctx, uid, won.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.UpdateTask(ctx, uid, won.ID, service.TaskPatch{AddTags: []string{"status:closed:won"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.EndedAt == nil || got.RunningSince != nil {
		t.Fatalf("status:closed:won: ended = %v running = %v", got.EndedAt, got.RunningSince)
	}
	if got, _ = s.UpdateTask(ctx, uid, won.ID, service.TaskPatch{AddTags: []string{"status:open"}}); got.EndedAt != nil {
		t.Fatal("status:open did not reopen")
	}
	if _, err := s.UpdateTask(ctx, uid, won.ID, service.TaskPatch{AddTags: []string{"status:closed:won"}}); err != nil {
		t.Fatal(err)
	}

	// A terminal value outside status, and a renamed status value.
	if _, err := s.CreateNamespace(ctx, uid, tags.Namespace{Name: "phase", Exclusive: true,
		Values: []tags.Value{{Value: "build"}, {Value: "shipped", Terminal: true}}}); err != nil {
		t.Fatal(err)
	}
	nss, err := s.Namespaces(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	for _, ns := range nss {
		if ns.Name != service.StatusNS {
			continue
		}
		for i := range ns.Values {
			if ns.Values[i].Value == "cancelled" {
				ns.Values[i].Value = "dropped"
			}
		}
		if _, err := s.UpdateNamespace(ctx, uid, ns.ID, ns); err != nil {
			t.Fatal(err)
		}
	}
	q, _ = s.OpenQuery(ctx, uid)
	if q != "-phase:shipped -status:closed,dropped" {
		t.Fatalf("open query = %q", q)
	}
	mustCreate(t, s, uid, service.TaskInput{Title: "building", Tags: []string{"phase:build"}})
	mustCreate(t, s, uid, service.TaskInput{Title: "shipped", Tags: []string{"phase:shipped"}})
	mustCreate(t, s, uid, service.TaskInput{Title: "dropped", Tags: []string{"status:dropped"}})
	mustCreate(t, s, uid, service.TaskInput{Title: "pending", Tags: []string{"status:pending"}})

	byQuery, err := s.Tasks(ctx, uid, service.ListOptions{Query: q + " sort:title"})
	if err != nil {
		t.Fatal(err)
	}
	byFlag, _ := s.Tasks(ctx, uid, service.ListOptions{Query: "sort:title", OpenOnly: true})
	want := []string{"building", "pending"}
	if !slices.Equal(titles(byQuery), want) || !slices.Equal(titles(byFlag), want) {
		t.Fatalf("open by query = %v, by flag = %v, want %v", titles(byQuery), titles(byFlag), want)
	}
	ended, _ := s.Tasks(ctx, uid, service.ListOptions{Query: "ended:today sort:title"})
	if want := []string{"dropped", "shipped", "won"}; !slices.Equal(titles(ended), want) {
		t.Fatalf("ended = %v, want %v", titles(ended), want)
	}
}

func TestIsolation(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	a := register(t, s, "a@example.com")
	b := register(t, s, "b@example.com")
	task := mustCreate(t, s, a, service.TaskInput{Title: "secret", Tags: []string{"project:x"}})
	if _, err := s.Task(ctx, b, task.ID); !service.IsCode(err, service.CodeNotFound) {
		t.Fatalf("want not found, got %v", err)
	}
	if _, err := s.UpdateTask(ctx, b, task.ID, service.TaskPatch{Title: service.Some("pwned")}); !service.IsCode(err, service.CodeNotFound) {
		t.Fatalf("want not found, got %v", err)
	}
	if _, err := s.StartTimer(ctx, b, task.ID); !service.IsCode(err, service.CodeNotFound) {
		t.Fatalf("want not found, got %v", err)
	}
	if err := s.DeleteTask(ctx, b, task.ID); !service.IsCode(err, service.CodeNotFound) {
		t.Fatalf("want not found, got %v", err)
	}
	list, _ := s.Tasks(ctx, b, service.ListOptions{})
	tagsB, _ := s.Tags(ctx, b)
	for _, tg := range tagsB {
		if tg.Name == "project:x" {
			t.Fatal("tags leaked across users")
		}
	}
	if len(list) != 0 {
		t.Fatalf("tasks leaked: %v", list)
	}
}

func TestRenameTag(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	t1 := mustCreate(t, s, uid, service.TaskInput{Title: "one", Tags: []string{"project:old:api"}})
	t2 := mustCreate(t, s, uid, service.TaskInput{Title: "two", Tags: []string{"project:old", "project:new"}})

	prev, err := s.RenameTag(ctx, uid, service.RenameInput{From: "project:old", To: "project:new"})
	if err != nil {
		t.Fatal(err)
	}
	if prev.Applied || len(prev.Renames) != 2 || !slices.Equal(prev.Merges, []string{"project:new"}) {
		t.Fatalf("preview = %+v", prev)
	}
	if _, err := s.RenameTag(ctx, uid, service.RenameInput{From: "project:old", To: "project:new", Confirm: true}); err != nil {
		t.Fatal(err)
	}
	got1, _ := s.Task(ctx, uid, t1.ID)
	got2, _ := s.Task(ctx, uid, t2.ID)
	if !slices.Contains(got1.Tags, "project:new:api") {
		t.Errorf("subtree not renamed: %v", got1.Tags)
	}
	if !slices.Equal(got2.Tags, []string{"project:new", "status:open"}) {
		t.Errorf("merge: %v", got2.Tags)
	}

	// Renaming into an exclusive namespace that would clash is refused.
	mustCreate(t, s, uid, service.TaskInput{Title: "three", Tags: []string{"wip"}})
	if _, err := s.RenameTag(ctx, uid, service.RenameInput{From: "wip", To: "status:pending", Confirm: true}); !service.IsCode(err, service.CodeConflict) {
		t.Fatalf("want conflict, got %v", err)
	}
}

func TestCleanupTags(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	used := mustCreate(t, s, uid, service.TaskInput{Title: "used", Tags: []string{"keep", "drop:me", "pinned", "colored", "status:pending"}})
	trashed := mustCreate(t, s, uid, service.TaskInput{Title: "trashed", Tags: []string{"in-trash"}})
	if err := s.DeleteTask(ctx, uid, trashed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateTask(ctx, uid, used.ID, service.TaskPatch{RemoveTags: []string{"drop:me", "pinned", "colored"}, AddTags: []string{"status:open"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTagMeta(ctx, uid, service.TagMeta{Name: "pinned", Pinned: service.Optional[bool]{Set: true, Value: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTagMeta(ctx, uid, service.TagMeta{Name: "colored", Color: service.Optional[string]{Set: true, Value: "#ff0000"}}); err != nil {
		t.Fatal(err)
	}

	prev, err := s.CleanupTags(ctx, uid, false)
	if err != nil {
		t.Fatal(err)
	}
	if prev.Applied || !slices.Equal(prev.Tags, []string{"drop:me"}) {
		t.Fatalf("preview = %+v", prev)
	}
	if all, _ := s.Tags(ctx, uid); !slices.ContainsFunc(all, func(g service.Tag) bool { return g.Name == "drop:me" }) {
		t.Fatal("preview deleted tags")
	}

	res, err := s.CleanupTags(ctx, uid, true)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Applied || !slices.Equal(res.Tags, prev.Tags) {
		t.Fatalf("cleanup = %+v", res)
	}
	all, _ := s.Tags(ctx, uid)
	names := []string{}
	for _, g := range all {
		names = append(names, g.Name)
	}
	// Unused namespace values (status:pending here) are kept.
	if slices.Contains(names, "drop:me") || !slices.Contains(names, "in-trash") || !slices.Contains(names, "pinned") || !slices.Contains(names, "status:pending") {
		t.Fatalf("tags after cleanup = %v", names)
	}
	if again, _ := s.CleanupTags(ctx, uid, true); len(again.Tags) != 0 || again.Applied {
		t.Fatalf("second cleanup = %+v", again)
	}
}

func TestTrashAndExport(t *testing.T) {
	s, c := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	task := mustCreate(t, s, uid, service.TaskInput{Title: "temp", Tags: []string{"project:x"}})
	if _, err := s.StartTimer(ctx, uid, task.ID); err != nil {
		t.Fatal(err)
	}
	c.advance(time.Hour)
	if err := s.DeleteTask(ctx, uid, task.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.Tasks(ctx, uid, service.ListOptions{}); len(list) != 0 {
		t.Fatal("deleted task still listed")
	}
	if trash, _ := s.Tasks(ctx, uid, service.ListOptions{Deleted: true}); len(trash) != 1 || trash[0].RunningSince != nil {
		t.Fatalf("trash = %+v", trash)
	}

	ex, err := s.Export(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	other := register(t, s, "b@example.com")
	res, err := s.Import(ctx, other, ex)
	if err != nil {
		t.Fatal(err)
	}
	if res.Tasks != 1 || res.Entries != 1 {
		t.Fatalf("import = %+v", res)
	}
	trash, _ := s.Tasks(ctx, other, service.ListOptions{Deleted: true})
	if len(trash) != 1 || trash[0].TrackedSeconds != 3600 || !slices.Contains(trash[0].Tags, "project:x") {
		t.Fatalf("imported trash = %+v", trash)
	}

	if _, err := s.RestoreTask(ctx, uid, task.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTask(ctx, uid, task.ID); err != nil {
		t.Fatal(err)
	}
	c.advance(service.TrashRetention + time.Hour)
	if err := s.PurgeExpired(ctx); err != nil {
		t.Fatal(err)
	}
	if trash, _ := s.Tasks(ctx, uid, service.ListOptions{Deleted: true}); len(trash) != 0 {
		t.Fatal("expired trash not purged")
	}
}

func TestRefreshRotation(t *testing.T) {
	s, c := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	tok, err := s.IssueRefresh(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.IssueRefresh(ctx, uid) // another device
	if err != nil {
		t.Fatal(err)
	}
	got, next, err := s.RotateRefresh(ctx, tok)
	if err != nil || got != uid {
		t.Fatalf("rotate: %v %v", got, err)
	}
	// A second tab presenting the same token moments later is a race, not
	// theft: it gets its own token and nothing is revoked.
	c.advance(2 * time.Second)
	got, sibling, err := s.RotateRefresh(ctx, tok)
	if err != nil || got != uid || sibling == "" || sibling == next {
		t.Fatalf("reuse within the grace window: %v %q %v", got, sibling, err)
	}
	if _, next, err = s.RotateRefresh(ctx, next); err != nil {
		t.Fatalf("first tab's token after the race: %v", err)
	}
	// Reusing it after the grace window revokes every session of the user.
	c.advance(service.RefreshGrace + time.Second)
	if _, _, err := s.RotateRefresh(ctx, tok); !service.IsCode(err, service.CodeAuth) {
		t.Fatalf("late reuse: want auth error, got %v", err)
	}
	for name, tok := range map[string]string{"rotated": next, "sibling": sibling, "other device": other} {
		if _, _, err := s.RotateRefresh(ctx, tok); !service.IsCode(err, service.CodeAuth) {
			t.Errorf("after late reuse the %s token must be revoked, got %v", name, err)
		}
	}

	// Logging out right after a rotation ends the old token's grace too.
	tok, _ = s.IssueRefresh(ctx, uid)
	_, next, err = s.RotateRefresh(ctx, tok)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeRefresh(ctx, next); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RotateRefresh(ctx, tok); !service.IsCode(err, service.CodeAuth) {
		t.Fatalf("rotated token after logout: want auth error, got %v", err)
	}
}

func TestDigests(t *testing.T) {
	s, c := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	mustCreate(t, s, uid, service.TaskInput{Quick: "late due:yesterday"})
	mustCreate(t, s, uid, service.TaskInput{Quick: "now due:today remind:+5m"})
	mustCreate(t, s, uid, service.TaskInput{Quick: "friday due:fri"})
	t4 := mustCreate(t, s, uid, service.TaskInput{Quick: "thursday due:thu"})
	// Ended tasks, by any terminal value, stay out of the digests.
	mustCreate(t, s, uid, service.TaskInput{Quick: "dropped due:today #status:cancelled"})
	mustCreate(t, s, uid, service.TaskInput{Quick: "won due:yesterday #status:closed:won"})

	b, err := s.Briefing(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(titles(b.Overdue), []string{"late"}) || !slices.Equal(titles(b.DueToday), []string{"now"}) || len(b.Reminders) != 1 {
		t.Fatalf("briefing = %+v", b)
	}
	if _, err := s.StartTimer(ctx, uid, t4.ID); err != nil {
		t.Fatal(err)
	}
	w, err := s.Wrapup(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(titles(w.Open), []string{"late", "now"}) || !slices.Equal(titles(w.Next), []string{"thursday"}) || len(w.Running) != 1 {
		t.Fatalf("wrapup = %+v", w)
	}

	if due, _ := s.DueReminders(ctx, uid); len(due) != 0 {
		t.Fatal("reminder fired early")
	}
	c.advance(10 * time.Minute)
	due, _ := s.DueReminders(ctx, uid)
	if len(due) != 1 {
		t.Fatal("reminder not due")
	}
	snooze := c.t.Add(10 * time.Minute)
	if _, err := s.AckReminder(ctx, uid, due[0].ID, &snooze); err != nil {
		t.Fatal(err)
	}
	if due, _ := s.DueReminders(ctx, uid); len(due) != 0 {
		t.Fatal("snoozed reminder still due")
	}
}

func TestTaskAndDigestOrdering(t *testing.T) {
	s, c := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	for _, day := range []string{"today", "tomorrow"} {
		mustCreate(t, s, uid, service.TaskInput{Quick: "older !high due:" + day})
		c.advance(time.Minute)
		mustCreate(t, s, uid, service.TaskInput{Quick: "newer !low due:" + day})
	}

	tasks, err := s.Tasks(ctx, uid, service.ListOptions{Query: "due:today"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Briefing(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.Wrapup(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		tasks []service.Task
		first string
	}{
		{"default list", tasks, "newer"},
		{"briefing today", b.DueToday, "older"},
		{"wrap-up open", w.Open, "older"},
		{"wrap-up next", w.Next, "older"},
	} {
		if len(tc.tasks) != 2 || tc.tasks[0].Title != tc.first {
			t.Errorf("%s: expected two tasks with %q first, got %+v", tc.name, tc.first, tc.tasks)
		}
	}
}

func TestActivitySort(t *testing.T) {
	s, c := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	old := mustCreate(t, s, uid, service.TaskInput{Title: "old"})
	c.advance(time.Hour)
	mustCreate(t, s, uid, service.TaskInput{Title: "new"})
	c.advance(time.Hour)
	if _, err := s.StartTimer(ctx, uid, old.ID); err != nil {
		t.Fatal(err)
	}

	got, err := s.Tasks(ctx, uid, service.ListOptions{Query: "sort:-activity"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Title != "old" || got[1].Title != "new" {
		t.Fatalf("activity order = %v", titles(got))
	}
	if got[0].LastTrackedAt == nil || !got[0].LastTrackedAt.Equal(c.now()) || got[1].LastTrackedAt != nil {
		t.Errorf("last tracked = %v, %v", got[0].LastTrackedAt, got[1].LastTrackedAt)
	}
}

func TestQuickAddSpent(t *testing.T) {
	s, c := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")
	c.advance(30 * time.Second)

	task := mustCreate(t, s, uid, service.TaskInput{Quick: "Call bob spent:1h30m 8:00 @x"})
	if task.TrackedSeconds != 90*60 || task.RunningSince != nil {
		t.Fatalf("tracked = %d, running = %v", task.TrackedSeconds, task.RunningSince)
	}
	entries, err := s.TimeEntries(ctx, uid, service.EntryFilter{From: start.Add(-6 * time.Hour), To: c.t, TaskID: task.ID})
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %v, %v", entries, err)
	}
	// 08:00 Rome is 06:00 UTC.
	if e := entries[0]; !e.StartedAt.Equal(start.Add(-2*time.Hour)) || e.StoppedAt == nil || !e.StoppedAt.Equal(start.Add(-30*time.Minute)) {
		t.Errorf("entry = %+v", e)
	}

	ended := mustCreate(t, s, uid, service.TaskInput{Quick: "Review spent:20m"})
	if ended.TrackedSeconds != 20*60 {
		t.Errorf("tracked = %d", ended.TrackedSeconds)
	}

	if _, err := s.StartTimerNewTask(ctx, uid, service.TaskInput{Quick: "x spent:20m"}); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("start-new with spent: want invalid, got %v", err)
	}
	if _, err := s.CreateTask(ctx, uid, service.TaskInput{Quick: "x spent:1h 9:30"}); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("spent ending in the future: want invalid, got %v", err)
	}
}

func TestUpdateSpent(t *testing.T) {
	s, c := newService(t)
	ctx := context.Background()
	uid := register(t, s, "u@example.com")
	c.advance(30 * time.Second)
	task := mustCreate(t, s, uid, service.TaskInput{Title: "Call bob"})
	entries := func() []service.TimeEntry {
		t.Helper()
		list, err := s.TimeEntries(ctx, uid, service.EntryFilter{From: start.Add(-6 * time.Hour), To: c.t, TaskID: task.ID})
		if err != nil {
			t.Fatal(err)
		}
		return list
	}

	// A token-only line keeps the title and logs an entry ending now.
	got, err := s.UpdateTask(ctx, uid, task.ID, service.TaskPatch{Quick: "spent:45m"})
	if err != nil || got.Title != "Call bob" || got.TrackedSeconds != 45*60 {
		t.Fatalf("spent:45m = %+v, %v", got, err)
	}
	if e := entries(); len(e) != 1 || !e[0].StartedAt.Equal(start.Add(-45*time.Minute)) {
		t.Errorf("entries = %+v", e)
	}

	// With a title the task is renamed too; 8:00 Rome is 06:00 UTC.
	got, err = s.UpdateTask(ctx, uid, task.ID, service.TaskPatch{Quick: "Call Bob back spent:1h 8:00"})
	if err != nil || got.Title != "Call Bob back" || got.TrackedSeconds != 105*60 {
		t.Fatalf("titled spent = %+v, %v", got, err)
	}
	at8 := func(e service.TimeEntry) bool { return e.StartedAt.Equal(start.Add(-2 * time.Hour)) }
	if e := entries(); len(e) != 2 || !slices.ContainsFunc(e, at8) {
		t.Errorf("entries = %+v", e)
	}

	// Ending in the future is rejected and logs nothing.
	if _, err := s.UpdateTask(ctx, uid, task.ID, service.TaskPatch{Quick: "spent:1h 9:30"}); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("spent ending in the future: want invalid, got %v", err)
	}
	if e := entries(); len(e) != 2 {
		t.Errorf("entries after rejected spent = %d", len(e))
	}
}

func TestQuickPreviewAndUpdate(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "q@example.com")

	// The preview applies the namespace rules, like saving does.
	for _, bad := range []string{"x !urgent", "x #status:bogus", "x !high !low"} {
		if _, err := s.ParseQuick(ctx, uid, bad); err == nil {
			t.Errorf("ParseQuick(%q): want error", bad)
		}
	}
	if p, err := s.ParseQuick(ctx, uid, "x !2"); err != nil || !slices.Equal(p.Tags, []string{"priority:medium"}) {
		t.Errorf("!2 = %v, %v", p, err)
	}
	// An edit preview allows a line with only tokens; a new task needs a title.
	if p, err := s.ParseQuickEdit(ctx, uid, "spent:30m"); err != nil || p.Title != "" || p.Spent == nil {
		t.Errorf("edit spent:30m = %+v, %v", p, err)
	}
	if _, err := s.ParseQuick(ctx, uid, "spent:30m"); err == nil {
		t.Error("ParseQuick without a title: want error")
	}
	if _, err := s.ParseQuickEdit(ctx, uid, "x !urgent"); err == nil {
		t.Error("ParseQuickEdit applies the namespace rules: want error")
	}

	task := mustCreate(t, s, uid, service.TaskInput{Quick: "Draft #a !low"})
	got, err := s.UpdateTask(ctx, uid, task.ID, service.TaskPatch{Quick: "Final draft #b !high due:2026-11-02 remind:+30m"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Final draft" || !slices.Equal(got.Tags, []string{"a", "b", "priority:high", "status:open"}) ||
		got.DueDate == nil || *got.DueDate != "2026-11-02" || got.RemindAt == nil {
		t.Errorf("quick update = %+v", got)
	}
	// Fields set explicitly win over the quick line.
	got, err = s.UpdateTask(ctx, uid, task.ID, service.TaskPatch{Quick: "Ignored due:2026-12-01", Title: service.Some("Kept")})
	if err != nil || got.Title != "Kept" || *got.DueDate != "2026-12-01" {
		t.Errorf("explicit title = %+v, %v", got, err)
	}
	// A line with only tokens keeps the title.
	got, err = s.UpdateTask(ctx, uid, task.ID, service.TaskPatch{Quick: "#c"})
	if err != nil || got.Title != "Kept" || !slices.Contains(got.Tags, "c") {
		t.Errorf("token-only update = %+v, %v", got, err)
	}

	other := mustCreate(t, s, uid, service.TaskInput{Title: "Other"})
	at := start.Add(2 * time.Hour)
	if err := s.Bulk(ctx, uid, service.BulkInput{IDs: []int64{task.ID, other.ID}, Op: service.BulkSetRemind, RemindAt: service.Some(at)}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{task.ID, other.ID} {
		if tk, _ := s.Task(ctx, uid, id); tk.RemindAt == nil || !tk.RemindAt.Equal(at) {
			t.Errorf("task %d remind = %v", id, tk.RemindAt)
		}
	}
	if err := s.Bulk(ctx, uid, service.BulkInput{IDs: []int64{task.ID}, Op: service.BulkSetRemind}); err == nil {
		t.Error("set_remind without remind_at: want error")
	}
}

func TestImportVersions(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	uid := register(t, s, "a@example.com")

	v1 := `{"version": 1, "tasks": [{"title": "old", "tags": ["status:closed"], "closed_at": "2026-09-01T10:00:00Z",
		"created_at": "2026-08-01T10:00:00Z", "updated_at": "2026-09-01T10:00:00Z", "entries": []}]}`
	var ex service.Export
	if err := json.Unmarshal([]byte(v1), &ex); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Import(ctx, uid, &ex); err != nil {
		t.Fatal(err)
	}
	list, _ := s.Tasks(ctx, uid, service.ListOptions{})
	if len(list) != 1 || list[0].EndedAt == nil || !list[0].EndedAt.Equal(time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("v1 import = %+v", list)
	}

	out, err := s.Export(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	if out.Version != 2 || !strings.Contains(string(raw), `"ended_at":"2026-09-01T10:00:00Z"`) || strings.Contains(string(raw), "closed_at") {
		t.Fatalf("export = %s", raw)
	}

	if _, err := s.Import(ctx, uid, &service.Export{Version: 3}); !service.IsCode(err, service.CodeInvalid) {
		t.Errorf("v3: want invalid, got %v", err)
	}
}
