// Package quickadd parses the one-line task syntax:
//
//	Write report #client:acme @kala !high due:fri remind:thu 9:00
//
// "#tag" adds a tag, "@x" adds project:x, "!x" sets priority:x (!N picks the
// Nth priority value, by default high, medium, low), "due:" takes a date expression and "remind:" a date
// expression optionally followed by HH:MM (default: start of working hours),
// a bare HH:MM, or a relative +30m / +2h. "spent:" logs time already spent
// (45m, 2h, 1h30m), ending now or, when followed by HH:MM, starting at that
// time today. "due:", "remind:" and "spent:" may appear once each. Every other
// word is the title, which Parse requires and ParseEdit doesn't (an edit line
// with only tokens keeps the task's title).
//
// Relations take task ids: "parent:12" makes the task a subtask of 12 (once;
// "parent:none" unparents, in edit lines only), "blocks:12" and
// "blockedby:12" link it to the tasks it blocks or that block it (repeatable,
// comma lists allowed). In edit lines "-blocks:12" and "-blockedby:12" remove
// a link. These keys are reserved: they are never read as tags.
package quickadd

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"kala/internal/dates"
	"kala/internal/tags"
)

// Result is a parsed quick-add line.
type Result struct {
	Title    string     `json:"title"`
	Tags     []string   `json:"tags"`
	DueDate  string     `json:"due_date,omitempty"`
	RemindAt *time.Time `json:"remind_at,omitempty"`
	Spent    *Interval  `json:"spent,omitempty"`
	// ParentID makes the task a subtask; ParentClear (edit lines) unparents it.
	ParentID    *int64 `json:"parent_id,omitempty"`
	ParentClear bool   `json:"parent_clear,omitempty"`
	// Blocks and BlockedBy add links; Unblocks and UnblockedBy (edit lines)
	// remove them.
	Blocks      []int64 `json:"blocks,omitempty"`
	BlockedBy   []int64 `json:"blocked_by,omitempty"`
	Unblocks    []int64 `json:"unblocks,omitempty"`
	UnblockedBy []int64 `json:"unblocked_by,omitempty"`
	// Refs maps the ids above to task titles; the parser leaves it empty
	// for the caller to fill.
	Refs map[int64]string `json:"refs,omitempty"`
}

// IDs returns every task id the line refers to.
func (r Result) IDs() []int64 {
	var out []int64
	if r.ParentID != nil {
		out = append(out, *r.ParentID)
	}
	for _, l := range [][]int64{r.Blocks, r.BlockedBy, r.Unblocks, r.UnblockedBy} {
		out = append(out, l...)
	}
	return out
}

// Relation keys are reserved: quick-add and filters read them as relations,
// never as tags.
const (
	KeyParent    = "parent"
	KeyBlocks    = "blocks"
	KeyBlockedBy = "blockedby"
)

// ReservedKeys are the key: forms that quick-add and filters read as task
// relations (blocked: and subtasks: are filter terms), so tags can't use them
// as a namespace. A bare tag such as #parent is fine.
var ReservedKeys = []string{KeyParent, KeyBlocks, KeyBlockedBy, "blocked", "subtasks"}

// IsReservedKey reports whether a namespace name is a reserved key.
func IsReservedKey(ns string) bool {
	return slices.Contains(ReservedKeys, strings.ToLower(ns))
}

// IsReserved reports whether a tag name is in a reserved key's namespace.
func IsReserved(tag string) bool {
	ns, _, ok := strings.Cut(tag, ":")
	return ok && IsReservedKey(ns)
}

// Unreserver renames namespaces and tags that use a reserved key, for data
// made before the keys were reserved: parent:x becomes parent-tag:x, or
// parent-tag-tag:x when parent-tag is taken. Migration 0009 picks names the
// same way.
type Unreserver map[string]string

// NewUnreserver picks a replacement for each reserved key: the first of
// key-tag, key-tag-tag, … that used reports free. used is given tag roots
// (the part before the first colon, or a bare tag) and namespace names.
func NewUnreserver(used func(name string) bool) Unreserver {
	u := Unreserver{}
	for _, k := range ReservedKeys {
		r := k + "-tag"
		for used(r) {
			r += "-tag"
		}
		u[k] = r
	}
	return u
}

// Namespace renames a reserved namespace name; other names are unchanged.
func (u Unreserver) Namespace(ns string) string {
	if r, ok := u[strings.ToLower(ns)]; ok {
		return r
	}
	return ns
}

