// Package ui is homelab's control page, rendered by the hub program: Go
// templates over the same data as GET /status, plus a small script that
// refreshes the page and sends Wake, Suspend and the switches. Pages are
// real paths: /, /apps, /apps/{name}, /activity, /agent, /system, /settings.
package ui

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"html/template"
	"io/fs"
	"log"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nikbogman/homelab/internal/agent"
	"github.com/nikbogman/homelab/internal/hubstacks"
	"github.com/nikbogman/homelab/internal/routes"
	"github.com/nikbogman/homelab/internal/sysinfo"
)

//go:embed static templates
var files embed.FS

// Status is GET /status as the pages read it.
type Status struct {
	Awake             *bool             `json:"awake"`
	Since             time.Time         `json:"since"`
	WokenBy           string            `json:"woken_by"`
	LastWakeSeconds   float64           `json:"last_wake_seconds"`
	Events            []Event           `json:"events"`
	SleepsAt          *time.Time        `json:"sleeps_at"`
	IdleWindowSeconds float64           `json:"idle_window_seconds"`
	WakePending       bool              `json:"wake_pending"`
	AutoWake          bool              `json:"wake"`
	AutoSuspend       bool              `json:"suspend"`
	Routes            []Route           `json:"routes"`
	Stacks            []routes.Stack    `json:"stacks"`
	JobsPending       map[string]int    `json:"jobs_pending"`
	Hub               sysinfo.Info      `json:"hub"`
	ProgramSince      time.Time         `json:"program_since"`
	Compute           *sysinfo.Info     `json:"compute"`
	ComputeAt         time.Time         `json:"compute_at"`
	Agent             *agent.Status     `json:"agent"`
	HubStacks         []hubstacks.Stack `json:"hub_stacks"`
	ProgramMem        uint64            `json:"program_mem"`
}

type Event struct {
	At      time.Time `json:"at"`
	Type    string    `json:"type"`
	By      string    `json:"by"`
	Seconds float64   `json:"seconds"`
	Reason  string    `json:"reason"`
	Stack   string    `json:"stack"`
	Count   int       `json:"count"`
}

type Route struct {
	Name        string     `json:"name"`
	URL         string     `json:"url"`
	Wake        bool       `json:"wake"`
	LastRequest *time.Time `json:"last_request"`
}

// Handler serves the pages and their static files.
type Handler struct {
	status  func() []byte // GET /status's body
	now     func() time.Time
	tmpl    *template.Template
	static  http.Handler
	version string // of the static files, so a new release isn't served from cache
}

func New(status func() []byte) *Handler {
	h := &Handler{status: status, now: time.Now}
	sum := sha256.New()
	for _, f := range []string{"static/style.css", "static/ui.js"} {
		b, _ := files.ReadFile(f)
		sum.Write(b)
	}
	h.version = hex.EncodeToString(sum.Sum(nil))[:10]
	h.tmpl = template.Must(template.New("").Funcs(template.FuncMap{
		"square": square, "icon": icon, "clock": clock,
		"v":         func() string { return h.version },
		"stateWord": func(kind string) string { return stateWord[kind] },
		"tabs":      func() [][3]string { return tabs },
		// The apps tile labels each square with the app's first three letters.
		"short": func(name string) string { return string([]rune(name)[:min(3, len([]rune(name)))]) },
	}).ParseFS(files, "templates/*.html"))
	sub, _ := fs.Sub(files, "static")
	h.static = http.StripPrefix("/static/", http.FileServerFS(sub))
	return h
}

// Mount adds the pages and /static/ to mux, each behind auth.
// ponytail: a stack with a path route named like a page (apps, activity,
// agent, system, settings, static) would clash; none does.
func (h *Handler) Mount(mux *http.ServeMux, auth func(http.Handler) http.Handler) {
	mux.Handle("GET /static/", auth(h.static))
	for pattern, page := range map[string]string{
		"GET /{$}": "home", "GET /apps": "apps", "GET /apps/{name}": "app",
		"GET /activity": "activity", "GET /agent": "agent", "GET /system": "system", "GET /settings": "settings",
	} {
		mux.Handle(pattern, auth(h.page(page)))
	}
}

