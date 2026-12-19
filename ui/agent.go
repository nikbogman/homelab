package ui

import (
	"html/template"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/nikbogman/homelab/internal/hubdocker"
)

// Agent: the coding agent on hub, its last actions and its last day of
// memory and CPU.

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
	Usage              *usageView // nil until the first reads
}

// usageView is the agent's last day of memory and CPU on /agent.
type usageView struct {
	Mem, CPU        template.HTML // charts
	PeakMem, PeakAt string        // MB, clock
	PeakCPU, CPUCap string        // cores
	Since           string        // clock of the oldest bucket
	OOMKills        uint64
}

func buildAgent(st *hubdocker.Agent, now time.Time) agentView {
	if st == nil || st.State == "missing" {
		return agentView{}
	}
	a := agentView{Present: true, Container: hubdocker.AgentContainer, Firewall: st.Firewall}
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
		a.Fix, a.FixCommand = "Sign in to Claude once from a terminal, with /login. It stays signed in after that.", hubdocker.Terminal("")
	case st.Remote == "untrusted":
		a.Kind, a.Word, a.Remote = "asleep", "needs trust", "waiting for folder trust"
		a.Fix, a.FixCommand = "Open Claude once from a terminal and trust /work.", hubdocker.Terminal("")
	case st.Remote == "not_enabled":
		a.Kind, a.Word, a.Remote = "asleep", "needs a yes", "not enabled"
		a.Fix, a.FixCommand = "Run Remote Control once from a terminal and answer y.", hubdocker.Terminal("remote-control")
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
	a.Usage = buildUsage(st, now)
	a.CanStop = st.State != "stopped"
	a.CanStart = st.State == "stopped" && st.Firewall
	return a
}

// actionRow is one of the agent's actions on its page: a mono tag for what
// kind, the thing itself, and a red box when the firewall blocked it.
type actionRow struct {
	At                 time.Time
	Tag, Title, Detail string
	Mono, Blocked      bool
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