// Tag renames a tag in a reserved namespace; other tags are unchanged.
func (u Unreserver) Tag(tag string) string {
	if ns, rest, ok := strings.Cut(tag, ":"); ok {
		if r, ok := u[strings.ToLower(ns)]; ok {
			return r + ":" + rest
		}
	}
	return tag
}

// TagRoot is a tag's first segment: client for client:acme, or the whole
// name of a bare tag.
func TagRoot(tag string) string {
	root, _, _ := strings.Cut(tag, ":")
	return root
}

// ParseIDs parses a comma-separated list of task ids.
func ParseIDs(key, v string) ([]int64, error) {
	var out []int64
	for _, p := range strings.Split(v, ",") {
		p = strings.TrimPrefix(strings.TrimSpace(p), "#")
		if p == "" {
			continue
		}
		n, err := strconv.ParseInt(p, 10, 64)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("%s: %q is not a task id", key, p)
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: needs a task id", key)
	}
	return out, nil
}

// Interval is time already spent on the task, logged as a time entry.
type Interval struct {
	StartedAt time.Time `json:"started_at"`
	StoppedAt time.Time `json:"stopped_at"`
}

var (
	// DefaultPriorities are the values !1..!3 pick without a priority namespace.
	DefaultPriorities = []string{"high", "medium", "low"}
	prioNumRe         = regexp.MustCompile(`^[1-9]$`)
	durRe             = regexp.MustCompile(`^\+(\d{1,4})([mh])$`)
	spentRe           = regexp.MustCompile(`^(?:(\d{1,2})h)?(?:(\d{1,4})m)?$`)
)

// maxSpent caps a spent: duration.
const maxSpent = 24 * time.Hour

// Parse parses line relative to now in the calendar's timezone. priorities
// are the priority values in order, which !1, !2… pick; empty means
// DefaultPriorities.
func Parse(line string, now time.Time, cal dates.Calendar, priorities []string) (Result, error) {
	return parse(line, now, cal, priorities, true)
}

// ParseEdit parses like Parse but allows an empty title, for a line that edits
// an existing task.
func ParseEdit(line string, now time.Time, cal dates.Calendar, priorities []string) (Result, error) {
	return parse(line, now, cal, priorities, false)
}

