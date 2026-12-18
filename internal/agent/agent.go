// Package agent watches the coding agent, a Stack on hub (deploys hub/agent):
// whether its container runs, its memory against its cap, whether its
// sandbox firewall is up, and whether Claude's Remote Control is connected.
// It reads them from Docker, the container's cgroup and its log, and stops and
// starts the container for the UI.
package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nikbogman/homelab/internal/tailnet"
)

// The stack's containers, as Compose names them (project agent).
const (
	Container = "agent-agent-1"
	firewall  = "agent-firewall-1"
)

// Status is the agent as GET /status reports it.
type Status struct {
	State     string    `json:"state"` // running, restarting, stopped or missing
	StartedAt time.Time `json:"started_at,omitzero"`
	MemUsed   uint64    `json:"mem_used,omitempty"`  // bytes
	MemLimit  uint64    `json:"mem_limit,omitempty"` // bytes; 0 for none
	// Firewall: the sidecar that keeps the agent off the LAN, the tailnet and
	// hub is up and has applied its rules.
	Firewall bool `json:"firewall"`
	// Remote: connected, signed_out, untrusted, not_enabled or starting, read
	// from the log of `claude remote-control`, the container's command.
	Remote     string `json:"remote,omitempty"`
	SessionURL string `json:"session_url,omitempty"`
	// Actions is what it did and what its firewall blocked in the last
	// actionsKept, oldest first, at most maxActions (actions.go).
	Actions []Action `json:"actions,omitempty"`
}

type logger interface {
	SendEvent(eventType, outcome string, identity *string, extra map[string]any)
}

// Watch keeps a Status current. The zero value isn't usable; use New.
type Watch struct {
	logger logger
	// run runs a command (docker, journalctl): stdout and stderr together, in
	// the order written.
	run    func(ctx context.Context, name string, args ...string) ([]byte, error)
	cgroup string // where the container's cgroup lives, docker-<id>.scope
	home   string // the agent's home volume on hub, once found

	mu   sync.Mutex
	st   *Status
	kick chan struct{}
}

func New(l logger) *Watch {
	return &Watch{logger: l, run: command, cgroup: "/sys/fs/cgroup/system.slice", kick: make(chan struct{}, 1)}
}

func command(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// Status is the latest read, nil before the first.
func (w *Watch) Status() *Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.st
}

// Run reads the agent every `every`, and at once after Stop or Start.
func (w *Watch) Run(ctx context.Context, every time.Duration) {
	for {
		st := w.read(ctx)
		w.mu.Lock()
		w.st = st
		w.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-w.kick:
		case <-time.After(every):
		}
	}
}

type inspected struct {
	ID    string `json:"Id"`
	Name  string
	State struct {
		Status    string
		StartedAt time.Time
		Health    *struct{ Status string }
	}
}

func (w *Watch) read(ctx context.Context) *Status {
	st := &Status{State: "missing"}
	// One JSON object per line; a missing container is an error line instead.
	out, _ := w.run(ctx, "docker", "inspect", "--format", "{{json .}}", Container, firewall)
	id := ""
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var c inspected
		if json.Unmarshal(sc.Bytes(), &c) != nil {
			continue
		}
		switch strings.TrimPrefix(c.Name, "/") {
		case firewall:
			st.Firewall = c.State.Status == "running" && c.State.Health != nil && c.State.Health.Status == "healthy"
		case Container:
			id, st.StartedAt = c.ID, c.State.StartedAt
			switch c.State.Status {
			case "running", "restarting":
				st.State = c.State.Status
			default: // created, exited, paused, dead
				st.State = "stopped"
			}
		}
	}
	st.Actions = w.actions(ctx, time.Now())
	if st.State != "running" {
		return st
	}
	dir := w.cgroup + "/docker-" + id + ".scope/"
	st.MemUsed = readUint(dir + "memory.current")
	st.MemLimit = readUint(dir + "memory.max") // "max" (no cap) reads as 0
	logs, _ := w.run(ctx, "docker", "logs", "--tail", "40", Container)
	st.Remote, st.SessionURL = remote(string(logs))
	return st
}

func readUint(path string) uint64 {
	b, _ := os.ReadFile(path)
	n, _ := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	return n
}

// What `claude remote-control` prints, and what each means; the latest one in
// the log wins. ponytail: matched on its wording, so a new Claude Code version
// can turn a state into "starting"; check these when the UI stops agreeing.
var marks = []struct{ text, state string }{
	{"claude.ai/code/session_", "connected"},
	{"must be logged in", "signed_out"},
	{"Workspace not trusted", "untrusted"},
	{"Enable Remote Control?", "not_enabled"},
}

var sessionURL = regexp.MustCompile(`https://claude\.ai/code/session_[A-Za-z0-9]+`)

func remote(logs string) (state, url string) {
	state, at := "starting", -1
	for _, m := range marks {
		if i := strings.LastIndex(logs, m.text); i > at {
			state, at = m.state, i
		}
	}
	if state == "connected" {
		urls := sessionURL.FindAllString(logs, -1)
		url = urls[len(urls)-1]
	}
	return state, url
}

// Control serves POST /agent/stop and /agent/start. Start refuses unless the
// firewall is up: `docker start` skips Compose's wait for it, and the
// agent must never run without its sandbox.
func (w *Watch) Control(action string) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		identity := tailnet.GetCallerIdentity(r)
		if action == "start" && !w.read(r.Context()).Firewall {
			w.logger.SendEvent("agent_start", "refused", &identity, map[string]any{"reason": "firewall down"})
			http.Error(rw, "the agent's firewall isn't up; redeploy the agent stack", http.StatusConflict)
			return
		}
		out, err := w.run(r.Context(), "docker", action, Container)
		select {
		case w.kick <- struct{}{}:
		default:
		}
		if err != nil {
			w.logger.SendEvent("agent_"+action, "failed", &identity, map[string]any{"error": strings.TrimSpace(string(out))})
			http.Error(rw, "docker "+action+": "+strings.TrimSpace(string(out)), http.StatusBadGateway)
			return
		}
		w.logger.SendEvent("agent_"+action, "success", &identity, nil)
		rw.WriteHeader(http.StatusNoContent)
	})
}
