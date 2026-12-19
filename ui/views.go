package ui

import (
	"fmt"
	"html/template"
	"math"
	"net/url"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nikbogman/homelab/internal/hubdocker"
)

// The v2 page structure's parts that need more than one source: Home's
// alerts and tiles, hub's memory split and its rows on System, and the
// agent's actions as rows.

// Thresholds the design draws: hub memory past 85% is a warning, an action
// in the last 5 minutes means the agent is working, a block in the last hour
// is news.
const (
	memWarn      = 0.85
	workingFor   = 5 * time.Minute
	blockedNews  = time.Hour
	hubCells     = 18
	hubCellsWarn = 15 // cells 16 and up are past the 85% line
)

type alert struct {
	Bad                 bool // a red cross; else a yellow warning
	Title, Detail, Href string
}

type tile struct {
	Name, Href, Caption, Tone string // Tone: "", "warn" or "bad", for the caption
	Icon, Mark, Glyph         template.HTML
}

type segment struct {
	Label, Color string
	Percent      float64
}

type hubRow struct {
	Name, Detail, LinkText, Href string
	External, Up                 bool
	Word                         string
}

// actionRow is one of the agent's actions on its page: a mono tag for what
// kind, the thing itself, and a red box when the firewall blocked it.
type actionRow struct {
	At                 time.Time
	Tag, Title, Detail string
	Mono, Blocked      bool
}

type hubMem struct {
	Percent           int
	Warn              bool
	Free, Used, Total string
	Split             []segment
	Cells             template.HTML
}

var pretty = map[string]string{"homeassistant": "Home Assistant"}

func prettyName(stack string) string {
	if p, ok := pretty[stack]; ok {
		return p
	}
	return stack
}

// mb reads as "560 MB", or "1.2 GB" from a gigabyte up.
func mb(bytes uint64) string {
	if bytes >= 1<<30 {
		return gb(bytes) + " GB"
	}
	return strconv.Itoa(int(math.Round(float64(bytes)/(1<<20)))) + " MB"
}

// buildHubMem splits hub's used memory by its Stacks, the hub program and
// the rest (the system), largest Stack first.
func buildHubMem(st Status) *hubMem {
	total := st.Hub.MemTotal
	if total == 0 {
		return nil
	}
	used := total - st.Hub.MemAvailable
	m := &hubMem{Percent: int(math.Round(float64(used) / float64(total) * 100)), Free: mb(st.Hub.MemAvailable), Used: gb(used), Total: gb(total)}
	m.Warn = float64(used)/float64(total) >= memWarn
	stacks := append([]hubdocker.Project{}, st.HubProjects...)
	sort.SliceStable(stacks, func(i, j int) bool { return stacks[i].MemUsed > stacks[j].MemUsed })
	palette := []string{"#F2F2F2", "#A6A6A6", "#D4D4D4", "#8A8A8A"}
	rest := used
	add := func(label string, bytes uint64, color string) {
		if bytes == 0 || bytes > rest {
			return
		}
		rest -= bytes
		m.Split = append(m.Split, segment{Label: label + " " + mb(bytes), Color: color, Percent: float64(bytes) / float64(total) * 100})
	}
	for i, s := range stacks {
		label := prettyName(s.Name)
		if s.Name == "homeassistant" {
			label = "Home Asst." // the legend's column fits this, not the full name
		}
		add(label, s.MemUsed, palette[i%len(palette)])
	}
	add("hub program", st.ProgramMem, "#6B6B6B")
	add("system", rest, "#4A4A4A")
	m.Cells = memCells(m.Split, float64(used)/float64(total), m.Warn)
	return m
}

