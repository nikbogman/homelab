package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/nikbogman/homelab/internal/agent"
	"github.com/nikbogman/homelab/internal/httpresponse"
	"github.com/nikbogman/homelab/internal/hubstacks"
	"github.com/nikbogman/homelab/internal/routes"
	"github.com/nikbogman/homelab/internal/sysinfo"
)

// eventsKept is how far back GET /status reports wakes and suspends: the UI
// shows today, in the browser's time zone, so a day either side of hub's.
const eventsKept = 48 * time.Hour

// Event is a change in compute's state, as hub's probe saw it, or Jobs
// that finished.
type Event struct {
	At   time.Time `json:"at"`
	Type string    `json:"type"` // "woke", "suspended" or "jobs"
	// woke: who hub woke it for (empty if hub didn't), and how long
	// it took. suspended: who pressed Suspend, for reason "button".
	By      string  `json:"by,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`
	// suspended: "idle" (hub's idle suspend), "button" (the UI's
	// Suspend), or empty (the power button, or anything else).
	Reason string `json:"reason,omitempty"`
	// jobs: how many of Stack's Jobs left homelab-jobs' pending count.
	Stack string `json:"stack,omitempty"`
	Count int    `json:"count,omitempty"`
}

// jobsCoalesce folds Jobs finishing close together into one event, so a
// batch of thumbnails reads as one line, not a hundred.
const jobsCoalesce = 10 * time.Minute

// hostState is what hub knows about compute, saved with the switches
// so that restarts keep today's history. It's hub's own view: a probe of
// the first route's upstream every probeEvery, so it sees a suspend from the
// UI, hub or the power button alike.
type hostState struct {
	Awake           *bool     `json:"awake,omitempty"` // nil until the first probe
	Since           time.Time `json:"since,omitempty"`
	WokenBy         string    `json:"woken_by,omitempty"` // a route name or a tailnet login; empty if hub didn't send the wake
	LastWakeSeconds float64   `json:"last_wake_seconds,omitempty"`
	Events          []Event   `json:"events,omitempty"`
	// Compute is compute's GET /health from the last time compute was awake,
	// fetched at most every computeRefresh; ComputeAt is when.
	Compute   *sysinfo.Info `json:"compute,omitempty"`
	ComputeAt time.Time     `json:"compute_at,omitempty"`
}

const computeRefresh = 10 * time.Minute

type pendingWake struct {
	by string
	at time.Time
}

type routeStat struct {
	route routes.Route
	url   string
	last  atomic.Int64 // unix nanos of the latest request, 0 for none
}

// WakeRequested records that a magic packet just went out on by's behalf (a
// route name, or the caller's login for the UI's Wake), and probes fast until
// compute answers, so the wake's duration is measured to the probe interval.
func (g *Router) WakeRequested(by string) {
	g.statusMu.Lock()
	g.pending = pendingWake{by: by, at: time.Now()}
	g.statusMu.Unlock()
	select {
	case g.kick <- struct{}{}:
	default:
	}
}

// RunProbe keeps hostState current by dialing addr (a stack's upstream on
// compute's LAN IP) every probeEvery, or every pollEvery while a wake is
// pending. ponytail: "awake" means that stack answers; a host up with the
// stack down reads as asleep.
func (g *Router) RunProbe(ctx context.Context, addr string, probeEvery time.Duration) {
	for {
		up := g.up(ctx, addr)
		g.observe(up, time.Now())
		if up {
			go g.refreshCompute(ctx)
		}
		wait := probeEvery
		g.statusMu.Lock()
		if !g.pending.at.IsZero() && time.Since(g.pending.at) < g.wakeTimeout {
			wait = g.pollEvery
		}
		g.statusMu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-g.kick:
		case <-time.After(wait):
		}
	}
}

func (g *Router) observe(up bool, now time.Time) {
	g.statusMu.Lock()
	h := &g.host
	if h.Awake != nil && *h.Awake == up {
		g.statusMu.Unlock()
		return
	}
	first := h.Awake == nil
	h.Awake = &up
	h.Since = now
	if first {
		// No saved state: when it changed is unknown, so no event.
		g.statusMu.Unlock()
		g.save()
		return
	}
	if up {
		ev := Event{At: now, Type: "woke"}
		h.WokenBy = ""
		if p := g.pending; !p.at.IsZero() && now.Sub(p.at) < g.wakeTimeout {
			h.WokenBy = p.by
			h.LastWakeSeconds = now.Sub(p.at).Round(100 * time.Millisecond).Seconds()
			ev.By, ev.Seconds = h.WokenBy, h.LastWakeSeconds
		}
		h.Events = append(h.Events, ev)
	} else {
		h.Events = append(h.Events, Event{At: now, Type: "suspended", Reason: g.suspendReason, By: g.suspendBy})
		h.WokenBy = ""
		g.suspendReason, g.suspendBy = "", ""
	}
	g.pending = pendingWake{}
	g.trimEvents(now)
	g.statusMu.Unlock()
	g.save()
}

// trimEvents drops events older than eventsKept. Caller holds statusMu.
func (g *Router) trimEvents(now time.Time) {
	h := &g.host
	for len(h.Events) > 0 && now.Sub(h.Events[0].At) > eventsKept {
		h.Events = h.Events[1:]
	}
}

func (g *Router) setSuspend(reason, by string) {
	g.statusMu.Lock()
	g.suspendReason, g.suspendBy = reason, by
	g.statusMu.Unlock()
}