// page renders one page: the whole document, or with X-Partial just #app's
// contents, which ui.js swaps in on each refresh.
func (h *Handler) page(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var st Status
		if err := json.Unmarshal(h.status(), &st); err != nil {
			http.Error(w, "hub status: "+err.Error(), http.StatusInternalServerError)
			return
		}
		m := build(st, h.now(), name, r.PathValue("name"), r.URL.Query())
		if name == "app" && m.App == nil {
			w.WriteHeader(http.StatusNotFound)
		}
		tmpl := "document"
		if r.Header.Get("X-Partial") != "" {
			tmpl = "app"
		}
		var buf bytes.Buffer
		if err := h.tmpl.ExecuteTemplate(&buf, tmpl, m); err != nil {
			log.Printf("ui: %s: %v", name, err)
			http.Error(w, "render failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(buf.Bytes())
	})
}

var tabs = [][3]string{{"home", "Home", "/"}, {"apps", "Apps", "/apps"}, {"activity", "Activity", "/activity"}, {"agent", "Agent", "/agent"}, {"system", "System", "/system"}}

// ---- The model the templates read ----

type model struct {
	Page, Tab, Title string
	State            string // awake | asleep | waking | unknown
	Hero             hero
	Apps             []app
	App              *app
	AppName          string
	AppsLine         string
	Hub              hubView
	Activity         activity
	Compute          computeView
	Agent            agentView
	Clock            string // hub's time, in the header
	Alerts           []alert
	Tiles            []tile
	HubMem           *hubMem
	HubRows          []hubRow
	AutoWake         bool
	AutoSuspend      bool
}

type hero struct {
	Chip                template.HTML
	Kind, Word, Why     string
	Timer               string
	TimerMono           bool // a countdown while awake; a sentence while asleep
	CanWake, CanSuspend bool
	WakeLabel           string
}

type app struct {
	Name, Kind, Word, Host, URL, LastRequest, Services, Jobs string
	Routed, Wake                                             bool
	pending                                                  int
}

type hubView struct {
	Model, Up, ProgramUp string
	Mem                  *meter
}

type meter struct {
	Used, Total, Unit string
	Percent           float64
}

func newMeter(used, total uint64) *meter {
	if total == 0 {
		return nil
	}
	return &meter{Used: gb(used), Total: gb(total), Unit: "GB", Percent: min(100, float64(used)/float64(total)*100)}
}

// agentView is the coding agent on hub (/agent, and its Home tile).
type agentView struct {
	Present            bool
	Kind, Word, Remote string // the state square and word; Remote Control in words
	Up, Started        string
	URL                string // the Remote Control session, to open in Claude
	Mem                *meter
	Firewall           bool
	CanStop, CanStart  bool
	Fix, FixCommand    string // what to do when it needs you
	Container          string
	Session            string // under the state word
	Mark               template.HTML
	Rows               []actionRow // the last few, newest first
	MemNote            string
}

func buildAgent(st *agent.Status, now time.Time) agentView {
	if st == nil || st.State == "missing" {
		return agentView{}
	}
	a := agentView{Present: true, Container: agent.Container, Firewall: st.Firewall}
	login := "ssh -t root@hub docker exec -it -w /work " + agent.Container + " claude"
	switch {
	case st.State == "stopped":
		a.Kind, a.Word, a.Remote = "unknown", "stopped", "off"
	case st.State != "running":
		a.Kind, a.Word, a.Remote = "unknown", "restarting", "off"
	case st.Remote == "connected":
		a.Kind, a.Word, a.Remote = "up", "running", "connected"
		a.URL = st.SessionURL
	case st.Remote == "signed_out":
		a.Kind, a.Word, a.Remote = "asleep", "needs sign-in", "signed out"
		a.Fix, a.FixCommand = "Sign in to Claude once from a terminal, with /login. It stays signed in after that.", login
	case st.Remote == "untrusted":
		a.Kind, a.Word, a.Remote = "asleep", "needs trust", "waiting for folder trust"
		a.Fix, a.FixCommand = "Open Claude once from a terminal and trust /work.", login
	case st.Remote == "not_enabled":
		a.Kind, a.Word, a.Remote = "asleep", "needs a yes", "not enabled"
		a.Fix, a.FixCommand = "Run Remote Control once from a terminal and answer y.", "ssh -t root@hub docker exec -it -w /work "+agent.Container+" claude remote-control"
	default:
		a.Kind, a.Word, a.Remote = "unknown", "starting", "starting"
	}
	if st.State == "running" {
		a.Up = duration(now.Sub(st.StartedAt))
		a.Started = clock(st.StartedAt)
		if st.MemLimit > 0 {
			a.Mem = &meter{Used: strconv.Itoa(int(st.MemUsed >> 20)), Total: strconv.Itoa(int(st.MemLimit >> 20)), Unit: "MB",
				Percent: min(100, float64(st.MemUsed)/float64(st.MemLimit)*100)}
		}
	}
	a.Rows = actionRows(st, 5)
	a.Mark = agentMark(a.Kind)
	if !st.Firewall {
		a.Mark = agentMark("bad")
	}
	switch {
	case a.Kind == "up":
		a.Session = "session " + a.Up + " · Remote Control"
	case a.Up != "":
		a.Session = "up " + a.Up + " · Remote Control " + a.Remote
	default:
		a.Session = "Remote Control " + a.Remote
	}
	if a.Mem != nil {
		a.MemNote = "Docker kills it at " + a.Mem.Total + " MB, so Home Assistant keeps its memory."
	}
	a.CanStop = st.State != "stopped"
	a.CanStart = st.State == "stopped" && st.Firewall
	return a
}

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

