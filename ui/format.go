package ui

import (
	"fmt"
	"math"
	"strconv"
	"time"
)

// How the pages print names, counts, sizes, durations and times.

var pretty = map[string]string{"homeassistant": "Home Assistant"}

func prettyName(stack string) string {
	if p, ok := pretty[stack]; ok {
		return p
	}
	return stack
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// duration reads as "12 min" or "2 h 9 m".
func duration(d time.Duration) string {
	m := max(0, int(math.Round(d.Minutes())))
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %d m", m/60, m%60)
}

// uptime reads as "12 min", "6 h 12 m" or "41 d 6 h".
func uptime(seconds float64) string {
	m := int(seconds / 60)
	switch {
	case m < 60:
		return fmt.Sprintf("%d min", m)
	case m < 24*60:
		return fmt.Sprintf("%d h %d m", m/60, m%60)
	default:
		return fmt.Sprintf("%d d %d h", m/(24*60), m/60%24)
	}
}

// gb is bytes in GB: one decimal below 100 ("1.2"), whole above ("412").
func gb(bytes uint64) string {
	n := float64(bytes) / (1 << 30)
	if n < 100 {
		return fmt.Sprintf("%.1f", n)
	}
	return fmt.Sprintf("%.0f", n)
}

// mb reads as "560 MB", or "1.2 GB" from a gigabyte up.
func mb(bytes uint64) string {
	if bytes >= 1<<30 {
		return gb(bytes) + " GB"
	}
	return strconv.Itoa(int(math.Round(float64(bytes)/(1<<20)))) + " MB"
}

func clock(t time.Time) string { return t.Local().Format("15:04") }

// nbsp keeps a number and its unit ("~7 s") on one line.
var nbsp = string(rune(0x00A0))