// refreshCompute keeps compute's GET /health in hostState, so the UI can show
// compute's hardware and disk while it sleeps.
func (g *Router) refreshCompute(ctx context.Context) {
	g.statusMu.Lock()
	fresh := time.Since(g.host.ComputeAt) < computeRefresh
	g.statusMu.Unlock()
	if fresh {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.computeURL+"/health", nil)
	if err != nil {
		return
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	var info sysinfo.Info
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&info) != nil {
		return
	}
	g.statusMu.Lock()
	g.host.Compute, g.host.ComputeAt = &info, time.Now()
	g.statusMu.Unlock()
	g.save()
}

// SetStacks records the stacks from the routes file, for GET /status.
func (g *Router) SetStacks(stacks []routes.Stack) {
	g.statusMu.Lock()
	defer g.statusMu.Unlock()
	g.stacks = stacks
}

// SetURLs fills each route's public URL once hub's node knows its tailnet
// domain: its own hostname for a hostname route, under self's for a path one.
func (g *Router) SetURLs(self, domain string) {
	g.statusMu.Lock()
	defer g.statusMu.Unlock()
	for _, s := range g.routeStats {
		if s.route.Path == "" {
			s.url = "https://" + s.route.Name + "." + domain + "/"
		} else {
			s.url = "https://" + self + "." + domain + s.route.Path + "/"
		}
	}
}

type routeStatus struct {
	Name        string     `json:"name"`
	URL         string     `json:"url"`
	Wake        bool       `json:"wake"`
	LastRequest *time.Time `json:"last_request"`
}

type status struct {
	hostState
	Events []Event `json:"events"`
	// SleepsAt is when hub will suspend compute if nothing uses it:
	// set only when hub did the waking and auto-suspend is on.
	SleepsAt          *time.Time     `json:"sleeps_at"`
	IdleWindowSeconds float64        `json:"idle_window_seconds"`
	WakePending       bool           `json:"wake_pending"`
	AutoWake          bool           `json:"wake"`
	AutoSuspend       bool           `json:"suspend"`
	Routes            []routeStatus  `json:"routes"`
	Stacks            []routes.Stack `json:"stacks"`
	// JobsPending is homelab-jobs' queued + running Jobs per Stack, as last pushed.
	JobsPending map[string]int `json:"jobs_pending"`
	// Hub is the machine; ProgramSince is when this program (hub) started.
	Hub          sysinfo.Info `json:"hub"`
	ProgramSince time.Time    `json:"program_since"`
	// Agent is the coding agent on hub (package agent), nil until it's read.
	Agent *agent.Status `json:"agent,omitempty"`
	// HubStacks are hub's own Stacks, up or not and their memory; ProgramMem
	// is this program's. The UI splits hub's memory by them.
	HubStacks  []hubstacks.Stack `json:"hub_stacks,omitempty"`
	ProgramMem uint64            `json:"program_mem,omitempty"`
}

// SetHubStacks adds hub's own Stacks to GET /status.
func (g *Router) SetHubStacks(stacks func() []hubstacks.Stack) {
	g.statusMu.Lock()
	defer g.statusMu.Unlock()
	g.hubStacks = stacks
}

// SetAgent adds the coding agent's status to GET /status.
func (g *Router) SetAgent(status func() *agent.Status) {
	g.statusMu.Lock()
	defer g.statusMu.Unlock()
	g.agent = status
}

// StatusHandler serves GET /status, everything the UI shows but Wake and
// Suspend themselves.
func (g *Router) StatusHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		httpresponse.WriteJSON(w, http.StatusOK, g.status())
	})
}

// StatusJSON is GET /status's body, for the pages hub renders (package ui).
func (g *Router) StatusJSON() []byte {
	b, _ := json.Marshal(g.status())
	return b
}

func (g *Router) status() status {
	g.statusMu.Lock()
	st := status{
		hostState:    g.host,
		Events:       append([]Event{}, g.host.Events...),
		WakePending:  !g.pending.at.IsZero() && time.Since(g.pending.at) < g.wakeTimeout,
		AutoWake:     g.autoWake.Load(),
		AutoSuspend:  g.autoSuspend.Load(),
		Routes:       []routeStatus{},
		Stacks:       append([]routes.Stack{}, g.stacks...),
		JobsPending:  map[string]int{},
		ProgramSince: g.started,
	}
	for k, v := range g.jobsPending {
		st.JobsPending[k] = v
	}
	for _, s := range g.routeStats {
		rs := routeStatus{Name: s.route.Name, URL: s.url, Wake: s.route.Wake}
		if n := s.last.Load(); n != 0 {
			t := time.Unix(0, n)
			rs.LastRequest = &t
		}
		st.Routes = append(st.Routes, rs)
	}
	agentStatus, hubStacks := g.agent, g.hubStacks
	g.statusMu.Unlock()
	if agentStatus != nil {
		st.Agent = agentStatus()
	}
	if hubStacks != nil {
		st.HubStacks = hubStacks()
	}
	st.ProgramMem = hubstacks.ProgramMem()
	st.Hub = sysinfo.Read("")
	if st.Awake != nil && *st.Awake && g.autoWoken.Load() && st.AutoSuspend {
		t := time.Unix(0, g.idleAt.Load())
		st.SleepsAt = &t
		st.IdleWindowSeconds = time.Duration(g.idleWindow.Load()).Seconds()
	}
	return st
}
