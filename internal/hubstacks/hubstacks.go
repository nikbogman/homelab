// Package hubstacks reads hub's own Stacks (deploys hub/) from Docker for the
// UI: whether each is up, and how much memory its containers use. The UI
// splits hub's memory by them and raises an alert when one is down.
package hubstacks

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Stack is one Compose project on hub.
type Stack struct {
	Name    string `json:"name"`
	Up      bool   `json:"up"`
	Status  string `json:"status,omitempty"` // Docker's words for its worst container, e.g. "Exited (137) 4 minutes ago"
	MemUsed uint64 `json:"mem_used,omitempty"`
}

type container struct {
	ID, Names, State, Status, Labels string
}

// Read lists hub's Compose projects. A stack is up when a container of it
// runs and none has failed: exited non-zero, restarting, dead or
// unhealthy. A one-shot container that exited 0 (a seed) is fine.
func Read(ctx context.Context) []Stack {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "ps", "-a", "--no-trunc", "--format", "{{json .}}").Output()
	if err != nil {
		return nil
	}
	return parse(out, func(id string) uint64 {
		return readUint("/sys/fs/cgroup/system.slice/docker-" + id + ".scope/memory.current")
	})
}

func parse(ps []byte, mem func(id string) uint64) []Stack {
	byName := map[string]*Stack{}
	running := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(ps))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var c container
		if json.Unmarshal(sc.Bytes(), &c) != nil {
			continue
		}
		project := label(c.Labels, "com.docker.compose.project")
		if project == "" {
			continue
		}
		s := byName[project]
		if s == nil {
			s = &Stack{Name: project, Up: true}
			byName[project] = s
		}
		if c.State == "running" {
			running[project] = true
			s.MemUsed += mem(c.ID)
		}
		failed := c.State == "restarting" || c.State == "dead" || strings.Contains(c.Status, "(unhealthy)") ||
			(c.State == "exited" && !strings.HasPrefix(c.Status, "Exited (0)"))
		if failed && s.Up {
			s.Up, s.Status = false, c.Status
		}
	}
	out := make([]Stack, 0, len(byName))
	for name, s := range byName {
		if !running[name] && s.Up {
			s.Up, s.Status = false, "stopped"
		}
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// label is one key's value from docker ps's "k=v,k=v" Labels.
func label(labels, key string) string {
	for _, kv := range strings.Split(labels, ",") {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v
		}
	}
	return ""
}

func readUint(path string) uint64 {
	b, _ := os.ReadFile(path)
	n, _ := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	return n
}

// ProgramMem is this process's resident memory, from /proc/self/status.
func ProgramMem() uint64 {
	b, _ := os.ReadFile("/proc/self/status")
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, "VmRSS:"); ok {
			kb, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
			return kb << 10
		}
	}
	return 0
}
