package hubdocker

import (
	"context"
	"testing"
	"time"
)

func TestParseProjects(t *testing.T) {
	ps := `{"ID":"a1","Names":"homeassistant-homeassistant-1","State":"exited","Status":"Exited (137) 4 seconds ago","Labels":"com.docker.compose.project=homeassistant,x=y"}
{"ID":"a2","Names":"homeassistant-seed-1","State":"exited","Status":"Exited (0) 7 days ago","Labels":"com.docker.compose.project=homeassistant"}
{"ID":"a3","Names":"homeassistant-backup-1","State":"running","Status":"Up 8 days","Labels":"com.docker.compose.project=homeassistant"}
{"ID":"b1","Names":"agent-agent-1","State":"running","Status":"Up 1 hour","Labels":"com.docker.compose.project=agent"}
{"ID":"b2","Names":"agent-firewall-1","State":"running","Status":"Up 1 hour (healthy)","Labels":"com.docker.compose.project=agent"}
{"ID":"c1","Names":"loose","State":"running","Status":"Up","Labels":""}
{"ID":"d1","Names":"old-web-1","State":"exited","Status":"Exited (0) 1 day ago","Labels":"com.docker.compose.project=old"}
not json
`
	got := parseProjects([]byte(ps), func(id string) uint64 { return map[string]uint64{"a3": 2, "b1": 100, "b2": 1}[id] })
	want := []Project{
		{Name: "agent", Up: true, MemUsed: 101},
		{Name: "homeassistant", Up: false, Status: "Exited (137) 4 seconds ago", MemUsed: 2},
		{Name: "old", Up: false, Status: "stopped"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

// One pass of Run reads the agent and hub's projects through the same runner.
func TestRunReadsAgentAndProjects(t *testing.T) {
	w, _ := fake(t, running+"\n"+healthy+"\n", "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // one pass, then Run returns
	w.Run(ctx, time.Hour)
	if a := w.Agent(); a == nil || a.State != "running" {
		t.Fatalf("agent %+v", a)
	}
	if ps := w.Projects(); len(ps) != 1 || ps[0] != (Project{Name: "agent", Up: true, MemUsed: 72101888}) {
		t.Fatalf("projects %+v", ps)
	}
}
