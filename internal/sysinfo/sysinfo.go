// Package sysinfo reads what the UI shows about a machine: its model, CPU,
// OS, memory, uptime and a disk's usage. Linux only; elsewhere each reads as
// empty, and callers leave the field out.
package sysinfo

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

// Info is one machine, as GET /status (hub) and GET /health (compute) report it.
type Info struct {
	Model         string  `json:"model,omitempty"`
	CPU           string  `json:"cpu,omitempty"`
	OS            string  `json:"os,omitempty"`
	MemTotal      uint64  `json:"mem_total,omitempty"`     // bytes
	MemAvailable  uint64  `json:"mem_available,omitempty"` // bytes
	UptimeSeconds float64 `json:"uptime_seconds,omitempty"`
	Disk          *Disk   `json:"disk,omitempty"`
}

type Disk struct {
	Path  string `json:"path"`
	Used  uint64 `json:"used"`  // bytes
	Total uint64 `json:"total"` // bytes
}

// Read gathers Info; diskPath "" skips the disk.
func Read(diskPath string) Info {
	info := Info{
		Model: firstLine("/sys/firmware/devicetree/base/model", "/sys/class/dmi/id/product_name"),
		CPU:   field(readFile("/proc/cpuinfo"), "model name", ':'),
		OS:    strings.Trim(field(readFile("/etc/os-release"), "PRETTY_NAME", '='), `"`),
	}
	info.MemTotal, info.MemAvailable = parseMeminfo(readFile("/proc/meminfo"))
	info.UptimeSeconds = parseUptime(readFile("/proc/uptime"))
	if diskPath != "" {
		if used, total, ok := diskUsage(diskPath); ok {
			info.Disk = &Disk{Path: diskPath, Used: used, Total: total}
		}
	}
	return info
}

func readFile(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

// firstLine is the first non-empty file's text; device-tree strings end in NUL.
func firstLine(paths ...string) string {
	for _, p := range paths {
		if s := strings.TrimSpace(strings.TrimRight(readFile(p), "\x00")); s != "" {
			return s
		}
	}
	return ""
}

// field is the value of the first "key<sep>value" line in text.
func field(text, key string, sep byte) string {
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), string(sep))
		if ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// parseMeminfo returns MemTotal and MemAvailable in bytes (the file has kB).
func parseMeminfo(text string) (total, available uint64) {
	kb := func(key string) uint64 {
		n, _ := strconv.ParseUint(strings.TrimSuffix(field(text, key, ':'), " kB"), 10, 64)
		return n * 1024
	}
	return kb("MemTotal"), kb("MemAvailable")
}

func parseUptime(text string) float64 {
	first, _, _ := strings.Cut(strings.TrimSpace(text), " ")
	s, _ := strconv.ParseFloat(first, 64)
	return s
}

// ProgramMem is this process's resident memory, from /proc/self/status.
func ProgramMem() uint64 {
	for _, line := range strings.Split(readFile("/proc/self/status"), "\n") {
		if rest, ok := strings.CutPrefix(line, "VmRSS:"); ok {
			kb, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
			return kb << 10
		}
	}
	return 0
}
