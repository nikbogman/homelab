package ui

import (
	"html/template"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/nikbogman/homelab/internal/hubdocker"
)

// Home: compute's hero (the chip and its countdown), the alerts, and the
// three tiles for hub, the agent and the apps.

// The agent counts as working for 5 minutes after an action; a block in the
// last hour is news.
const (
	workingFor  = 5 * time.Minute
	blockedNews = time.Hour
)

type hero struct {
	Chip                template.HTML
	Kind, Word, Why     string
	Timer               string
	TimerMono           bool // a countdown while awake; a sentence while asleep
	CanWake, CanSuspend bool
	WakeLabel           string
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

type alert struct {
	Bad                 bool // a red cross; else a yellow warning
	Title, Detail, Href string
}

type tile struct {
	Name, Href, Caption, Tone string // Tone: "", "warn" or "bad", for the caption
	Icon, Mark, Glyph         template.HTML
}

func buildAlerts(st Status, now time.Time, mem *hubMem, ag agentView) []alert {
	var out []alert
	for _, s := range st.HubProjects {
		if !s.Up && s.Name != hubdocker.AgentProject { // the agent has its own states; Stop is a choice
			out = append(out, alert{Bad: true, Title: prettyName(s.Name) + " down", Detail: stackDown(s.Status), Href: "/system"})
		}
	}
	if mem != nil && mem.Warn {
		out = append(out, alert{Title: "hub memory " + strconv.Itoa(mem.Percent) + "%", Detail: mem.Free + " free of " + mem.Total + " GB", Href: "/system"})
	}
	if ag.Present && !ag.Firewall {
		out = append(out, alert{Bad: true, Title: "agent firewall down", Detail: "the agent won’t start", Href: "/agent"})
	}
	if ag.Fix != "" {
		out = append(out, alert{Title: "agent " + ag.Word, Detail: "one step at a terminal", Href: "/agent"})
	}
	if b := lastBlocked(st.Agent, now, blockedNews); b != nil {
		out = append(out, alert{Bad: true, Title: "agent blocked: " + strings.TrimPrefix(b.Title, "connect "), Detail: clock(b.At) + " · firewall, as intended", Href: "/agent"})
	}
	return out
}

func buildTiles(st Status, now time.Time, state string, mem *hubMem, ag agentView, apps []app) []tile {
	hub := tile{Name: "hub", Href: "/system", Icon: icon("hub", 16), Mark: mark("up")}
	var notes []string
	if mem != nil {
		hub.Glyph, hub.Caption = mem.Cells, mem.Used+" of "+mem.Total+" GB"
		if mem.Warn {
			notes = append(notes, strconv.Itoa(mem.Percent)+"%")
		}
	}
	for _, s := range st.HubProjects {
		if !s.Up && s.Name != hubdocker.AgentProject {
			short := map[string]string{"homeassistant": "HA"}[s.Name]
			if short == "" {
				short = s.Name
			}
			notes = append(notes, short+" down")
		}
	}
	if len(notes) > 0 {
		hub.Mark, hub.Caption, hub.Tone = mark("warn"), strings.Join(notes, " · "), "warn"
	}

	at := tile{Name: "agent", Href: "/agent", Icon: icon("agent", 16)}
	working := false
	if st.Agent != nil {
		for i := len(st.Agent.Actions) - 1; i >= 0; i-- {
			if a := st.Agent.Actions[i]; a.Kind != "blocked" {
				working = now.Sub(a.At) < workingFor
				break
			}
		}
	}
	b := lastBlocked(st.Agent, now, blockedNews)
	switch {
	case !ag.Present:
		at.Mark, at.Glyph, at.Caption = mark("unknown"), agentFace("off"), "not set up"
	case !ag.Firewall:
		at.Mark, at.Glyph, at.Caption, at.Tone = mark("bad"), agentFace("off"), "firewall down", "bad"
	case b != nil:
		at.Mark, at.Glyph, at.Caption, at.Tone = mark("bad"), agentFace("blocked"), "blocked "+clock(b.At), "bad"
	case ag.Fix != "":
		at.Mark, at.Glyph, at.Caption, at.Tone = mark("asleep"), agentFace("needs"), ag.Word, "warn"
	case ag.Kind != "up":
		at.Mark, at.Glyph, at.Caption = mark("unknown"), agentFace("off"), ag.Word
	case working:
		at.Mark, at.Glyph, at.Caption = mark("up"), agentFace("working"), "working"
	default:
		at.Mark, at.Glyph, at.Caption = mark("up"), agentFace("idle"), "idle"
	}

	ap := tile{Name: "apps", Href: "/apps", Icon: icon("apps", 16), Glyph: appsGlyph(apps)}
	jobs := 0
	for _, a := range apps {
		if a.Kind == "jobs" {
			jobs += a.pending
		}
	}
	switch {
	case jobs > 0:
		ap.Mark, ap.Caption = mark("jobs"), strconv.Itoa(jobs)+" job"+plural(jobs)+" pending"
	case state == "awake":
		ap.Mark, ap.Caption = mark("up"), "up"
	case state == "unknown":
		ap.Mark, ap.Caption = mark("unknown"), "unknown"
	default:
		ap.Mark, ap.Caption = mark("asleep"), "asleep"
	}
	if len(apps) == 0 {
		ap.Caption = "no apps yet"
	}
	return []tile{hub, at, ap}
}

// lastBlocked is the agent's latest blocked connection within d, if any.
func lastBlocked(st *hubdocker.Agent, now time.Time, d time.Duration) *hubdocker.Action {
	if st == nil {
		return nil
	}
	for i := len(st.Actions) - 1; i >= 0; i-- {
		a := st.Actions[i]
		if now.Sub(a.At) > d {
			return nil
		}
		if a.Kind == "blocked" {
			return &a
		}
	}
	return nil
}

const pins = 16

// pinsLit is how many of the chip's pins are lit: the share of the idle
// window left before compute may sleep. All of them when nothing will suspend it.
func pinsLit(sleepsAt *time.Time, idleWindowSeconds float64, now time.Time) int {
	if sleepsAt == nil || idleWindowSeconds == 0 {
		return pins
	}
	left := sleepsAt.Sub(now).Seconds() / idleWindowSeconds
	return max(0, min(pins, int(math.Ceil(left*pins))))
}
