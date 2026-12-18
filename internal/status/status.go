// Package status is GET /status: everything the UI shows, as the hub program
// assembles it (hub.Homelab.Status) and the UI's pages read it (package ui),
// in-process, as one value. JSON is only for GET /status and hub's state file.
package status

import (
	"time"

	"github.com/nikbogman/homelab/internal/hubdocker"
	"github.com/nikbogman/homelab/internal/routes"
	"github.com/nikbogman/homelab/internal/sysinfo"
)

type Status struct {
	// Awake is whether compute answers hub's probe: nil until the first one.
	Awake *bool     `json:"awake,omitempty"`
	Since time.Time `json:"since,omitempty"`
	// WokenBy is who hub woke compute for: a route name, a Stack with Jobs or
	// a tailnet login; empty if hub didn't send the wake.
	WokenBy         string  `json:"woken_by,omitempty"`
	LastWakeSeconds float64 `json:"last_wake_seconds,omitempty"`
	Events          []Event `json:"events"`
	// Compute is compute's GET /health from the last time it was awake;
	// ComputeAt is when.
	Compute   *sysinfo.Info `json:"compute,omitempty"`
	ComputeAt time.Time     `json:"compute_at,omitempty"`
	// SleepsAt is when hub will suspend compute if nothing uses it: set only
	// when hub did the waking and auto-suspend is on.
	SleepsAt          *time.Time `json:"sleeps_at"`
	IdleWindowSeconds float64    `json:"idle_window_seconds"`
	WakePending       bool       `json:"wake_pending"`
	AutoWake          bool       `json:"wake"`
	AutoSuspend       bool       `json:"suspend"`
	Routes            []Route    `json:"routes"`
	// Stacks are compute's Stacks, from the routes file: what deploys says
	// should run.
	Stacks []routes.Stack `json:"stacks"`
	// JobsPending is homelab-jobs' queued + running Jobs per Stack, as last pushed.
	JobsPending map[string]int `json:"jobs_pending"`
	// Hub is the machine; ProgramSince is when the hub program started, and
	// ProgramMem its memory.
	Hub          sysinfo.Info `json:"hub"`
	ProgramSince time.Time    `json:"program_since"`
	ProgramMem   uint64       `json:"program_mem,omitempty"`
	// Agent is the coding agent on hub, nil until it's read.
	Agent *hubdocker.Agent `json:"agent,omitempty"`
	// HubProjects are hub's own Stacks as Docker reports them. The UI splits
	// hub's memory by them.
	HubProjects []hubdocker.Project `json:"hub_stacks,omitempty"`
}

// Event is a change in compute's state, as hub's probe saw it, or Jobs
// that finished.
type Event struct {
	At   time.Time `json:"at"`
	Type string    `json:"type"` // "woke", "suspended" or "jobs"
	// woke: who hub woke it for (empty if hub didn't), and how long it took.
	// suspended: who pressed Suspend, for reason "button".
	By      string  `json:"by,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`
	// suspended: "idle" (hub's idle suspend), "button" (the UI's Suspend), or
	// empty (the power button, or anything else).
	Reason string `json:"reason,omitempty"`
	// jobs: how many of Stack's Jobs left homelab-jobs' pending count.
	Stack string `json:"stack,omitempty"`
	Count int    `json:"count,omitempty"`
}

// Route is one of compute's routes and its use.
type Route struct {
	Name        string     `json:"name"`
	URL         string     `json:"url"`
	Wake        bool       `json:"wake"`
	LastRequest *time.Time `json:"last_request"`
}
