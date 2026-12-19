// Package hubdocker watches hub's Docker for the UI: every Compose project on
// hub (projects.go), and the one app homelab knows by name, the coding agent
// (deploys hub/agent): whether its container runs, its memory against its
// cap, whether its sandbox firewall is up, and whether Claude's Remote
// Control is connected. It reads them from Docker, the containers' cgroups
// and logs, and stops and starts the agent's container for the UI.
//
// The names below, the hook's log path and the firewall's log prefix
// (actions.go), and the wording of `claude remote-control` (marks) are
// coupled to deploys hub/agent and to Claude Code; they live only here.
package hubdocker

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

// The agent stack (deploys hub/agent) as Compose names it: its project, its
// containers and its home volume.
const (
	AgentProject   = "agent"
	AgentContainer = "agent-agent-1"
	firewall       = "agent-firewall-1"
	homeVolume     = "agent_home"
)

// Agent is the coding agent as GET /status reports it.
type Agent struct {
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
	// OOMKills: processes the kernel killed for going over MemLimit since the
	// container started. Usage: peak memory and CPU per 5 min, last 24 h.
	OOMKills uint64  `json:"oom_kills,omitempty"`
	CPULimit float64 `json:"cpu_limit,omitempty"` // cores; 0 for none
	Usage    []Usage `json:"usage,omitempty"`

	cpuUsec uint64 // the cgroup's CPU counter, for Run's usage log
}

type logger interface {
	SendEvent(eventType, outcome string, identity *string, extra map[string]any)
}

// Watch keeps hub's projects and the agent current. The zero value isn't
// usable; use New.
type Watch struct {
	logger logger
	// run runs a command (docker, journalctl): stdout and stderr together, in
	// the order written.
	run    func(ctx context.Context, name string, args ...string) ([]byte, error)
	cgroup string // where containers' cgroups live, docker-<id>.scope

	mu       sync.Mutex
	home     string // the agent's home volume on hub, once found
	agent    *Agent
	projects []Project
	usage    usageLog // written by Run only
	kick     chan struct{}
}

// New watches hub's Docker; usageFile keeps the agent's last day of Usage
// across restarts ("" for memory only).
func New(l logger, usageFile string) *Watch {
	return &Watch{logger: l, run: command, cgroup: "/sys/fs/cgroup/system.slice", kick: make(chan struct{}, 1), usage: usageLog{file: usageFile}}
}

func command(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// Agent is the latest read of the agent, nil before the first.
func (w *Watch) Agent() *Agent {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.agent
}

// Projects is the latest read of hub's Compose projects, nil before the first.
func (w *Watch) Projects() []Project {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.projects
}

// Run reads Docker every `every`, and at once after the agent's Stop or Start.
func (w *Watch) Run(ctx context.Context, every time.Duration) {
	w.usage.load()
	for {
		ag, ps := w.read(ctx), w.readProjects(ctx)
		if ag.State == "running" {
			w.usage.add(time.Now(), ag.MemUsed, ag.cpuUsec)
		} else {
			w.usage.stop()
		}
		ag.Usage = append([]Usage(nil), w.usage.buckets...)
		w.mu.Lock()
		w.agent, w.projects = ag, ps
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

func (w *Watch) read(ctx context.Context) *Agent {
	st := &Agent{State: "missing"}
	// One JSON object per line; a missing container is an error line instead.
	out, _ := w.run(ctx, "docker", "inspect", "--format", "{{json .}}", AgentContainer, firewall)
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
		case AgentContainer:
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
	dir := w.scope(id)
	st.MemUsed = workingSet(dir)
	st.MemLimit = readUint(dir + "memory.max") // "max" (no cap) reads as 0
	st.OOMKills, st.cpuUsec, st.CPULimit = oomKills(dir), cpuUsec(dir), cpuLimit(dir)
	logs, _ := w.run(ctx, "docker", "logs", "--tail", "40", AgentContainer)
	st.Remote, st.SessionURL = remote(string(logs))
	return st
}

// scope is a container's cgroup directory, with a trailing slash.
func (w *Watch) scope(id string) string { return w.cgroup + "/docker-" + id + ".scope/" }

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

// Terminal is the command that opens Claude in the agent's container from a
// terminal on the dev machine, for the one-time steps Remote Control can't
// do itself (sign-in, folder trust, enabling it); args go after `claude`.
func Terminal(args string) string {
	cmd := "ssh -t root@hub docker exec -it -w /work " + AgentContainer + " claude"
	if args != "" {
		cmd += " " + args
	}
	return cmd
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
		out, err := w.run(r.Context(), "docker", action, AgentContainer)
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
