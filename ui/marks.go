package ui

import (
	"fmt"
	"html/template"
	"math"
	"strings"
	"time"

	"github.com/nikbogman/homelab/internal/hubdocker"
)

// What the pages compute from GET /status: awake spans, the chip's pins,
// how an event reads, and the sizes and durations they print.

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

const pins = 16

// pinsLit is how many of the chip's pins are lit: the share of the idle
// window left before compute may sleep. All of them when nothing will suspend it.
func pinsLit(sleepsAt *time.Time, idleWindowSeconds float64, now time.Time) int {
	if sleepsAt == nil || idleWindowSeconds == 0 {
		return pins
	}
	left := sleepsAt.Sub(now).Seconds() / idleWindowSeconds
	return max(0, min(pins, int(math.Ceil(left*pins))))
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

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// duration reads as "12 min" or "2 h 9 m".
func duration(d time.Duration) string {
	m := max(0, int(math.Round(d.Minutes())))
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %d m", m/60, m%60)
}

// uptime reads as "12 min", "6 h 12 m" or "41 d 6 h".
func uptime(seconds float64) string {
	m := int(seconds / 60)
	switch {
	case m < 60:
		return fmt.Sprintf("%d min", m)
	case m < 24*60:
		return fmt.Sprintf("%d h %d m", m/60, m%60)
	default:
		return fmt.Sprintf("%d d %d h", m/(24*60), m/60%24)
	}
}

// gb is bytes in GB: one decimal below 100 ("1.2"), whole above ("412").
func gb(bytes uint64) string {
	n := float64(bytes) / (1 << 30)
	if n < 100 {
		return fmt.Sprintf("%.1f", n)
	}
	return fmt.Sprintf("%.0f", n)
}

func clock(t time.Time) string { return t.Local().Format("15:04") }

// ---- Marks: the homelab design's identity ----

const (
	cOn   = "#39E75F"
	cIdle = "#C9A400"
	cDim  = "#3A3A3A"
	cLine = "#4A4A4A"
	cBad  = "#FF5A4F"
)

// Pins clockwise from the top-left; the last one goes dark first.
var pinPaths = []string{
	"M39 18v12", "M53 18v12", "M67 18v12", "M81 18v12",
	"M90 39h12", "M90 53h12", "M90 67h12", "M90 81h12",
	"M81 90v12", "M67 90v12", "M53 90v12", "M39 90v12",
	"M18 81h12", "M18 67h12", "M18 53h12", "M18 39h12",
}
var cores = [][2]int{{43, 43}, {62, 43}, {43, 62}, {62, 62}}

// chip draws compute: cores lit while awake, pins count down to sleep.
func chip(state string, lit int) template.HTML {
	awake, waking := state == "awake", state == "waking"
	color := cLine
	if awake {
		color = cOn
	} else if waking {
		color = cIdle
	}
	var b strings.Builder
	label := "compute chip: cores empty, pins dark"
	if awake {
		label = fmt.Sprintf("compute chip: cores lit, %d of %d pins lit", lit, pins)
	} else if waking {
		label = "compute chip: cores lighting up"
	}
	fmt.Fprintf(&b, `<svg class="chip" role="img" aria-label="%s" viewBox="0 0 120 120" fill="none" stroke-linecap="square">`, label)
	if awake {
		fmt.Fprintf(&b, `<rect x="24" y="24" width="72" height="72" fill="%s" opacity=".08"/>`, cOn)
	}
	fmt.Fprintf(&b, `<rect x="30" y="30" width="60" height="60" stroke="%s" stroke-width="2"/>`, color)
	for i, d := range pinPaths {
		c := cDim
		if awake && i < lit {
			c = cOn
		}
		fmt.Fprintf(&b, `<path d="%s" stroke="%s" stroke-width="2"/>`, d, c)
	}
	for i, xy := range cores {
		switch {
		case awake:
			fmt.Fprintf(&b, `<rect x="%d" y="%d" width="15" height="15" fill="%s"/>`, xy[0], xy[1], cOn)
		case waking:
			fmt.Fprintf(&b, `<rect class="core-wake" style="animation-delay:%dms" x="%d" y="%d" width="15" height="15" stroke="%s" stroke-width="1.5"/>`, i*200, xy[0], xy[1], cIdle)
		default:
			fmt.Fprintf(&b, `<rect x="%d" y="%d" width="15" height="15" stroke="%s" stroke-width="1.5"/>`, xy[0], xy[1], cDim)
		}
	}
	if state == "asleep" {
		fmt.Fprintf(&b, `<circle cx="60" cy="60" r="2.5" fill="%s"/>`, cIdle)
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// square is a state's mark: filled = up, hollow = asleep, dashed = Jobs
// pending, grey = unknown. Every state also has a word; never colour alone.
func square(kind string, size int) template.HTML {
	open := func(color, dash string) template.HTML {
		return template.HTML(fmt.Sprintf(`<svg aria-hidden="true" width="%d" height="%d" viewBox="0 0 16 16"><rect x="2" y="2" width="12" height="12" fill="none" stroke="%s" stroke-width="2.5"%s/></svg>`, size, size, color, dash))
	}
	switch kind {
	case "up":
		return template.HTML(fmt.Sprintf(`<svg aria-hidden="true" width="%d" height="%d" viewBox="0 0 16 16"><rect x="1" y="1" width="14" height="14" fill="%s"/></svg>`, size, size, cOn))
	case "jobs":
		return open(cIdle, ` stroke-dasharray="3 2"`)
	case "asleep":
		return open(cIdle, "")
	case "blocked": // a cross, not a square: the firewall said no
		return template.HTML(fmt.Sprintf(`<svg aria-hidden="true" width="%d" height="%d" viewBox="0 0 16 16"><path d="M3 3l10 10M13 3L3 13" stroke="%s" stroke-width="2.5"/></svg>`, size, size, cBad))
	default:
		return open(cLine, "")
	}
}

var stateWord = map[string]string{"up": "up", "asleep": "asleep", "jobs": "jobs pending", "unknown": "unknown"}

var icons = map[string]string{
	"home":     `<path d="M4 11l8-7 8 7v9H4z"/>`,
	"apps":     `<rect x="4" y="4" width="7" height="7"/><rect x="13" y="4" width="7" height="7"/><rect x="4" y="13" width="7" height="7"/><rect x="13" y="13" width="7" height="7"/>`,
	"activity": `<path d="M3 12h4l2-5 4 10 2-5h6"/>`,
	"system":   `<rect x="4" y="4" width="16" height="6"/><rect x="4" y="14" width="16" height="6"/><path d="M8 7h1M8 17h1"/>`,
	"gear":     `<circle cx="12" cy="12" r="3"/><path d="M12 2v3M12 19v3M2 12h3M19 12h3M4.9 4.9l2.1 2.1M17 17l2.1 2.1M4.9 19.1L7 17M17 7l2.1-2.1"/>`,
	"back":     `<path d="M15 5l-7 7 7 7"/>`,
	"open":     `<path d="M14 4h6v6M20 4l-9 9M18 14v6H4V6h6"/>`,
	"agent":    `<rect x="5" y="8" width="14" height="12"/><path d="M12 3v5M9.5 13v2M14.5 13v2M2 12v4M22 12v4"/>`,
	"yes":      `<path d="M4 12l5 5L20 6"/>`,
	"no":       `<path d="M6 6l12 12M18 6L6 18"/>`,
	"next":     `<path d="M9 5l7 7-7 7"/>`,
	"hub":      `<rect x="8" y="8" width="8" height="8" fill="currentColor"/><path d="M12 2v4M12 18v4M2 12h4M18 12h4"/>`,
	"compute":  `<rect x="5" y="5" width="14" height="14"/><rect x="10" y="10" width="4" height="4" fill="currentColor"/><path d="M9 2v1M15 2v1M9 21v1M15 21v1M2 9h1M2 15h1M21 9h1M21 15h1"/>`,
	"wake":     `<path d="M2 20h20"/><path d="M6 20a6 6 0 0 1 12 0"/><path d="M12 3v7M9 6l3-3 3 3"/>`,
	"stop":     `<rect x="5" y="5" width="14" height="14" fill="currentColor" stroke="none"/>`,
	"down":     `<path d="M5 9l7 7 7-7"/>`,
	"warn":     `<path d="M12 3L22 20H2Z"/><path d="M12 10v4M12 16.5v1"/>`,
	"refresh":  `<path d="M20 12a8 8 0 1 1-2.3-5.7M20 4v5h-5"/>`,
	"power":    `<path d="M12 3v8"/><path d="M6.5 7a8 8 0 1 0 11 0"/>`,
}

func icon(name string, size int) template.HTML {
	return template.HTML(fmt.Sprintf(`<svg aria-hidden="true" width="%d" height="%d" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="square">%s</svg>`, size, size, icons[name]))
}

// nbsp keeps a number and its unit ("~7 s") on one line.
var nbsp = string(rune(0x00A0))
