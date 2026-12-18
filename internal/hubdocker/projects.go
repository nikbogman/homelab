package hubdocker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"strings"
)

// Project is one Compose project running on hub: one of hub's Stacks as
// Docker reports it, where the glossary's Stack is what deploys says.
type Project struct {
	Name    string `json:"name"`
	Up      bool   `json:"up"`
	Status  string `json:"status,omitempty"` // Docker's words for its worst container, e.g. "Exited (137) 4 minutes ago"
	MemUsed uint64 `json:"mem_used,omitempty"`
}

type container struct {
	ID, Names, State, Status, Labels string
}

// readProjects lists hub's Compose projects. A project is up when a container of
// it runs and none has failed: exited non-zero, restarting, dead or
// unhealthy. A one-shot container that exited 0 (a seed) is fine.
func (w *Watch) readProjects(ctx context.Context) []Project {
	out, err := w.run(ctx, "docker", "ps", "-a", "--no-trunc", "--format", "{{json .}}")
	if err != nil {
		return nil
	}
	return parseProjects(out, func(id string) uint64 { return readUint(w.scope(id) + "memory.current") })
}

func parseProjects(ps []byte, mem func(id string) uint64) []Project {
	byName := map[string]*Project{}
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
			s = &Project{Name: project, Up: true}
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
	out := make([]Project, 0, len(byName))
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
