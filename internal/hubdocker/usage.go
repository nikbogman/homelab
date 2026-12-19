package hubdocker

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"time"
)

// Usage is the agent's peak memory and CPU in one bucket of the last day, for
// /agent's history: enough to tell whether a build fits under its cap.
type Usage struct {
	At  time.Time `json:"at"`  // the bucket's start
	Mem uint64    `json:"mem"` // peak bytes
	CPU float64   `json:"cpu"` // peak cores used, over one read interval
}

const (
	usageBucket = 5 * time.Minute
	usageKept   = 24 * time.Hour
)

// usageLog is the last day of Usage, saved to file (when set) at each new
// bucket, so a hub restart (a self-update) keeps the day.
type usageLog struct {
	file    string
	buckets []Usage
	cpuUsec uint64 // the cgroup's CPU counter at the last read
	cpuAt   time.Time
}

// add records one read: mem in bytes and the cgroup's cumulative CPU time.
// The first read after a (re)start only sets the CPU baseline.
func (u *usageLog) add(now time.Time, mem, cpuUsec uint64) {
	before := len(u.buckets)
	cores := 0.0
	if !u.cpuAt.IsZero() && cpuUsec >= u.cpuUsec && now.After(u.cpuAt) {
		cores = float64(cpuUsec-u.cpuUsec) / float64(now.Sub(u.cpuAt).Microseconds())
	}
	u.cpuUsec, u.cpuAt = cpuUsec, now
	at := now.Truncate(usageBucket)
	if n := len(u.buckets); n > 0 && u.buckets[n-1].At.Equal(at) {
		b := &u.buckets[n-1]
		b.Mem, b.CPU = max(b.Mem, mem), max(b.CPU, cores)
	} else {
		u.buckets = append(u.buckets, Usage{At: at, Mem: mem, CPU: cores})
	}
	i := 0
	for i < len(u.buckets) && now.Sub(u.buckets[i].At) > usageKept {
		i++
	}
	u.buckets = u.buckets[i:]
	if len(u.buckets) != before || i > 0 {
		u.save()
	}
}

// load reads the saved day, if any; a missing or bad file starts empty.
func (u *usageLog) load() {
	if b, err := os.ReadFile(u.file); err == nil {
		json.Unmarshal(b, &u.buckets)
	}
}

func (u *usageLog) save() {
	if u.file == "" {
		return
	}
	b, _ := json.Marshal(u.buckets)
	if os.WriteFile(u.file+".tmp", b, 0o644) == nil {
		os.Rename(u.file+".tmp", u.file)
	}
}

// stop forgets the CPU baseline: a new container starts its counter at zero.
func (u *usageLog) stop() { u.cpuAt = time.Time{} }

// cpuUsec reads usage_usec from a cgroup's cpu.stat.
func cpuUsec(dir string) uint64 {
	b, _ := os.ReadFile(dir + "cpu.stat")
	for line := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(line, "usage_usec "); ok {
			n, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			return n
		}
	}
	return 0
}

// oomKills reads oom_kill from a cgroup's memory.events: processes the kernel
// killed for going over the cap since the container started.
func oomKills(dir string) uint64 {
	b, _ := os.ReadFile(dir + "memory.events")
	for line := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(line, "oom_kill "); ok {
			n, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			return n
		}
	}
	return 0
}

// cpuLimit reads a cgroup's cpu.max ("200000 100000": 2 cores) in cores; 0
// for no cap.
func cpuLimit(dir string) float64 {
	b, _ := os.ReadFile(dir + "cpu.max")
	quota, period, _ := strings.Cut(strings.TrimSpace(string(b)), " ")
	q, err1 := strconv.ParseFloat(quota, 64) // "max" fails: no cap
	p, err2 := strconv.ParseFloat(period, 64)
	if err1 != nil || err2 != nil || p == 0 {
		return 0
	}
	return q / p
}

// workingSet is a cgroup's memory less its inactive file cache, as `docker
// stats` counts it: the kernel drops that cache before it kills anything, so
// memory.current alone sits at the cap after any build.
func workingSet(dir string) uint64 {
	cur := readUint(dir + "memory.current")
	b, _ := os.ReadFile(dir + "memory.stat")
	for line := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(line, "inactive_file "); ok {
			n, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			return cur - min(cur, n)
		}
	}
	return cur
}