// memCells draws hub's memory as 18 cells in two rows, coloured by who uses
// them, with a dashed line at 85%: past it, the last used cell and the line
// turn yellow.
func memCells(split []segment, used float64, warn bool) template.HTML {
	n := int(math.Round(used * hubCells))
	colors := make([]string, 0, hubCells)
	acc := 0.0
	for _, s := range split {
		acc += s.Percent / 100 * hubCells
		for len(colors) < int(math.Round(acc)) && len(colors) < n {
			colors = append(colors, s.Color)
		}
	}
	for len(colors) < n {
		colors = append(colors, "#4A4A4A")
	}
	line := "#A6A6A6"
	if warn && n > 0 {
		colors[n-1], line = cIdle, cIdle
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="glyph" role="img" aria-label="hub memory: %d of %d cells used" viewBox="0 0 88 46" fill="none">`, n, hubCells)
	for i := range hubCells {
		x, y := float64(i%9)*9.8, 6+18*(i/9)
		if i < n {
			fmt.Fprintf(&b, `<rect x="%.1f" y="%d" width="8.4" height="14" fill="%s"/>`, x, y, colors[i])
		} else {
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="7.4" height="13" stroke="%s"/>`, x+0.5, float64(y)+0.5, cDim)
		}
	}
	fmt.Fprintf(&b, `<path d="M68.3 22v20" stroke="%s" stroke-width="1.5" stroke-dasharray="2 2"/></svg>`, line)
	return template.HTML(b.String())
}

// agentFace is the agent tile's glyph: eyes closed when idle, open and lit
// while working, crossed red when the firewall just blocked it, dim when off.
func agentFace(mood string) template.HTML {
	body, tip, eyes, eyeColor := "#F2F2F2", `stroke="#6B6B6B"`, "M36 25h6M46 25h6", "#A6A6A6"
	switch mood {
	case "working":
		tip, eyes, eyeColor = `fill="`+cOn+`"`, "M39 21v8M49 21v8", cOn
	case "blocked":
		eyes, eyeColor = "M36 21l6 6M42 21l-6 6M46 21l6 6M52 21l-6 6", cBad
	case "needs":
		eyeColor = cIdle
	case "off":
		body, eyeColor = cLine, cLine
	}
	return template.HTML(fmt.Sprintf(`<svg class="glyph" role="img" aria-label="agent %s" viewBox="0 0 88 44" fill="none"><rect x="30" y="12" width="28" height="24" stroke="%s" stroke-width="2"/><path d="M44 5v7M25 20v8M63 20v8" stroke="%s" stroke-width="2"/><rect x="42.5" y="1.5" width="3" height="3" %s/><path d="%s" stroke="%s" stroke-width="2.4"/></svg>`,
		mood, body, body, tip, eyes, eyeColor))
}

// agentMark is the Agent page's large mark: lit green while Remote Control is
// connected, otherwise outlined in its state's colour with its eyes closed.
func agentMark(kind string) template.HTML {
	if kind == "up" {
		return template.HTML(`<svg class="mark" role="img" aria-label="agent mark lit: connected" viewBox="0 0 120 120" fill="none" stroke-linecap="square"><rect x="20" y="34" width="80" height="68" fill="#39E75F" opacity=".08"/><rect x="26" y="40" width="68" height="56" stroke="#39E75F" stroke-width="3"/><path d="M60 18v22M14 58v20M106 58v20" stroke="#39E75F" stroke-width="3"/><rect x="55" y="9" width="10" height="10" fill="#39E75F"/><path d="M47 60v14M73 60v14" stroke="#39E75F" stroke-width="5"/></svg>`)
	}
	c := map[string]string{"asleep": cIdle, "bad": cBad}[kind]
	if c == "" {
		c = cLine
	}
	return template.HTML(fmt.Sprintf(`<svg class="mark" role="img" aria-label="agent mark dark" viewBox="0 0 120 120" fill="none" stroke-linecap="square"><rect x="26" y="40" width="68" height="56" stroke="%[1]s" stroke-width="3"/><path d="M60 18v22M14 58v20M106 58v20" stroke="%[1]s" stroke-width="3"/><rect x="56.5" y="10.5" width="7" height="7" stroke="%[1]s" stroke-width="3"/><path d="M40 67h14M66 67h14" stroke="%[1]s" stroke-width="5"/></svg>`, c))
}

