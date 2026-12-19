package ui

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nikbogman/homelab/internal/hubdocker"
)

// Activity: today's awake bar and the log of compute's events and the
// agent's actions.

type bar struct {
	Name, Label string
	Spans       []struct{ Left, Width float64 }
	Now         float64 // where now is, in % of the day
}

type activity struct {
	Day                 bar
	AwakeFor, Counts    string
	Filter              string
	Today, Older        []line
	ShowOlder, HasOlder bool
	Filters             [][2]string
}

func startOfDay(t time.Time) time.Time {
	y, mo, d := t.Local().Date()
	return time.Date(y, mo, d, 0, 0, 0, 0, time.Local)
}

func buildActivity(st Status, now time.Time, known, awake bool, q url.Values) activity {
	today := startOfDay(now)
	a := activity{Filter: q.Get("filter"), ShowOlder: q.Get("yesterday") != ""}
	if a.Filter != "compute" && a.Filter != "jobs" && a.Filter != "agent" {
		a.Filter = "all"
	}
	a.Filters = [][2]string{{"all", "All"}, {"compute", "compute"}, {"agent", "agent"}, {"jobs", "jobs"}}
	day := func(name string, from, to time.Time) bar {
		b := bar{Name: name}
		var spans []span
		if known {
			spans = awakeSpans(st.Events, awake, st.Since, from, to)
		}
		dayLen := from.AddDate(0, 0, 1).Sub(from) // 23 or 25 h on a DST day
		label := name + ": asleep"
		for i, s := range spans {
			left := s.from.Sub(from).Seconds() / dayLen.Seconds() * 100
			width := max(0.6, s.to.Sub(s.from).Seconds()/dayLen.Seconds()*100)
			b.Spans = append(b.Spans, struct{ Left, Width float64 }{left, width})
			if i == 0 {
				label = name + ": awake "
			} else {
				label += ", "
			}
			label += clock(s.from) + " to " + clock(s.to)
		}
		b.Label = label
		return b
	}
	a.Day = day("Today", today, now)
	a.Day.Now = now.Sub(today).Seconds() / today.AddDate(0, 0, 1).Sub(today).Seconds() * 100
	if known {
		wakes, sleeps := 0, 0
		for _, e := range st.Events {
			if e.At.Before(today) {
				continue
			}
			switch e.Type {
			case "woke":
				wakes++
			case "suspended":
				sleeps++
			}
		}
		a.AwakeFor = "awake " + duration(awakeFor(awakeSpans(st.Events, awake, st.Since, today, now)))
		a.Counts = strconv.Itoa(wakes) + " wake" + plural(wakes) + " · " + strconv.Itoa(sleeps) + " suspend" + plural(sleeps)
	}
	var lines []line
	for _, e := range st.Events {
		lines = append(lines, eventLine(e))
	}
	if st.Agent != nil {
		for _, x := range st.Agent.Actions {
			lines = append(lines, agentLine(x))
		}
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].At.After(lines[j].At) })
	for _, l := range lines {
		if a.Filter == "all" && l.quiet || a.Filter != "all" && l.Filter != a.Filter {
			continue
		}
		if l.At.Before(today) {
			a.Older = append(a.Older, l)
		} else {
			a.Today = append(a.Today, l)
		}
	}
	a.HasOlder = len(a.Older) > 0
	return a
}

type span struct{ from, to time.Time }

// awakeSpans is compute's awake periods between from and to, from hub's
// events and its current state.
func awakeSpans(events []Event, awake bool, since, from, to time.Time) []span {
	var evs []Event
	for _, e := range events {
		if e.Type == "woke" || e.Type == "suspended" {
			evs = append(evs, e)
		}
	}
	// The state at from: the last event before it, else the opposite of the
	// next one, else (no events at all) the current state since since.
	var on bool
	var start time.Time
	last := -1
	for i, e := range evs {
		if e.At.Before(from) {
			last = i
		}
	}
	switch {
	case last >= 0:
		on = evs[last].Type == "woke"
	case len(evs) > 0:
		on = evs[0].Type == "suspended"
	default:
		on = awake
	}
	if on {
		start = from
		if len(evs) == 0 && since.After(from) {
			start = since
		}
	}
	var spans []span
	for _, e := range evs[last+1:] {
		if !e.At.Before(to) {
			break
		}
		if e.Type == "woke" && start.IsZero() {
			start = e.At
		}
		if e.Type == "suspended" && !start.IsZero() {
			spans = append(spans, span{start, e.At})
			start = time.Time{}
		}
	}
	if !start.IsZero() && start.Before(to) {
		spans = append(spans, span{start, to})
	}
	return spans
}

func awakeFor(spans []span) time.Duration {
	var d time.Duration
	for _, s := range spans {
		d += s.to.Sub(s.from)
	}
	return d
}

// line is one event as the log shows it.
type line struct {
	At                               time.Time
	Kind, Filter, Tag, Title, Detail string // Tag: where it came from (compute, jobs, agent), in mono before the title
	Mono, Blocked                    bool   // Mono: a command or a path; Blocked: tinted red
	quiet                            bool   // only under its own filter, not All: the agent's commands, edits and fetches
}

// agentLine is one of the coding agent's actions, or a connection its
// firewall blocked.
func agentLine(a hubdocker.Action) line {
	l := line{At: a.At, Filter: "agent", Tag: "agent", Kind: "unknown", Title: a.Title, Detail: a.Detail, quiet: true}
	switch a.Kind {
	case "blocked":
		l.Kind, l.Blocked, l.quiet = "blocked", true, false
		l.Title, l.Detail = "blocked: "+a.Title, "sandbox firewall, as intended"
	case "session":
		l.quiet = false
	case "cmd":
		l.Mono, l.Detail = true, "command"
	case "edit":
		l.Mono, l.Detail = true, map[string]string{"write": "wrote the file"}[a.Detail]
		if l.Detail == "" {
			l.Detail = "edited"
		}
	case "net":
		l.Detail = map[string]string{"search": "searched the web"}[a.Detail]
		if l.Detail == "" {
			l.Detail = "fetched"
		}
	}
	return l
}

func eventLine(e Event) line {
	l := line{At: e.At, Filter: "compute", Tag: "compute"}
	switch e.Type {
	case "jobs":
		l.Kind, l.Filter, l.Tag, l.Title = "up", "jobs", "jobs", "jobs done: "+e.Stack
		l.Detail = fmt.Sprintf("%d Job%s", e.Count, plural(e.Count))
		if e.Stack == "" {
			l.Title = "jobs done"
		}
	case "woke":
		l.Kind, l.Title, l.Detail = "up", "woke", wokeBy(e.By)
		if e.Seconds > 0 {
			l.Detail += fmt.Sprintf(" · up in %.1f s", e.Seconds)
		}
	default:
		l.Kind, l.Title = "asleep", "suspended"
		switch e.Reason {
		case "idle":
			l.Detail = "idle"
		case "button":
			l.Detail = "Suspend button"
			if e.By != "" {
				l.Detail += " · " + who(e.By)
			}
		default:
			l.Detail = "power button or a shell"
		}
	}
	return l
}

// who turns a login like "nik@github" into "nik"; a route name stays as it is.
func who(by string) string {
	name, _, _ := strings.Cut(by, "@")
	return name
}

// wokeBy says who a wake was for: a route name (an app's request), a login
// (the UI's Wake), or nobody hub knows.
func wokeBy(by string) string {
	switch {
	case by == "":
		return "not by hub: power button or another machine"
	case strings.Contains(by, "@"):
		return "Wake from " + who(by)
	default:
		return by + " request"
	}
}