type computeView struct {
	Kind, Since, LastWake, Hardware, AsOf string
	Disk                                  *meter
}

func build(st Status, now time.Time, page, appName string, q url.Values) model {
	known := st.Awake != nil
	awake := known && *st.Awake
	state := "unknown"
	switch {
	case st.WakePending && !awake:
		state = "waking"
	case known && awake:
		state = "awake"
	case known:
		state = "asleep"
	}
	m := model{Page: page, Tab: page, State: state, AppName: appName, AutoWake: st.AutoWake, AutoSuspend: st.AutoSuspend}
	switch page {
	case "app":
		m.Tab = "apps"
	case "settings":
		m.Tab = "system"
	}
	m.Hero = buildHero(st, now, state)
	m.Apps = buildApps(st, now, known, awake)
	for i := range m.Apps {
		if m.Apps[i].Name == appName {
			m.App = &m.Apps[i]
		}
	}
	m.AppsLine = appsLine(m.Apps, state)
	m.Hub = hubView{Model: st.Hub.Model, Mem: newMeter(st.Hub.MemTotal-st.Hub.MemAvailable, st.Hub.MemTotal)}
	if st.Hub.UptimeSeconds > 0 {
		m.Hub.Up = uptime(st.Hub.UptimeSeconds)
	}
	if !st.ProgramSince.IsZero() {
		m.Hub.ProgramUp = uptime(now.Sub(st.ProgramSince).Seconds())
	}
	if page == "activity" {
		m.Activity = buildActivity(st, now, known, awake, q)
	}
	m.Compute = buildCompute(st, now, state)
	m.Agent = buildAgent(st.Agent, now)
	m.Clock = clock(now)
	m.HubMem = buildHubMem(st)
	m.Alerts = buildAlerts(st, now, m.HubMem, m.Agent)
	m.Tiles = buildTiles(st, now, state, m.HubMem, m.Agent, m.Apps)
	m.HubRows = buildHubRows(st, m.Hub.ProgramUp, m.Agent)
	return m
}

func buildHero(st Status, now time.Time, state string) hero {
	h := hero{Chip: chip(state, 0), WakeLabel: "Wake"}
	switch state {
	case "unknown":
		h.Kind, h.Word, h.Why = "unknown", "unknown", "hub hasn’t reached compute yet"
	case "waking":
		h.Kind, h.Word, h.Why, h.WakeLabel = "asleep", "waking…", "usually under 10 s", "Waking…"
	case "awake":
		lit := pinsLit(st.SleepsAt, st.IdleWindowSeconds, now)
		h.Chip = chip(state, lit)
		h.Kind, h.Word = "up", "awake"
		ago := duration(now.Sub(st.Since))
		if st.WokenBy != "" {
			h.Why = wokeBy(st.WokenBy) + " · " + ago + " ago"
		} else {
			h.Why = "up " + ago
		}
		switch {
		case st.SleepsAt != nil && st.SleepsAt.Sub(now) > time.Minute:
			h.Timer = "sleeps in " + duration(st.SleepsAt.Sub(now))
		case st.SleepsAt != nil:
			h.Timer = "sleeps any moment"
		case st.AutoSuspend:
			h.Timer = "stays on until you suspend it"
		default:
			h.Timer = "auto-suspend is off"
		}
	default:
		h.Kind, h.Word = "asleep", "asleep"
		h.Why = "suspended " + clock(st.Since)
		for i := len(st.Events) - 1; i >= 0; i-- {
			if e := st.Events[i]; e.Type == "suspended" {
				if e.Reason == "idle" {
					h.Why += ", idle"
				}
				break
			}
		}
		wakes := false
		for _, r := range st.Routes {
			wakes = wakes || r.Wake
		}
		if st.AutoWake && wakes {
			h.Timer = "Opening an app wakes it"
			if st.LastWakeSeconds > 0 {
				h.Timer += " in ~" + strconv.Itoa(int(math.Round(st.LastWakeSeconds))) + nbsp + "s"
			}
		}
	}
	h.TimerMono = state == "awake"
	h.CanWake = state == "asleep" || state == "unknown"
	h.CanSuspend = state == "awake"
	return h
}

