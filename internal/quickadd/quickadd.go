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
package quickadd

import (
	"fmt"
	"regexp"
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