func parse(line string, now time.Time, cal dates.Calendar, priorities []string, needTitle bool) (Result, error) {
	var (
		res   = Result{Tags: []string{}}
		title []string
		seen  = map[string]bool{}
	)
	if len(priorities) == 0 {
		priorities = DefaultPriorities
	}
	once := func(key string) error {
		if seen[key] {
			return fmt.Errorf("%s: given twice", key)
		}
		seen[key] = true
		return nil
	}
	today := dates.On(now, cal.Loc)
	words := strings.Fields(line)
	addTag := func(t string) error {
		n, err := tags.Normalize(t)
		if err != nil {
			return err
		}
		if IsReserved(n) {
			return fmt.Errorf("%s: %q is reserved for task relations", n, strings.SplitN(n, ":", 2)[0])
		}
		res.Tags = append(res.Tags, n)
		return nil
	}
	for i := 0; i < len(words); i++ {
		w := words[i]
		lw := strings.ToLower(w)
		var err error
		switch {
		case len(w) > 1 && w[0] == '#':
			err = addTag(w[1:])
		case len(w) > 1 && w[0] == '@':
			err = addTag("project:" + w[1:])
		case len(w) > 1 && w[0] == '!':
			p := strings.ToLower(w[1:])
			if prioNumRe.MatchString(p) {
				n := int(p[0] - '0')
				if n > len(priorities) {
					return Result{}, fmt.Errorf("!%d: there are only %d priorities", n, len(priorities))
				}
				p = priorities[n-1]
			}
			err = addTag("priority:" + p)
		case strings.HasPrefix(lw, "due:"):
			if err = once("due"); err != nil {
				break
			}
			var d dates.Date
			d, err = dates.ParseRelative(lw[4:], today, cal)
			res.DueDate = d.String()
		case strings.HasPrefix(lw, "remind:"):
			if err = once("remind"); err != nil {
				break
			}
			var t time.Time
			var consumed bool
			next := ""
			if i+1 < len(words) {
				next = words[i+1]
			}
			t, consumed, err = parseRemind(lw[7:], next, now, today, cal)
			if consumed {
				i++
			}
			res.RemindAt = &t
		case strings.HasPrefix(lw, KeyParent+":"):
			if err = once(KeyParent); err != nil {
				break
			}
			v := lw[len(KeyParent)+1:]
			if v == "none" {
				if needTitle {
					err = fmt.Errorf("parent:none only works when editing a task")
				}
				res.ParentClear = true
				break
			}
			var ids []int64
			if ids, err = ParseIDs(KeyParent, v); err == nil {
				if len(ids) > 1 {
					err = fmt.Errorf("parent: a task has only one parent")
				} else {
					res.ParentID = &ids[0]
				}
			}
		case strings.HasPrefix(lw, KeyBlocks+":"), strings.HasPrefix(lw, KeyBlockedBy+":"),
			strings.HasPrefix(lw, "-"+KeyBlocks+":"), strings.HasPrefix(lw, "-"+KeyBlockedBy+":"):
			remove := lw[0] == '-'
			key, v, _ := strings.Cut(strings.TrimPrefix(lw, "-"), ":")
			if remove && needTitle {
				err = fmt.Errorf("-%s: only works when editing a task", key)
				break
			}
			var ids []int64
			if ids, err = ParseIDs(key, v); err != nil {
				break
			}
			switch {
			case key == KeyBlocks && remove:
				res.Unblocks = append(res.Unblocks, ids...)
			case key == KeyBlocks:
				res.Blocks = append(res.Blocks, ids...)
			case remove:
				res.UnblockedBy = append(res.UnblockedBy, ids...)
			default:
				res.BlockedBy = append(res.BlockedBy, ids...)
			}
		case strings.HasPrefix(lw, "spent:"):
			if err = once("spent"); err != nil {
				break
			}
			var consumed bool
			next := ""
			if i+1 < len(words) {
				next = words[i+1]
			}
			res.Spent, consumed, err = parseSpent(lw[6:], next, now, today, cal)
			if consumed {
				i++
			}
		default:
			title = append(title, w)
		}
		if err != nil {
			return Result{}, err
		}
	}
	res.Title = strings.Join(title, " ")
	if needTitle && res.Title == "" {
		return Result{}, fmt.Errorf("a task needs a title")
	}
	return res, nil
}

func parseRemind(v, next string, now time.Time, today dates.Date, cal dates.Calendar) (time.Time, bool, error) {
	if m := durRe.FindStringSubmatch(v); m != nil {
		n, _ := strconv.Atoi(m[1])
		unit := time.Minute
		if m[2] == "h" {
			unit = time.Hour
		}
		return now.Add(time.Duration(n) * unit).Truncate(time.Minute), false, nil
	}
	if minute, ok := dates.ParseClock(v); ok {
		t := today.At(minute, cal.Loc)
		if !t.After(now) {
			t = today.AddDays(1).At(minute, cal.Loc)
		}
		return t, false, nil
	}
	d, err := dates.ParseRelative(v, today, cal)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("remind: %w", err)
	}
	if minute, ok := dates.ParseClock(next); ok {
		return d.At(minute, cal.Loc), true, nil
	}
	return d.At(cal.StartMinute(d), cal.Loc), false, nil
}

func parseSpent(v, next string, now time.Time, today dates.Date, cal dates.Calendar) (*Interval, bool, error) {
	m := spentRe.FindStringSubmatch(v)
	if m == nil || v == "" {
		return nil, false, fmt.Errorf("spent: invalid duration %q, want e.g. 45m, 2h or 1h30m", v)
	}
	h, _ := strconv.Atoi(m[1])
	mi, _ := strconv.Atoi(m[2])
	d := time.Duration(h)*time.Hour + time.Duration(mi)*time.Minute
	if d <= 0 || d > maxSpent {
		return nil, false, fmt.Errorf("spent: duration must be between 1m and 24h")
	}
	if minute, ok := dates.ParseClock(next); ok {
		start := today.At(minute, cal.Loc)
		if start.Add(d).After(now) {
			return nil, true, fmt.Errorf("spent: %s from %s would end in the future", v, next)
		}
		return &Interval{StartedAt: start, StoppedAt: start.Add(d)}, true, nil
	}
	end := now.Truncate(time.Minute)
	return &Interval{StartedAt: end.Add(-d), StoppedAt: end}, false, nil
}