func buildApps(st Status, now time.Time, known, awake bool) []app {
	stacks := st.Stacks
	if len(stacks) == 0 { // an older hub only knows its routes
		for _, r := range st.Routes {
			stacks = append(stacks, routes.Stack{Name: r.Name, Services: []routes.Service{{Name: r.Name}}})
		}
	}
	byName := map[string]Route{}
	for _, r := range st.Routes {
		byName[r.Name] = r
	}
	var out []app
	for _, s := range stacks {
		jobs := st.JobsPending[s.Name]
		a := app{Name: s.Name, pending: jobs}
		switch {
		case !known:
			a.Kind = "unknown"
		case awake && jobs > 0:
			a.Kind = "jobs"
		case awake:
			a.Kind = "up"
		default:
			a.Kind = "asleep"
		}
		a.Word = stateWord[a.Kind]
		if a.Kind == "jobs" {
			a.Word = strconv.Itoa(jobs) + " pending"
		}
		switch {
		case jobs == 0:
			a.Jobs = "none pending"
		case awake:
			a.Jobs = strconv.Itoa(jobs) + " pending"
		default:
			a.Jobs = strconv.Itoa(jobs) + " pending · run once compute is awake"
		}
		var names []string
		for _, sv := range s.Services {
			names = append(names, sv.Name)
		}
		sort.Strings(names)
		a.Services = strings.Join(names, ", ")
		if r, ok := byName[s.Name]; ok {
			a.Routed, a.Wake, a.URL = true, r.Wake, r.URL
			if u, err := url.Parse(r.URL); err == nil {
				a.Host = u.Host
			}
			a.LastRequest = "none since hub started"
			if r.LastRequest != nil {
				a.LastRequest = clock(*r.LastRequest) + " · " + duration(now.Sub(*r.LastRequest)) + " ago"
			}
		}
		out = append(out, a)
	}
	return out
}

func appsLine(apps []app, state string) string {
	if len(apps) == 0 {
		return "no apps yet"
	}
	jobs := 0
	for _, a := range apps {
		if a.Kind == "jobs" {
			jobs += a.pending
		}
	}
	if jobs > 0 {
		return strconv.Itoa(jobs) + " Job" + plural(jobs) + " pending"
	}
	word := map[string]string{"awake": " up", "asleep": " asleep", "waking": " asleep"}[state]
	return strconv.Itoa(len(apps)) + " app" + plural(len(apps)) + word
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

func buildCompute(st Status, now time.Time, state string) computeView {
	c := computeView{Kind: map[string]string{"awake": "up", "unknown": "unknown"}[state]}
	if c.Kind == "" {
		c.Kind = "asleep"
	}
	if st.Awake != nil {
		c.Since = clock(st.Since) + " · " + duration(now.Sub(st.Since))
	}
	for i := len(st.Events) - 1; i >= 0; i-- {
		if e := st.Events[i]; e.Type == "woke" {
			c.LastWake = clock(e.At) + " · " + eventLine(e).Detail
			break
		}
	}
	if info := st.Compute; info != nil {
		var parts []string
		// "AMD Ryzen 3 3250U with Radeon Graphics" -> "AMD Ryzen 3 3250U"
		if cpu, _, _ := strings.Cut(info.CPU, " with "); cpu != "" {
			parts = append(parts, cpu)
		}
		if info.MemTotal > 0 {
			parts = append(parts, strconv.Itoa(int(math.Round(float64(info.MemTotal)/(1<<30))))+" GB")
		}
		if info.OS != "" {
			parts = append(parts, info.OS)
		}
		c.Hardware = strings.Join(parts, " · ")
		if info.Disk != nil {
			c.Disk = newMeter(info.Disk.Used, info.Disk.Total)
		}
		if state != "awake" && !st.ComputeAt.IsZero() {
			c.AsOf = clock(st.ComputeAt)
		}
	}
	return c
}
