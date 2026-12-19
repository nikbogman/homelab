package ui

import (
	"html/template"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nikbogman/homelab/internal/hubdocker"
)

// System: hub's memory split and rows, and compute's hardware.

// Hub memory past 85% is a warning; the tile draws it as 18 cells.
const (
	memWarn  = 0.85
	hubCells = 18
)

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

type computeView struct {
	Kind, Since, LastWake, Hardware, AsOf string
	Disk                                  *meter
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

type segment struct {
	Label, Color string
	Percent      float64
}

type hubRow struct {
	Name, Detail, LinkText, Href string
	External, Up                 bool
	Word                         string
}

type hubMem struct {
	Percent           int
	Warn              bool
	Free, Used, Total string
	Split             []segment
	Cells             template.HTML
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

var exitCode = regexp.MustCompile(` \(\d+\)`)

// stackDown words a stopped Stack's Docker status: "exited 4 minutes ago".
func stackDown(status string) string {
	if status == "stopped" || status == "" {
		return "not running"
	}
	return "not running · " + strings.ToLower(exitCode.ReplaceAllString(status, ""))
}
