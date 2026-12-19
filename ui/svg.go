package ui

import (
	"fmt"
	"html/template"
	"math"
	"strings"
	"time"

	"github.com/nikbogman/homelab/internal/hubdocker"
)

// The marks: the homelab design's identity, drawn as inline SVG. Every
// state also has a word; never colour alone.

const (
	cOn   = "#39E75F"
	cIdle = "#C9A400"
	cDim  = "#3A3A3A"
	cLine = "#4A4A4A"
	cBad  = "#FF5A4F"
)

// Pins clockwise from the top-left; the last one goes dark first.
var pinPaths = []string{
	"M39 18v12", "M53 18v12", "M67 18v12", "M81 18v12",
	"M90 39h12", "M90 53h12", "M90 67h12", "M90 81h12",
	"M81 90v12", "M67 90v12", "M53 90v12", "M39 90v12",
	"M18 81h12", "M18 67h12", "M18 53h12", "M18 39h12",
}
var cores = [][2]int{{43, 43}, {62, 43}, {43, 62}, {62, 62}}

// chip draws compute: cores lit while awake, pins count down to sleep.
func chip(state string, lit int) template.HTML {
	awake, waking := state == "awake", state == "waking"
	color := cLine
	if awake {
		color = cOn
	} else if waking {
		color = cIdle
	}
	var b strings.Builder
	label := "compute chip: cores empty, pins dark"
	if awake {
		label = fmt.Sprintf("compute chip: cores lit, %d of %d pins lit", lit, pins)
	} else if waking {
		label = "compute chip: cores lighting up"
	}
	fmt.Fprintf(&b, `<svg class="chip" role="img" aria-label="%s" viewBox="0 0 120 120" fill="none" stroke-linecap="square">`, label)
	if awake {
		fmt.Fprintf(&b, `<rect x="24" y="24" width="72" height="72" fill="%s" opacity=".08"/>`, cOn)
	}
	fmt.Fprintf(&b, `<rect x="30" y="30" width="60" height="60" stroke="%s" stroke-width="2"/>`, color)
	for i, d := range pinPaths {
		c := cDim
		if awake && i < lit {
			c = cOn
		}
		fmt.Fprintf(&b, `<path d="%s" stroke="%s" stroke-width="2"/>`, d, c)
	}
	for i, xy := range cores {
		switch {
		case awake:
			fmt.Fprintf(&b, `<rect x="%d" y="%d" width="15" height="15" fill="%s"/>`, xy[0], xy[1], cOn)
		case waking:
			fmt.Fprintf(&b, `<rect class="core-wake" style="animation-delay:%dms" x="%d" y="%d" width="15" height="15" stroke="%s" stroke-width="1.5"/>`, i*200, xy[0], xy[1], cIdle)
		default:
			fmt.Fprintf(&b, `<rect x="%d" y="%d" width="15" height="15" stroke="%s" stroke-width="1.5"/>`, xy[0], xy[1], cDim)
		}
	}
	if state == "asleep" {
		fmt.Fprintf(&b, `<circle cx="60" cy="60" r="2.5" fill="%s"/>`, cIdle)
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// square is a state's mark: filled = up, hollow = asleep, dashed = Jobs
// pending, grey = unknown. Every state also has a word; never colour alone.
func square(kind string, size int) template.HTML {
	open := func(color, dash string) template.HTML {
		return template.HTML(fmt.Sprintf(`<svg aria-hidden="true" width="%d" height="%d" viewBox="0 0 16 16"><rect x="2" y="2" width="12" height="12" fill="none" stroke="%s" stroke-width="2.5"%s/></svg>`, size, size, color, dash))
	}
	switch kind {
	case "up":
		return template.HTML(fmt.Sprintf(`<svg aria-hidden="true" width="%d" height="%d" viewBox="0 0 16 16"><rect x="1" y="1" width="14" height="14" fill="%s"/></svg>`, size, size, cOn))
	case "jobs":
		return open(cIdle, ` stroke-dasharray="3 2"`)
	case "asleep":
		return open(cIdle, "")
	case "blocked": // a cross, not a square: the firewall said no
		return template.HTML(fmt.Sprintf(`<svg aria-hidden="true" width="%d" height="%d" viewBox="0 0 16 16"><path d="M3 3l10 10M13 3L3 13" stroke="%s" stroke-width="2.5"/></svg>`, size, size, cBad))
	default:
		return open(cLine, "")
	}
}

var stateWord = map[string]string{"up": "up", "asleep": "asleep", "jobs": "jobs pending", "unknown": "unknown"}

var icons = map[string]string{
	"home":     `<path d="M4 11l8-7 8 7v9H4z"/>`,
	"apps":     `<rect x="4" y="4" width="7" height="7"/><rect x="13" y="4" width="7" height="7"/><rect x="4" y="13" width="7" height="7"/><rect x="13" y="13" width="7" height="7"/>`,
	"activity": `<path d="M3 12h4l2-5 4 10 2-5h6"/>`,
	"system":   `<rect x="4" y="4" width="16" height="6"/><rect x="4" y="14" width="16" height="6"/><path d="M8 7h1M8 17h1"/>`,
	"gear":     `<circle cx="12" cy="12" r="3"/><path d="M12 2v3M12 19v3M2 12h3M19 12h3M4.9 4.9l2.1 2.1M17 17l2.1 2.1M4.9 19.1L7 17M17 7l2.1-2.1"/>`,
	"back":     `<path d="M15 5l-7 7 7 7"/>`,
	"open":     `<path d="M14 4h6v6M20 4l-9 9M18 14v6H4V6h6"/>`,
	"agent":    `<rect x="5" y="8" width="14" height="12"/><path d="M12 3v5M9.5 13v2M14.5 13v2M2 12v4M22 12v4"/>`,
	"yes":      `<path d="M4 12l5 5L20 6"/>`,
	"no":       `<path d="M6 6l12 12M18 6L6 18"/>`,
	"next":     `<path d="M9 5l7 7-7 7"/>`,
	"hub":      `<rect x="8" y="8" width="8" height="8" fill="currentColor"/><path d="M12 2v4M12 18v4M2 12h4M18 12h4"/>`,
	"compute":  `<rect x="5" y="5" width="14" height="14"/><rect x="10" y="10" width="4" height="4" fill="currentColor"/><path d="M9 2v1M15 2v1M9 21v1M15 21v1M2 9h1M2 15h1M21 9h1M21 15h1"/>`,
	"wake":     `<path d="M2 20h20"/><path d="M6 20a6 6 0 0 1 12 0"/><path d="M12 3v7M9 6l3-3 3 3"/>`,
	"stop":     `<rect x="5" y="5" width="14" height="14" fill="currentColor" stroke="none"/>`,
	"down":     `<path d="M5 9l7 7 7-7"/>`,
	"warn":     `<path d="M12 3L22 20H2Z"/><path d="M12 10v4M12 16.5v1"/>`,
	"refresh":  `<path d="M20 12a8 8 0 1 1-2.3-5.7M20 4v5h-5"/>`,
	"power":    `<path d="M12 3v8"/><path d="M6.5 7a8 8 0 1 0 11 0"/>`,
}

func icon(name string, size int) template.HTML {
	return template.HTML(fmt.Sprintf(`<svg aria-hidden="true" width="%d" height="%d" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="square">%s</svg>`, size, size, icons[name]))
}

// mark is a tile's state mark, top right: square kinds, a red cross or a
// yellow warning triangle.
func mark(kind string) template.HTML {
	switch kind {
	case "bad":
		return square("blocked", 10)
	case "warn":
		return template.HTML(`<svg aria-hidden="true" width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="` + cIdle + `" stroke-width="3"><path d="M12 3L22 20H2Z"/><path d="M12 10v4M12 16.5v1"/></svg>`)
	}
	return square(kind, 10)
}

// agentFace is the agent tile's glyph: eyes closed when idle, open and lit
// while working, crossed red when the firewall just blocked it, dim when off.
func agentFace(mood string) template.HTML {
	body, tip, eyes, eyeColor := "#F2F2F2", `stroke="#6B6B6B"`, "M36 25h6M46 25h6", "#A6A6A6"
	switch mood {
	case "working":
		tip, eyes, eyeColor = `fill="`+cOn+`"`, "M39 21v8M49 21v8", cOn
	case "blocked":
		eyes, eyeColor = "M36 21l6 6M42 21l-6 6M46 21l6 6M52 21l-6 6", cBad
	case "needs":
		eyeColor = cIdle
	case "off":
		body, eyeColor = cLine, cLine
	}
	return template.HTML(fmt.Sprintf(`<svg class="glyph" role="img" aria-label="agent %s" viewBox="0 0 88 44" fill="none"><rect x="30" y="12" width="28" height="24" stroke="%s" stroke-width="2"/><path d="M44 5v7M25 20v8M63 20v8" stroke="%s" stroke-width="2"/><rect x="42.5" y="1.5" width="3" height="3" %s/><path d="%s" stroke="%s" stroke-width="2.4"/></svg>`,
		mood, body, body, tip, eyes, eyeColor))
}

// agentMark is the Agent page's large mark: lit green while Remote Control is
// connected, otherwise outlined in its state's colour with its eyes closed.
func agentMark(kind string) template.HTML {
	if kind == "up" {
		return template.HTML(`<svg class="mark" role="img" aria-label="agent mark lit: connected" viewBox="0 0 120 120" fill="none" stroke-linecap="square"><rect x="20" y="34" width="80" height="68" fill="#39E75F" opacity=".08"/><rect x="26" y="40" width="68" height="56" stroke="#39E75F" stroke-width="3"/><path d="M60 18v22M14 58v20M106 58v20" stroke="#39E75F" stroke-width="3"/><rect x="55" y="9" width="10" height="10" fill="#39E75F"/><path d="M47 60v14M73 60v14" stroke="#39E75F" stroke-width="5"/></svg>`)
	}
	c := map[string]string{"asleep": cIdle, "bad": cBad}[kind]
	if c == "" {
		c = cLine
	}
	return template.HTML(fmt.Sprintf(`<svg class="mark" role="img" aria-label="agent mark dark" viewBox="0 0 120 120" fill="none" stroke-linecap="square"><rect x="26" y="40" width="68" height="56" stroke="%[1]s" stroke-width="3"/><path d="M60 18v22M14 58v20M106 58v20" stroke="%[1]s" stroke-width="3"/><rect x="56.5" y="10.5" width="7" height="7" stroke="%[1]s" stroke-width="3"/><path d="M40 67h14M66 67h14" stroke="%[1]s" stroke-width="5"/></svg>`, c))
}

// appsGlyph is up to three apps as squares, each with its first letters.
func appsGlyph(apps []app) template.HTML {
	var b strings.Builder
	b.WriteString(`<svg class="glyph" role="img" aria-label="apps:`)
	for _, a := range apps {
		b.WriteString(" " + template.HTMLEscapeString(a.Name) + " " + a.Word + ",")
	}
	b.WriteString(`" viewBox="0 0 88 44" fill="none">`)
	for i, a := range apps {
		if i == 3 {
			break
		}
		x := 4 + i*29
		switch a.Kind {
		case "up":
			fmt.Fprintf(&b, `<rect x="%d" y="2" width="24" height="24" fill="%s"/>`, x, cOn)
		case "jobs":
			fmt.Fprintf(&b, `<rect x="%.1f" y="3.2" width="21" height="21" stroke="%s" stroke-width="2.5" stroke-dasharray="4 3"/>`, float64(x)+1.2, cIdle)
		case "asleep":
			fmt.Fprintf(&b, `<rect x="%.1f" y="3.2" width="21" height="21" stroke="%s" stroke-width="2.5"/>`, float64(x)+1.2, cIdle)
		default:
			fmt.Fprintf(&b, `<rect x="%.1f" y="3.2" width="21" height="21" stroke="%s" stroke-width="2.5"/>`, float64(x)+1.2, cLine)
		}
		fmt.Fprintf(&b, `<text x="%d" y="40" text-anchor="middle" font-family="JetBrains Mono, monospace" font-size="8.5" fill="#A6A6A6">%s</text>`, x+12, template.HTMLEscapeString(string([]rune(a.Name)[:min(3, len([]rune(a.Name)))])))
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// usageChart draws one bar per 5-min bucket of the last 24 h, each its share
// of the cap (the top edge, dashed); amber from 80 %.
func usageChart(label string, us []hubdocker.Usage, share []float64, now time.Time) template.HTML {
	const w, h, slots = 288.0, 48.0, 288
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="usage-chart" role="img" aria-label="%s" viewBox="0 0 %g %g" preserveAspectRatio="none" width="100%%" height="48">`, template.HTMLEscapeString(label), w, h)
	fmt.Fprintf(&b, `<path d="M0 0.5H%g" stroke="%s" stroke-dasharray="3 3" vector-effect="non-scaling-stroke"/>`, w, cLine)
	start := now.Add(-24 * time.Hour)
	for i, u := range us {
		x := u.At.Sub(start).Minutes() / 5 * (w / slots)
		bh := max(1, min(1, share[i])*(h-1))
		color := cOn
		if share[i] >= 0.8 {
			color = cIdle
		}
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s"/>`, x, h-bh, w/slots, bh, color)
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// memCells draws hub's memory as 18 cells in two rows, coloured by who uses
// them, with a dashed line at 85%: past it, the last used cell and the line
// turn yellow.
func memCells(split []segment, used float64, warn bool) template.HTML {
	n := int(math.Round(used * hubCells))
	colors := make([]string, 0, hubCells)
	acc := 0.0
	for _, s := range split {
		acc += s.Percent / 100 * hubCells
		for len(colors) < int(math.Round(acc)) && len(colors) < n {
			colors = append(colors, s.Color)
		}
	}
	for len(colors) < n {
		colors = append(colors, "#4A4A4A")
	}
	line := "#A6A6A6"
	if warn && n > 0 {
		colors[n-1], line = cIdle, cIdle
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="glyph" role="img" aria-label="hub memory: %d of %d cells used" viewBox="0 0 88 46" fill="none">`, n, hubCells)
	for i := range hubCells {
		x, y := float64(i%9)*9.8, 6+18*(i/9)
		if i < n {
			fmt.Fprintf(&b, `<rect x="%.1f" y="%d" width="8.4" height="14" fill="%s"/>`, x, y, colors[i])
		} else {
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="7.4" height="13" stroke="%s"/>`, x+0.5, float64(y)+0.5, cDim)
		}
	}
	fmt.Fprintf(&b, `<path d="M68.3 22v20" stroke="%s" stroke-width="1.5" stroke-dasharray="2 2"/></svg>`, line)
	return template.HTML(b.String())
}
