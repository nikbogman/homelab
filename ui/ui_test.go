package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nikbogman/homelab/internal/hubdocker"
	"github.com/nikbogman/homelab/internal/routes"
	"github.com/nikbogman/homelab/internal/sysinfo"
)

func at(h, m int) time.Time {
	y, mo, d := time.Now().Date()
	return time.Date(y, mo, d, h, m, 0, 0, time.Local)
}

func TestAwakeSpans(t *testing.T) {
	day := func(evs []Event, awake bool, since, now time.Time) time.Duration {
		return awakeFor(awakeSpans(evs, awake, since, startOfDay(now), now))
	}
	evs := []Event{{At: at(10, 0), Type: "woke"}, {At: at(10, 30), Type: "jobs"}, {At: at(11, 0), Type: "suspended"}, {At: at(14, 0), Type: "woke"}}
	if d := day(evs, true, at(14, 0), at(15, 0)); d != 2*time.Hour {
		t.Fatalf("intervals add up: %v", d)
	}
	if d := day([]Event{{At: at(2, 0), Type: "suspended"}}, false, at(2, 0), at(9, 0)); d != 2*time.Hour {
		t.Fatalf("awake since before midnight counts from midnight: %v", d)
	}
	if d := day(nil, true, at(8, 0), at(9, 0)); d != time.Hour {
		t.Fatalf("no events: from since: %v", d)
	}
	if d := day(nil, false, at(8, 0), at(9, 0)); d != 0 {
		t.Fatalf("no events, asleep: %v", d)
	}
}

func TestPinsLit(t *testing.T) {
	now := at(12, 0)
	half := now.Add(10 * time.Minute)
	if n := pinsLit(&half, 1200, now); n != 8 {
		t.Fatalf("half the window: %d", n)
	}
	if n := pinsLit(nil, 0, now); n != pins {
		t.Fatalf("nothing will suspend it: %d", n)
	}
}

func TestEventLines(t *testing.T) {
	for _, c := range []struct {
		e    Event
		want string
	}{
		{Event{Type: "woke", By: "immich", Seconds: 6.8}, "immich request · up in 6.8 s"},
		{Event{Type: "woke", By: "nik@github"}, "Wake from nik"},
		{Event{Type: "suspended", Reason: "idle"}, "idle"},
		{Event{Type: "suspended", Reason: "button", By: "nik@github"}, "Suspend button · nik"},
		{Event{Type: "jobs", Stack: "immich", Count: 12}, "12 Jobs"},
	} {
		if got := eventLine(c.e).Detail; got != c.want {
			t.Errorf("%+v: got %q, want %q", c.e, got, c.want)
		}
	}
	if got := eventLine(Event{Type: "jobs", Stack: "immich", Count: 12}).Title; got != "jobs done: immich" {
		t.Errorf("jobs title %q", got)
	}
	if uptime(41*86400+6*3600) != "41 d 6 h" || gb(1288490189) != "1.2" || gb(412<<30) != "412" {
		t.Error("formatting")
	}
}

func fakeStatus(awake bool) Status {
	now := time.Now()
	sleeps := now.Add(9 * time.Minute)
	st := Status{
		Awake: &awake, Since: now.Add(-18 * time.Minute), WokenBy: "immich", LastWakeSeconds: 6.8,
		AutoWake: true, AutoSuspend: true, IdleWindowSeconds: 1200,
		Routes: []Route{{Name: "immich", URL: "https://immich.tail1.ts.net/", Wake: true}},
		Stacks: []routes.Stack{{Name: "immich", Services: []routes.Service{{Name: "server"}}}, {Name: "db", Services: []routes.Service{{Name: "postgres"}}}},
		Events: []Event{
			{At: now.Add(-300 * time.Minute), Type: "woke", By: "nik@github", Seconds: 6.4},
			{At: now.Add(-280 * time.Minute), Type: "jobs", Stack: "immich", Count: 12},
			{At: now.Add(-260 * time.Minute), Type: "suspended", Reason: "idle"},
		},
		JobsPending:  map[string]int{"immich": 3},
		Hub:          sysinfo.Info{Model: "H96 Max", MemTotal: 1800 << 20, MemAvailable: 600 << 20, UptimeSeconds: 86400},
		ProgramSince: now.Add(-time.Hour),
		Compute:      &sysinfo.Info{CPU: "AMD Ryzen 3 3250U with Radeon Graphics", MemTotal: 8 << 30, OS: "Ubuntu 26.04 LTS", Disk: &sysinfo.Disk{Path: "/mnt/hdd", Used: 412 << 30, Total: 931 << 30}},
		ComputeAt:    now.Add(-time.Hour),
	}
	if awake {
		st.SleepsAt = &sleeps
	}
	return st
}