// appsGlyph is up to three apps as squares, each with its first letters.
func appsGlyph(apps []app) template.HTML {
	var b strings.Builder
	b.WriteString(`<svg class="glyph" role="img" aria-label="apps:`)
	for _, a := range apps {
		b.WriteString(" " + template.HTMLEscapeString(a.Name) + " " + a.Word + ",")
	}
	b.WriteString(`" viewBox="0 0 88 44" fill="none">`)
	for i, a := range apps {
		if i == 3 {
			break
		}
		x := 4 + i*29
		switch a.Kind {
		case "up":
			fmt.Fprintf(&b, `<rect x="%d" y="2" width="24" height="24" fill="%s"/>`, x, cOn)
		case "jobs":
			fmt.Fprintf(&b, `<rect x="%.1f" y="3.2" width="21" height="21" stroke="%s" stroke-width="2.5" stroke-dasharray="4 3"/>`, float64(x)+1.2, cIdle)
		case "asleep":
			fmt.Fprintf(&b, `<rect x="%.1f" y="3.2" width="21" height="21" stroke="%s" stroke-width="2.5"/>`, float64(x)+1.2, cIdle)
		default:
			fmt.Fprintf(&b, `<rect x="%.1f" y="3.2" width="21" height="21" stroke="%s" stroke-width="2.5"/>`, float64(x)+1.2, cLine)
		}
		fmt.Fprintf(&b, `<text x="%d" y="40" text-anchor="middle" font-family="JetBrains Mono, monospace" font-size="8.5" fill="#A6A6A6">%s</text>`, x+12, template.HTMLEscapeString(string([]rune(a.Name)[:min(3, len([]rune(a.Name)))])))
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// mark is a tile's state mark, top right: square kinds, a red cross or a
// yellow warning triangle.
func mark(kind string) template.HTML {
	switch kind {
	case "bad":
		return square("blocked", 10)
	case "warn":
		return template.HTML(`<svg aria-hidden="true" width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="` + cIdle + `" stroke-width="3"><path d="M12 3L22 20H2Z"/><path d="M12 10v4M12 16.5v1"/></svg>`)
	}
	return square(kind, 10)
}

// lastBlocked is the agent's latest blocked connection within d, if any.
func lastBlocked(st *hubdocker.Agent, now time.Time, d time.Duration) *hubdocker.Action {
	if st == nil {
		return nil
	}
	for i := len(st.Actions) - 1; i >= 0; i-- {
		a := st.Actions[i]
		if now.Sub(a.At) > d {
			return nil
		}
		if a.Kind == "blocked" {
			return &a
		}
	}
	return nil
}

var exitCode = regexp.MustCompile(` \(\d+\)`)

// stackDown words a stopped Stack's Docker status: "exited 4 minutes ago".
func stackDown(status string) string {
	if status == "stopped" || status == "" {
		return "not running"
	}
	return "not running · " + strings.ToLower(exitCode.ReplaceAllString(status, ""))
}

func buildAlerts(st Status, now time.Time, mem *hubMem, ag agentView) []alert {
	var out []alert
	for _, s := range st.HubProjects {
		if !s.Up && s.Name != hubdocker.AgentProject { // the agent has its own states; Stop is a choice
			out = append(out, alert{Bad: true, Title: prettyName(s.Name) + " down", Detail: stackDown(s.Status), Href: "/system"})
		}
	}
	if mem != nil && mem.Warn {
		out = append(out, alert{Title: "hub memory " + strconv.Itoa(mem.Percent) + "%", Detail: mem.Free + " free of " + mem.Total + " GB", Href: "/system"})
	}
	if ag.Present && !ag.Firewall {
		out = append(out, alert{Bad: true, Title: "agent firewall down", Detail: "the agent won’t start", Href: "/agent"})
	}
	if ag.Fix != "" {
		out = append(out, alert{Title: "agent " + ag.Word, Detail: "one step at a terminal", Href: "/agent"})
	}
	if b := lastBlocked(st.Agent, now, blockedNews); b != nil {
		out = append(out, alert{Bad: true, Title: "agent blocked: " + strings.TrimPrefix(b.Title, "connect "), Detail: clock(b.At) + " · firewall, as intended", Href: "/agent"})
	}
	return out
}

func buildTiles(st Status, now time.Time, state string, mem *hubMem, ag agentView, apps []app) []tile {
	hub := tile{Name: "hub", Href: "/system", Icon: icon("hub", 16), Mark: mark("up")}
	var notes []string
	if mem != nil {
		hub.Glyph, hub.Caption = mem.Cells, mem.Used+" of "+mem.Total+" GB"
		if mem.Warn {
			notes = append(notes, strconv.Itoa(mem.Percent)+"%")
		}
	}
	for _, s := range st.HubProjects {
		if !s.Up && s.Name != hubdocker.AgentProject {
			short := map[string]string{"homeassistant": "HA"}[s.Name]
			if short == "" {
				short = s.Name
			}
			notes = append(notes, short+" down")
		}
	}
	if len(notes) > 0 {
		hub.Mark, hub.Caption, hub.Tone = mark("warn"), strings.Join(notes, " · "), "warn"
	}

	at := tile{Name: "agent", Href: "/agent", Icon: icon("agent", 16)}
	working := false
	if st.Agent != nil {
		for i := len(st.Agent.Actions) - 1; i >= 0; i-- {
			if a := st.Agent.Actions[i]; a.Kind != "blocked" {
				working = now.Sub(a.At) < workingFor
				break
			}
		}
	}
	b := lastBlocked(st.Agent, now, blockedNews)
	switch {
	case !ag.Present:
		at.Mark, at.Glyph, at.Caption = mark("unknown"), agentFace("off"), "not set up"
	case !ag.Firewall:
		at.Mark, at.Glyph, at.Caption, at.Tone = mark("bad"), agentFace("off"), "firewall down", "bad"
	case b != nil:
		at.Mark, at.Glyph, at.Caption, at.Tone = mark("bad"), agentFace("blocked"), "blocked "+clock(b.At), "bad"
	case ag.Fix != "":
		at.Mark, at.Glyph, at.Caption, at.Tone = mark("asleep"), agentFace("needs"), ag.Word, "warn"
	case ag.Kind != "up":
		at.Mark, at.Glyph, at.Caption = mark("unknown"), agentFace("off"), ag.Word
	case working:
		at.Mark, at.Glyph, at.Caption = mark("up"), agentFace("working"), "working"
	default:
		at.Mark, at.Glyph, at.Caption = mark("up"), agentFace("idle"), "idle"
	}

	ap := tile{Name: "apps", Href: "/apps", Icon: icon("apps", 16), Glyph: appsGlyph(apps)}
	jobs := 0
	for _, a := range apps {
		if a.Kind == "jobs" {
			jobs += a.pending
		}
	}
	switch {
	case jobs > 0:
		ap.Mark, ap.Caption = mark("jobs"), strconv.Itoa(jobs)+" job"+plural(jobs)+" pending"
	case state == "awake":
		ap.Mark, ap.Caption = mark("up"), "up"
	case state == "unknown":
		ap.Mark, ap.Caption = mark("unknown"), "unknown"
	default:
		ap.Mark, ap.Caption = mark("asleep"), "asleep"
	}
	if len(apps) == 0 {
		ap.Caption = "no apps yet"
	}
	return []tile{hub, at, ap}
}

// tailnetDomain is the tailnet's DNS domain, from any route's URL
// ("https://immich.tail1.ts.net/" -> "tail1.ts.net").
func tailnetDomain(st Status) string {
	for _, r := range st.Routes {
		if u, err := url.Parse(r.URL); err == nil {
			if _, domain, ok := strings.Cut(u.Hostname(), "."); ok {
				return domain
			}
		}
	}
	return ""
}

// buildHubRows is System's list under hub: the hub program, then each of
// hub's Stacks.
func buildHubRows(st Status, programUp string, ag agentView) []hubRow {
	detail := "homelab and route nodes"
	if programUp != "" {
		detail += " · up " + programUp
	}
	rows := []hubRow{{Name: "hub program", Detail: detail, Up: true, Word: "up"}}
	domain := tailnetDomain(st)
	for _, s := range st.HubProjects {
		r := hubRow{Name: prettyName(s.Name), Up: s.Up, Word: "up"}
		if s.MemUsed > 0 {
			r.Detail = mb(s.MemUsed)
		}
		switch s.Name {
		case "homeassistant":
			if domain != "" {
				r.Href, r.External, r.LinkText = "https://hub."+domain+"/", true, "hub."+domain+" ↗"
			}
		case hubdocker.AgentProject:
			r.Href = "/agent"
			if ag.Mem != nil {
				r.Detail = ag.Word + " · " + ag.Mem.Used + " / " + ag.Mem.Total + " MB"
			} else {
				r.Detail = ag.Word
			}
			r.Up, r.Word = ag.Kind == "up", ag.Word
			if ag.Kind != "up" {
				r.Word = map[bool]string{true: "needs you", false: "off"}[ag.Fix != ""]
			}
			rows = append(rows, r)
			continue
		}
		if !s.Up {
			r.Detail, r.Word = stackDown(s.Status), "down"
		}
		rows = append(rows, r)
	}
	return rows
}

func actionRows(st *hubdocker.Agent, n int) []actionRow {
	var out []actionRow
	if st == nil {
		return nil
	}
	for i := len(st.Actions) - 1; i >= 0 && len(out) < n; i-- {
		a := st.Actions[i]
		r := actionRow{At: a.At, Tag: a.Kind, Title: a.Title, Mono: a.Kind == "cmd" || a.Kind == "edit"}
		switch a.Kind {
		case "blocked":
			r.Blocked, r.Title, r.Detail = true, "blocked: "+a.Title, "The sandbox firewall refused it, as intended."
		case "edit":
			r.Detail = map[string]string{"write": "wrote the file"}[a.Detail]
			if r.Detail == "" {
				r.Detail = "edited"
			}
		case "net":
			r.Detail = map[string]string{"search": "searched the web"}[a.Detail]
			if r.Detail == "" {
				r.Detail = "fetched"
			}
		case "session":
			r.Title, r.Detail = strings.TrimPrefix(a.Title, "session "), a.Detail
		default:
			r.Detail = a.Detail
		}
		out = append(out, r)
	}
	return out
}

// buildUsage charts the agent's peak memory and CPU per 5 min over the last
// day against its caps, so a build that nears the cap shows before it fails.
func buildUsage(st *hubdocker.Agent, now time.Time) *usageView {
	if len(st.Usage) == 0 || st.MemLimit == 0 {
		return nil
	}
	cpuCap := st.CPULimit
	if cpuCap == 0 {
		cpuCap = float64(runtime.NumCPU())
	}
	u := &usageView{Since: clock(st.Usage[0].At), CPUCap: strconv.FormatFloat(cpuCap, 'f', -1, 64), OOMKills: st.OOMKills}
	var peak hubdocker.Usage
	var peakCPU float64
	mem, cpu := make([]float64, len(st.Usage)), make([]float64, len(st.Usage))
	for i, b := range st.Usage {
		if b.Mem >= peak.Mem {
			peak = b
		}
		peakCPU = max(peakCPU, b.CPU)
		mem[i], cpu[i] = float64(b.Mem)/float64(st.MemLimit), b.CPU/cpuCap
	}
	u.PeakMem, u.PeakAt, u.PeakCPU = strconv.Itoa(int(peak.Mem>>20)), clock(peak.At), strconv.FormatFloat(peakCPU, 'f', 1, 64)
	u.Mem = usageChart("memory, peak "+u.PeakMem+" MB", st.Usage, mem, now)
	u.CPU = usageChart("CPU, peak "+u.PeakCPU+" cores", st.Usage, cpu, now)
	return u
}

// usageChart draws one bar per 5-min bucket of the last 24 h, each its share
// of the cap (the top edge, dashed); amber from 80 %.
func usageChart(label string, us []hubdocker.Usage, share []float64, now time.Time) template.HTML {
	const w, h, slots = 288.0, 48.0, 288
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="usage-chart" role="img" aria-label="%s" viewBox="0 0 %g %g" preserveAspectRatio="none" width="100%%" height="48">`, template.HTMLEscapeString(label), w, h)
	fmt.Fprintf(&b, `<path d="M0 0.5H%g" stroke="%s" stroke-dasharray="3 3" vector-effect="non-scaling-stroke"/>`, w, cLine)
	start := now.Add(-24 * time.Hour)
	for i, u := range us {
		x := u.At.Sub(start).Minutes() / 5 * (w / slots)
		bh := max(1, min(1, share[i])*(h-1))
		color := cOn
		if share[i] >= 0.8 {
			color = cIdle
		}
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s"/>`, x, h-bh, w/slots, bh, color)
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}
