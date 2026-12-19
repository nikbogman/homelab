package hubdocker

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUsageLog(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	var u usageLog
	u.add(t0, 100, 0)                              // baseline: no CPU yet
	u.add(t0.Add(15*time.Second), 300, 15_000_000) // 15 s of CPU in 15 s: 1 core
	u.add(t0.Add(30*time.Second), 200, 22_500_000) // 0.5 core; peaks stay
	if len(u.buckets) != 1 || u.buckets[0].Mem != 300 || u.buckets[0].CPU != 1 {
		t.Fatalf("one bucket, peaks kept: %+v", u.buckets)
	}
	u.stop()
	u.add(t0.Add(6*time.Minute), 50, 1_000) // restarted: counter reset, no CPU
	if len(u.buckets) != 2 || u.buckets[1].CPU != 0 || u.buckets[1].Mem != 50 {
		t.Fatalf("new bucket after restart: %+v", u.buckets)
	}
	u.add(t0.Add(25*time.Hour), 70, 2_000)
	if len(u.buckets) != 1 || u.buckets[0].Mem != 70 {
		t.Fatalf("older than a day dropped: %+v", u.buckets)
	}
}

func TestCgroupCounters(t *testing.T) {
	dir := t.TempDir() + string(filepath.Separator)
	os.WriteFile(dir+"cpu.stat", []byte("usage_usec 1240919700\nuser_usec 674179105\n"), 0o644)
	os.WriteFile(dir+"memory.events", []byte("low 0\nmax 3\noom 1\noom_kill 2\noom_group_kill 0\n"), 0o644)
	if got := cpuUsec(dir); got != 1240919700 {
		t.Errorf("cpuUsec = %d", got)
	}
	os.WriteFile(dir+"cpu.max", []byte("200000 100000"), 0o644)
	if got := cpuLimit(dir); got != 2 {
		t.Errorf("cpuLimit = %v", got)
	}
	os.WriteFile(dir+"memory.current", []byte("671088640\n"), 0o644)
	os.WriteFile(dir+"memory.stat", []byte("anon 200000000\nfile 400000000\ninactive_file 300000000\n"), 0o644)
	if got := workingSet(dir); got != 371088640 {
		t.Errorf("workingSet = %d", got)
	}
	if got := oomKills(dir); got != 2 {
		t.Errorf("oomKills = %d", got)
	}
}

func TestUsageSurvivesRestart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "agent-usage.json")
	t0 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	u := usageLog{file: file}
	u.add(t0, 100, 0)
	u.add(t0.Add(15*time.Second), 300, 15_000_000) // same bucket: not saved yet
	u.add(t0.Add(5*time.Minute), 200, 16_000_000)  // a new bucket saves both
	restarted := usageLog{file: file}
	restarted.load()
	if len(restarted.buckets) != 2 || restarted.buckets[0].Mem != 300 || !restarted.buckets[1].At.Equal(t0.Add(5*time.Minute)) {
		t.Fatalf("after restart: %+v", restarted.buckets)
	}
}
