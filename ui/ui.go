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
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"time"

	"github.com/nikbogman/homelab/internal/status"
)

//go:embed static templates
var files embed.FS

// The pages read hub's status as it is, in-process: no copy of its shape.
type (
	Status = status.Status
	Event  = status.Event
	Route  = status.Route
)

// Handler serves the pages and their static files.
type Handler struct {
	status  func() Status // the same as GET /status
	now     func() time.Time
	tmpl    *template.Template
	static  http.Handler
	version string // of the static files, so a new release isn't served from cache
}

func New(st func() Status) *Handler {
	h := &Handler{status: st, now: time.Now}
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

// Mux is where Mount adds the pages: an *http.ServeMux, or hub's, which
// keeps every path under routes.Reserved so no path route can clash.
type Mux interface {
	Handle(pattern string, handler http.Handler)
}

// Mount adds the pages and /static/ to mux, each behind auth.
func (h *Handler) Mount(mux Mux, auth func(http.Handler) http.Handler) {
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
		m := build(h.status(), h.now(), name, r.PathValue("name"), r.URL.Query())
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
