package quickadd

import (
	"slices"
	"testing"
	"time"

	"kala/internal/dates"
)

func TestParse(t *testing.T) {
	rome, _ := time.LoadLocation("Europe/Rome")
	cal := dates.Calendar{Loc: rome, Days: map[time.Weekday]dates.Hours{
		time.Monday: {Start: 540, End: 1080}, time.Friday: {Start: 480, End: 840},
	}}
	// Wednesday 2026-10-21 10:00 Rome.
	now := time.Date(2026, 10, 21, 10, 0, 0, 0, rome)
	cases := []struct {
		in     string
		title  string
		tags   []string
		due    string
		remind string
	}{
		{"Write report #client:acme @kala !1 due:fri", "Write report", []string{"client:acme", "project:kala", "priority:high"}, "2026-10-23", ""},
		{"call bob due:tomorrow", "call bob", nil, "2026-10-22", ""},
		{"x due:nwd", "x", nil, "2026-10-23", ""},
		{"x due:+2w", "x", nil, "2026-11-04", ""},
		{"x remind:fri", "x", nil, "", "2026-10-23T08:00:00+02:00"},
		{"x remind:mon 14:30", "x", nil, "", "2026-10-26T14:30:00+01:00"},
		{"x remind:9:00", "x", nil, "", "2026-10-22T09:00:00+02:00"},
		{"x remind:+90m", "x", nil, "", "2026-10-21T11:30:00+02:00"},
		{"Fix !important things", "Fix things", []string{"priority:important"}, "", ""},
	}
	for _, tc := range cases {
		r, err := Parse(tc.in, now, cal, nil)
		if err != nil {
			t.Errorf("%q: %v", tc.in, err)
			continue
		}
		if r.Title != tc.title || !slices.Equal(r.Tags, append([]string{}, tc.tags...)) || r.DueDate != tc.due {
			t.Errorf("%q = %+v", tc.in, r)
		}
		got := ""
		if r.RemindAt != nil {
			got = r.RemindAt.In(rome).Format(time.RFC3339)
		}
		if got != tc.remind {
			t.Errorf("%q remind = %s, want %s", tc.in, got, tc.remind)
		}
	}
	for _, bad := range []string{"", "#only-tags", "x due:someday", "x #bad,tag",
		"x spent:", "x spent:0m", "x spent:25h", "x spent:1.5h", "x spent:9:00", "x spent:1h 9:30",
		"x due:fri due:mon", "x remind:9:00 remind:+1h", "x spent:5m spent:10m", "x !4"} {
		if _, err := Parse(bad, now, cal, nil); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

func TestParseSpent(t *testing.T) {
	rome, _ := time.LoadLocation("Europe/Rome")
	cal := dates.Calendar{Loc: rome}
	// Wednesday 2026-10-21 10:00:30 Rome.
	now := time.Date(2026, 10, 21, 10, 0, 30, 0, rome)
	cases := []struct{ in, title, from, to string }{
		{"Call bob spent:45m", "Call bob", "09:15", "10:00"},
		{"Call bob spent:1h30m 8:00 #client", "Call bob", "08:00", "09:30"},
		{"Call bob spent:2h", "Call bob", "08:00", "10:00"},
		{"Call bob spent:1h 9:00", "Call bob", "09:00", "10:00"},
		{"spent:30m Call 11:00", "Call 11:00", "09:30", "10:00"},
	}
	for _, tc := range cases {
		r, err := Parse(tc.in, now, cal, nil)
		if err != nil {
			t.Errorf("%q: %v", tc.in, err)
			continue
		}
		if r.Spent == nil {
			t.Errorf("%q: no spent", tc.in)
			continue
		}
		from, to := r.Spent.StartedAt.In(rome).Format("15:04"), r.Spent.StoppedAt.In(rome).Format("15:04")
		if r.Title != tc.title || from != tc.from || to != tc.to {
			t.Errorf("%q = %q %s-%s, want %q %s-%s", tc.in, r.Title, from, to, tc.title, tc.from, tc.to)
		}
	}
}

func TestParsePriorityOrder(t *testing.T) {
	cal := dates.Calendar{Loc: time.UTC}
	now := time.Date(2026, 10, 21, 10, 0, 0, 0, time.UTC)
	prios := []string{"urgent", "high", "normal", "low"}
	for in, want := range map[string]string{"x !1": "priority:urgent", "x !4": "priority:low", "x !normal": "priority:normal"} {
		r, err := Parse(in, now, cal, prios)
		if err != nil || !slices.Equal(r.Tags, []string{want}) {
			t.Errorf("%q = %v, %v; want %s", in, r.Tags, err, want)
		}
	}
	if _, err := Parse("x !5", now, cal, prios); err == nil {
		t.Error("!5 with 4 priorities: want error")
	}
}

func TestParseEdit(t *testing.T) {
	rome, _ := time.LoadLocation("Europe/Rome")
	cal := dates.Calendar{Loc: rome}
	now := time.Date(2026, 10, 21, 10, 0, 30, 0, rome)
	r, err := ParseEdit("spent:1h 9:00", now, cal, nil)
	if err != nil || r.Title != "" || r.Spent == nil ||
		r.Spent.StartedAt.In(rome).Format("15:04") != "09:00" || r.Spent.StoppedAt.In(rome).Format("15:04") != "10:00" {
		t.Errorf("spent:1h 9:00 = %+v, %v", r, err)
	}
	if r, err := ParseEdit("#a", now, cal, nil); err != nil || r.Title != "" || !slices.Equal(r.Tags, []string{"a"}) {
		t.Errorf("#a = %+v, %v", r, err)
	}
	if _, err := Parse("spent:1h", now, cal, nil); err == nil {
		t.Error("Parse without a title: want error")
	}
}

func TestParseRelations(t *testing.T) {
	cal := dates.Calendar{Loc: time.UTC}
	now := time.Date(2026, 10, 21, 10, 0, 0, 0, time.UTC)
	r, err := Parse("Write intro parent:12 blocks:3,4 blockedby:#5 blocks:6", now, cal, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Title != "Write intro" || r.ParentID == nil || *r.ParentID != 12 ||
		!slices.Equal(r.Blocks, []int64{3, 4, 6}) || !slices.Equal(r.BlockedBy, []int64{5}) || len(r.Tags) != 0 {
		t.Errorf("got %+v", r)
	}
	e, err := ParseEdit("parent:none -blocks:3 -blockedby:5,7", now, cal, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !e.ParentClear || e.ParentID != nil || !slices.Equal(e.Unblocks, []int64{3}) || !slices.Equal(e.UnblockedBy, []int64{5, 7}) {
		t.Errorf("edit got %+v", e)
	}
	for _, bad := range []string{
		"x parent:1 parent:2", "x parent:1,2", "x parent:abc", "x parent:none", "x blocks:", "x blocks:0",
		"x -blocks:3", "x #parent:4", "x #blockedby:2", "x #blocked:waiting", "x #subtasks:a",
	} {
		if _, err := Parse(bad, now, cal, nil); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

func TestReserved(t *testing.T) {
	cal := dates.Calendar{Loc: time.UTC}
	now := time.Date(2026, 10, 21, 10, 0, 0, 0, time.UTC)
	// A bare tag with a reserved key's name is fine: only key: is reserved.
	if r, err := Parse("x #parent #blocks", now, cal, nil); err != nil || !slices.Equal(r.Tags, []string{"parent", "blocks"}) {
		t.Errorf("bare tags: %v %+v", err, r)
	}
	// parent-tag is taken (by a bare tag or a namespace), so parent: moves on.
	u := NewUnreserver(func(name string) bool { return name == "parent-tag" || name == "parent-tag-tag" })
	for in, want := range map[string]string{
		"parent:home": "parent-tag-tag-tag:home", "Parent:x": "parent-tag-tag-tag:x", "subtasks:a:b": "subtasks-tag:a:b",
		"parent": "parent", "client:x": "client:x",
	} {
		if got := u.Tag(in); got != want {
			t.Errorf("Tag(%q) = %q, want %q", in, got, want)
		}
	}
	if got := u.Namespace("parent"); got != "parent-tag-tag-tag" {
		t.Errorf("Namespace(parent) = %q", got)
	}
	if got := u.Namespace("client"); got != "client" {
		t.Errorf("Namespace(client) = %q", got)
	}
}
