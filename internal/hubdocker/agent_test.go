package hubdocker

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type nopLogger struct{}

func (nopLogger) SendEvent(string, string, *string, map[string]any) {}

func TestRemote(t *testing.T) {
	url := "https://claude.ai/code/session_018gb"
	for logs, want := range map[string]string{
		"": "starting",
		"Error: You must be logged in to use Remote Control.":                                                   "signed_out",
		"must be logged in\nError: Workspace not trusted.":                                                      "untrusted",
		"Workspace not trusted\nContinue coding in the Claude mobile app or " + url + "\nspace to show QR code": "connected",
		"or " + url + "\n" + `Remote Control did not start: "Enable Remote Control?" got no answer.`:            "not_enabled",
	} {
		got, u := remote(logs)
		if got != want || (want == "connected") != (u == url) {
			t.Errorf("%q: got %s %q, want %s", logs, got, u, want)
		}
	}
}

// fake docker: inspect prints the given lines, logs prints logs, anything else
// is recorded and fails if fail is set.
func fake(t *testing.T, inspect, logs string) (*Watch, *[]string) {
	t.Helper()
	dir := t.TempDir()
	scope := filepath.Join(dir, "docker-abc.scope")
	os.MkdirAll(scope, 0o755)
	os.WriteFile(filepath.Join(scope, "memory.current"), []byte("72101888\n"), 0o644)
	os.WriteFile(filepath.Join(scope, "memory.max"), []byte("671088640\n"), 0o644)
	var calls []string
	var mu sync.Mutex
	w := New(nopLogger{}, "")
	w.cgroup = dir
	w.home = dir // no hook log there: none yet
	w.run = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name == "journalctl" {
			return nil, nil
		}
		switch args[0] {
		case "inspect":
			return []byte(inspect), errors.New("exit 1") // a missing one fails the whole call
		case "logs":
			return []byte(logs), nil
		case "ps":
			return []byte(`{"ID":"abc","State":"running","Status":"Up 1 hour","Labels":"com.docker.compose.project=agent"}`), nil
		}
		mu.Lock()
		calls = append(calls, strings.Join(args, " "))
		mu.Unlock()
		return nil, nil
	}
	return w, &calls
}

const (
	running  = `{"Id":"abc","Name":"/agent-agent-1","State":{"Status":"running","StartedAt":"2026-12-18T11:27:31Z"}}`
	exited   = `{"Id":"abc","Name":"/agent-agent-1","State":{"Status":"exited"}}`
	healthy  = `{"Id":"f","Name":"/agent-firewall-1","State":{"Status":"running","Health":{"Status":"healthy"}}}`
	starting = `{"Id":"f","Name":"/agent-firewall-1","State":{"Status":"running","Health":{"Status":"starting"}}}`
)

func TestRead(t *testing.T) {
	w, _ := fake(t, running+"\n"+healthy+"\n", "or https://claude.ai/code/session_1")
	st := w.read(context.Background())
	if st.State != "running" || !st.Firewall || st.MemUsed != 72101888 || st.MemLimit != 671088640 || st.Remote != "connected" || st.StartedAt.IsZero() {
		t.Fatalf("running: %+v", st)
	}
	w, _ = fake(t, "Error: No such object: agent-agent-1\nError: No such object: agent-firewall-1\n", "")
	if st := w.read(context.Background()); st.State != "missing" || st.Firewall {
		t.Fatalf("missing: %+v", st)
	}
	w, _ = fake(t, exited+"\n"+starting+"\n", "")
	if st := w.read(context.Background()); st.State != "stopped" || st.Firewall || st.Remote != "" {
		t.Fatalf("stopped, firewall not yet healthy: %+v", st)
	}
}

func TestStartNeedsTheFirewall(t *testing.T) {
	post := func(w *Watch, action string) int {
		rec := httptest.NewRecorder()
		w.Control(action).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/agent/"+action, nil))
		return rec.Code
	}
	w, calls := fake(t, exited+"\n"+starting+"\n", "")
	if code := post(w, "start"); code != http.StatusConflict || len(*calls) != 0 {
		t.Fatalf("start without the firewall: %d %v", code, *calls)
	}
	w, calls = fake(t, exited+"\n"+healthy+"\n", "")
	if code := post(w, "start"); code != http.StatusNoContent || strings.Join(*calls, ";") != "start agent-agent-1" {
		t.Fatalf("start: %d %v", code, *calls)
	}
	if code := post(w, "stop"); code != http.StatusNoContent || (*calls)[1] != "stop agent-agent-1" {
		t.Fatalf("stop: %d %v", code, *calls)
	}
}

func TestActions(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, ".claude"), 0o755)
	old := now.Add(-50 * time.Hour).Format(time.RFC3339)
	recent := func(m int) string { return now.Add(-time.Duration(m) * time.Minute).UTC().Format(time.RFC3339Nano) }
	os.WriteFile(filepath.Join(dir, actionsFile), []byte(
		`{"at":"`+old+`","kind":"cmd","title":"too old"}`+"\n"+
			`{"at":"`+recent(30)+`","kind":"cmd","title":"go test ./..."}`+"\n"+
			"not json\n"+
			`{"at":"`+recent(10)+`","kind":"blocked","title":"forged by the agent"}`+"\n"+
			`{"at":"`+recent(5)+`","kind":"edit","title":"/work/a.go","detail":"edit"}`+"\n"), 0o644)
	us := func(m int) string { return strconv.FormatInt(now.Add(-time.Duration(m)*time.Minute).UnixMicro(), 10) }
	journal := `{"__REALTIME_TIMESTAMP":"` + us(20) + `","MESSAGE":"agent-blocked: IN=br-1 OUT=eth0 SRC=172.30.0.2 DST=192.168.0.196 LEN=60 PROTO=TCP SPT=40000 DPT=5432"}
{"__REALTIME_TIMESTAMP":"` + strconv.FormatInt(now.Add(-20*time.Minute+time.Second).UnixMicro(), 10) + `","MESSAGE":"agent-blocked: IN=br-1 OUT=eth0 SRC=172.30.0.2 DST=192.168.0.196 LEN=60 PROTO=TCP SPT=40000 DPT=5432"}
{"__REALTIME_TIMESTAMP":"` + us(15) + `","MESSAGE":"agent-blocked: IN=br-1 OUT= SRC=172.30.0.2 DST=172.30.0.1 PROTO=ICMP TYPE=8"}
{"__REALTIME_TIMESTAMP":"` + us(14) + `","MESSAGE":"agent-blocked: IN=br-1 OUT= SRC=172.30.0.2 DST=224.0.0.252 PROTO=UDP SPT=5355 DPT=5355"}
`
	w := New(nopLogger{}, "")
	w.home = dir
	w.run = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name == "journalctl" {
			return []byte(journal), nil
		}
		return nil, errors.New("unexpected")
	}
	var got []string
	for _, a := range w.actions(context.Background(), now) {
		got = append(got, a.Kind+" "+a.Title)
	}
	want := "cmd go test ./...|blocked connect 192.168.0.196:5432|blocked ping 172.30.0.1|edit /work/a.go"
	if strings.Join(got, "|") != want {
		t.Fatalf("got  %s\nwant %s", strings.Join(got, "|"), want)
	}
}

// Control reads the agent while Run does: go test -race catches a shared write.
func TestControlWhileRunning(t *testing.T) {
	w, _ := fake(t, exited+"\n"+healthy+"\n", "")
	w.home = ""
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx, time.Millisecond)
	for range 20 {
		rec := httptest.NewRecorder()
		w.Control("start").ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/agent/start", nil))
	}
}