func get(t *testing.T, h http.Handler, path string, partial bool) (int, string) {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	if partial {
		req.Header.Set("X-Partial", "1")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func TestPagesRender(t *testing.T) {
	for _, awake := range []bool{true, false} {
		mux := http.NewServeMux()
		New(func() Status { return fakeStatus(awake) }).Mount(mux, func(h http.Handler) http.Handler { return h })
		for path, want := range map[string]string{
			"/":                        "compute",
			"/apps":                    "wakes compute",
			"/apps/immich":             "Open immich",
			"/activity?filter=jobs":    "jobs done: immich",
			"/activity?yesterday=1":    "Today",
			"/system":                  "AMD Ryzen 3 3250U · 8 GB · Ubuntu 26.04 LTS",
			"/settings":                "Auto-suspend",
			"/agent":                   "No agent on hub",
			"/static/style.css":        "--ground",
			"/static/ui.js":            "X-Partial",
			"/static/site.webmanifest": "homelab",
		} {
			code, body := get(t, mux, path, false)
			if code != 200 || !strings.Contains(body, want) {
				t.Errorf("awake=%v %s: %d, want %q in it", awake, path, code, want)
			}
		}
		if _, body := get(t, mux, "/", true); strings.Contains(body, "<html") || !strings.Contains(body, `class="tabs"`) {
			t.Errorf("partial should be #app's contents only")
		}
		if code, _ := get(t, mux, "/apps/nope", false); code != 404 {
			t.Errorf("unknown app: %d", code)
		}
	}
}

func TestHeroAsleepSaysWhyAndHowFast(t *testing.T) {
	mux := http.NewServeMux()
	New(func() Status { return fakeStatus(false) }).Mount(mux, func(h http.Handler) http.Handler { return h })
	_, body := get(t, mux, "/", false)
	if !strings.Contains(body, ", idle") || !strings.Contains(body, "Opening an app wakes it in ~7"+nbsp+"s") {
		t.Fatalf("asleep hero: %s", body)
	}
}

func TestAgentPage(t *testing.T) {
	started := time.Now().Add(-42 * time.Minute)
	page := func(a hubdocker.Agent) string {
		st := fakeStatus(false)
		st.Agent = &a
		mux := http.NewServeMux()
		New(func() Status { return st }).Mount(mux, func(h http.Handler) http.Handler { return h })
		_, body := get(t, mux, "/agent", false)
		_, home := get(t, mux, "/", false)
		return body + home
	}
	for _, c := range []struct {
		st   hubdocker.Agent
		want []string
	}{
		{hubdocker.Agent{State: "running", StartedAt: started, MemUsed: 410 << 20, MemLimit: 640 << 20, Firewall: true, Remote: "connected", SessionURL: "https://claude.ai/code/session_1",
			CPULimit: 2, OOMKills: 1, Usage: []hubdocker.Usage{{At: started, Mem: 200 << 20, CPU: 0.4}, {At: started.Add(5 * time.Minute), Mem: 530 << 20, CPU: 1.9}}},
			[]string{"peak <span class=\"hi\">530</span> MB at " + clock(started.Add(5*time.Minute)), "peak <span class=\"hi\">1.9</span> of 2 cores", `fill="#C9A400"`, "1 process killed for memory", "running", "Open in Claude", "https://claude.ai/code/session_1", `<span class="hi">410</span> / 640 MB cap`, "session 42 min · Remote Control", `href="/agent"`, "idle"}},
		{hubdocker.Agent{State: "running", StartedAt: started, Firewall: true, Remote: "signed_out"},
			[]string{"needs sign-in", "It needs you once", "docker exec -it -w /work agent-agent-1 claude"}},
		{hubdocker.Agent{State: "stopped", Firewall: true}, []string{"stopped", `data-post="/agent/start" data-busy="Starting…">`}},
		{hubdocker.Agent{State: "stopped"}, []string{"down: the agent won’t start", "firewall down", `data-post="/agent/start" data-busy="Starting…" disabled`}},
	} {
		body := page(c.st)
		for _, w := range c.want {
			if !strings.Contains(body, w) {
				t.Errorf("%+v: want %q", c.st, w)
			}
		}
	}
}

func TestAgentActions(t *testing.T) {
	now := time.Now()
	st := fakeStatus(false)
	st.Agent = &hubdocker.Agent{State: "running", Firewall: true, Actions: []hubdocker.Action{
		{At: now.Add(-9 * time.Minute), Kind: "session", Title: "session started"},
		{At: now.Add(-8 * time.Minute), Kind: "cmd", Title: "go test ./..."},
		{At: now.Add(-7 * time.Minute), Kind: "blocked", Title: "connect 192.168.0.196:5432", Detail: "blocked by the sandbox firewall"},
		{At: now.Add(-6 * time.Minute), Kind: "edit", Title: "/work/a.go", Detail: "edit"},
	}}
	mux := http.NewServeMux()
	New(func() Status { return st }).Mount(mux, func(h http.Handler) http.Handler { return h })
	_, page := get(t, mux, "/agent", false)
	if !strings.Contains(page, "Last 5 actions") || strings.Index(page, "/work/a.go") > strings.Index(page, "go test ./...") {
		t.Errorf("agent page: newest first")
	}
	_, agentLog := get(t, mux, "/activity?filter=agent", false)
	_, all := get(t, mux, "/activity", false)
	for _, w := range []string{"go test ./...", "connect 192.168.0.196:5432", "edited", "session started"} {
		if !strings.Contains(agentLog, w) {
			t.Errorf("agent filter: want %q", w)
		}
	}
	if strings.Contains(all, "go test ./...") || !strings.Contains(all, "connect 192.168.0.196:5432") || !strings.Contains(all, "session started") {
		t.Errorf("All: blocked connections and sessions, not every command")
	}
}

func TestHomeAlertsAndTiles(t *testing.T) {
	now := time.Now()
	st := fakeStatus(true)
	st.Hub.MemTotal, st.Hub.MemAvailable = 1800<<20, 160<<20 // 91% used
	st.ProgramMem = 40 << 20
	st.HubProjects = []hubdocker.Project{
		{Name: "homeassistant", Up: false, Status: "Exited (137) 4 minutes ago"},
		{Name: "agent", Up: true, MemUsed: 410 << 20},
	}
	st.Agent = &hubdocker.Agent{State: "running", Firewall: true, Remote: "connected", Actions: []hubdocker.Action{
		{At: now.Add(-7 * time.Minute), Kind: "blocked", Title: "connect 192.168.0.196:5432"},
	}}
	mux := http.NewServeMux()
	New(func() Status { return st }).Mount(mux, func(h http.Handler) http.Handler { return h })
	_, home := get(t, mux, "/", false)
	for _, w := range []string{"3 need attention", "Home Assistant down", "not running · exited 4 minutes ago", "hub memory 91%", "160 MB free of 1.8 GB",
		"agent blocked: 192.168.0.196:5432", "91% · HA down", "blocked " + clock(now.Add(-7*time.Minute)), "agent blocked"} {
		if !strings.Contains(home, w) {
			t.Errorf("home: want %q", w)
		}
	}
	_, system := get(t, mux, "/system", false)
	for _, w := range []string{"agent 410 MB", "hub program 40 MB", "system ", "91% used", "160 MB</span> free", "Home Assistant"} {
		if !strings.Contains(system, w) {
			t.Errorf("system: want %q", w)
		}
	}
}
