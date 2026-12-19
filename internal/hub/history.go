package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/nikbogman/homelab/internal/status"
	"github.com/nikbogman/homelab/internal/sysinfo"
)

// What hub sees of compute: the probe that tells it Reachable, the history of
// wakes, suspends and finished Jobs, and its cached GET /health, all reported
// by Snapshot for GET /status.

// eventsKept is how far back GET /status reports wakes and suspends: the UI
// shows today, in the browser's time zone, so a day either side of hub's.
const eventsKept = 48 * time.Hour

// jobsCoalesce folds Jobs finishing close together into one event, so a
// batch of thumbnails reads as one line, not a hundred.
const jobsCoalesce = 10 * time.Minute

const computeRefresh = 10 * time.Minute

// hostState is what hub knows about compute, saved with the switches so
// that restarts keep today's history.
type hostState struct {
	Awake           *bool          `json:"awake,omitempty"` // nil until the first probe
	Since           time.Time      `json:"since,omitempty"`
	WokenBy         string         `json:"woken_by,omitempty"`
	LastWakeSeconds float64        `json:"last_wake_seconds,omitempty"`
	Events          []status.Event `json:"events,omitempty"`
	Compute         *sysinfo.Info  `json:"compute,omitempty"`
	ComputeAt       time.Time      `json:"compute_at,omitempty"`
}

// runProbe keeps hostState current by dialing the probe address every
// probeEvery, or every pollEvery while a wake is pending. ponytail: "awake"
// means that stack answers; a host up with the stack down reads as asleep.
func (p *Power) runProbe(ctx context.Context) {
	for {
		up := p.up(ctx, p.cfg.Probe)
		p.observe(up, time.Now())
		if up {
			go p.refreshCompute(ctx)
		}
		wait := p.probeEvery
		p.statusMu.Lock()
		if !p.pending.at.IsZero() && time.Since(p.pending.at) < p.wakeTimeout {
			wait = p.pollEvery
		}
		p.statusMu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-p.kick:
		case <-time.After(wait):
		}
	}
}

func (p *Power) observe(up bool, now time.Time) {
	p.statusMu.Lock()
	h := &p.host
	if h.Awake != nil && *h.Awake == up {
		p.statusMu.Unlock()
		return
	}
	first := h.Awake == nil
	h.Awake = &up
	h.Since = now
	if first {
		// No saved state: when it changed is unknown, so no event.
		p.statusMu.Unlock()
		p.save()
		return
	}
	if up {
		ev := status.Event{At: now, Type: "woke"}
		h.WokenBy = ""
		if w := p.pending; !w.at.IsZero() && now.Sub(w.at) < p.wakeTimeout {
			h.WokenBy = w.by
			h.LastWakeSeconds = now.Sub(w.at).Round(100 * time.Millisecond).Seconds()
			ev.By, ev.Seconds = h.WokenBy, h.LastWakeSeconds
		}
		h.Events = append(h.Events, ev)
	} else {
		h.Events = append(h.Events, status.Event{At: now, Type: "suspended", Reason: p.suspendReason, By: p.suspendBy})
		h.WokenBy = ""
		p.suspendReason, p.suspendBy = "", ""
	}
	p.pending = pendingWake{}
	h.Events = trimEvents(h.Events, now)
	p.statusMu.Unlock()
	p.save()
}

// trimEvents drops events older than eventsKept.
func trimEvents(evs []status.Event, now time.Time) []status.Event {
	for len(evs) > 0 && now.Sub(evs[0].At) > eventsKept {
		evs = evs[1:]
	}
	return evs
}

// refreshCompute keeps compute's GET /health in hostState, so the UI can show
// compute's hardware and disk while it sleeps.
func (p *Power) refreshCompute(ctx context.Context) {
	p.statusMu.Lock()
	fresh := time.Since(p.host.ComputeAt) < computeRefresh
	p.statusMu.Unlock()
	if fresh {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.ComputeURL+"/health", nil)
	if err != nil {
		return
	}
	resp, err := p.cfg.Client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	var info sysinfo.Info
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&info) != nil {
		return
	}
	p.statusMu.Lock()
	p.host.Compute, p.host.ComputeAt = &info, time.Now()
	p.statusMu.Unlock()
	p.save()
}

// JobsPending records homelab-jobs' latest counts. A Stack's count going down
// is Jobs finishing (done or dead), logged as a "jobs" event.
func (p *Power) JobsPending(counts map[string]int) {
	now := time.Now()
	p.statusMu.Lock()
	changed := false
	for stack, before := range p.jobsPending {
		if done := before - counts[stack]; done > 0 {
			p.host.Events = jobsDone(p.host.Events, stack, done, now)
			changed = true
		}
	}
	p.jobsPending = counts
	p.host.Events = trimEvents(p.host.Events, now)
	p.statusMu.Unlock()
	if changed {
		p.save()
	}
}

// jobsDone adds n to stack's latest "jobs" event if it's recent, else starts
// one.
func jobsDone(evs []status.Event, stack string, n int, now time.Time) []status.Event {
	for i := len(evs) - 1; i >= 0 && now.Sub(evs[i].At) < jobsCoalesce; i-- {
		if evs[i].Type == "jobs" && evs[i].Stack == stack {
			// Moved to the end, at now, so events stay in time order.
			n += evs[i].Count
			evs = append(evs[:i], evs[i+1:]...)
			break
		}
	}
	return append(evs, status.Event{At: now, Type: "jobs", Stack: stack, Count: n})
}

// Snapshot is Power's part of GET /status: compute's state and history,
// the switches, and pending Jobs.
func (p *Power) Snapshot() status.Status {
	p.statusMu.Lock()
	h := p.host
	st := status.Status{
		Awake: h.Awake, Since: h.Since, WokenBy: h.WokenBy, LastWakeSeconds: h.LastWakeSeconds,
		Events:      append([]status.Event{}, h.Events...),
		Compute:     h.Compute,
		ComputeAt:   h.ComputeAt,
		WakePending: !p.pending.at.IsZero() && time.Since(p.pending.at) < p.wakeTimeout,
		AutoWake:    p.autoWake.Load(),
		AutoSuspend: p.autoSuspend.Load(),
		JobsPending: map[string]int{},
	}
	for k, v := range p.jobsPending {
		st.JobsPending[k] = v
	}
	p.statusMu.Unlock()
	if st.Awake != nil && *st.Awake && p.autoWoken.Load() && st.AutoSuspend {
		t := time.Unix(0, p.idleAt.Load())
		st.SleepsAt = &t
		st.IdleWindowSeconds = time.Duration(p.idleWindow.Load()).Seconds()
	}
	return st
}
