package hub

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nikbogman/homelab/internal/routes"
	"github.com/nikbogman/homelab/internal/tailnet"
)

const testMAC = "AA:BB:CC:DD:EE:FF"

type noopLogger struct{}

func (noopLogger) SendEvent(string, string, *string, map[string]any) {}

type loggedEvent struct{ eventType, outcome, identity string }

type fakeLogger struct {
	mu     sync.Mutex
	events []loggedEvent
}

func (f *fakeLogger) SendEvent(eventType, outcome string, identity *string, _ map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e := loggedEvent{eventType: eventType, outcome: outcome}
	if identity != nil {
		e.identity = *identity
	}
	f.events = append(f.events, e)
}

// Fake compute: whatever listens on addr only starts once the magic packet
// "resumes" it, like a suspended host whose port refuses connections.
type fakeCompute struct {
	sends atomic.Int32
	macs  []string
	err   error
	start func()
}

func (f *fakeCompute) Send(mac string) error {
	f.sends.Add(1)
	f.macs = append(f.macs, mac)
	if f.err == nil && f.start != nil {
		go func() { time.Sleep(50 * time.Millisecond); f.start() }()
	}
	return f.err
}

func newPower(t *testing.T, c PowerConfig) *Power {
	t.Helper()
	if c.MAC == "" {
		c.MAC = testMAC
	}
	if c.ComputeURL == "" {
		c.ComputeURL = "http://unused"
	}
	if c.Sender == nil {
		c.Sender = &fakeCompute{}
	}
	if c.Logger == nil {
		c.Logger = noopLogger{}
	}
	p, err := NewPower(c)
	if err != nil {
		t.Fatal(err)
	}
	p.pollEvery = 10 * time.Millisecond
	return p
}

// asleepAddr is a local address that refuses until start opens it.
func asleepAddr(t *testing.T) (addr string, start func()) {
	t.Helper()
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr = l.Addr().String()
	l.Close()
	return addr, func() {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			t.Error(err)
			return
		}
		t.Cleanup(func() { l.Close() })
		go func() {
			for c, err := l.Accept(); err == nil; c, err = l.Accept() {
				c.Close()
			}
		}()
	}
}

func TestNewPowerRejectsAMalformedMAC(t *testing.T) {
	if _, err := NewPower(PowerConfig{MAC: "not-a-mac", Sender: &fakeCompute{}, Logger: noopLogger{}}); err == nil {
		t.Fatal("NewPower accepted a bad MAC")
	}
}

func TestConcurrentRequestsShareOneWake(t *testing.T) {
	stack := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	}))
	defer stack.Close()
	addr := stack.Listener.Addr().String()
	stack.Listener.Close() // refuses until "resume"
	compute := &fakeCompute{start: func() {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			t.Error(err)
			return
		}
		stack.Listener = l
		stack.Start()
	}}
	p := newPower(t, PowerConfig{Sender: compute})
	h, err := (&router{power: p}).handler(routes.Route{Name: "t", Upstream: "http://" + addr, Public: true, Wake: true}, "")
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
			if rec.Code != 200 || rec.Body.String() != "ok" {
				t.Errorf("got %d %q", rec.Code, rec.Body.String())
			}
		}()
	}
	wg.Wait()
	if n := compute.sends.Load(); n != 1 {
		t.Fatalf("WoL sent %d times, want 1", n)
	}
	if !p.autoWoken.Load() || !p.Idle() {
		t.Fatal("Power should remember it woke compute, and be idle again")
	}
}

func TestPrivateRouteNeedsIdentity(t *testing.T) {
	h, _ := (&router{power: newPower(t, PowerConfig{})}).handler(routes.Route{Name: "t", Upstream: "http://unused"}, "")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("got %d, want 401", rec.Code)
	}
}

func TestShortUseDoesNotCutLongOneShort(t *testing.T) {
	p := newPower(t, PowerConfig{})
	p.Use(30 * time.Minute)()
	p.Use(5 * time.Minute)()
	if left := time.Until(time.Unix(0, p.idleAt.Load())); left < 29*time.Minute {
		t.Fatalf("deadline pulled in to %s", left)
	}
	p.idleAt.Store(0)
	p.Use(5 * time.Minute)()
	if left := time.Until(time.Unix(0, p.idleAt.Load())); left > 5*time.Minute {
		t.Fatalf("deadline %s, want <= 5m", left)
	}
}

func TestAutoSwitches(t *testing.T) {
	compute := &fakeCompute{}
	p := newPower(t, PowerConfig{Sender: compute})
	req := httptest.NewRequest("POST", "/settings", strings.NewReader("suspend=false&wake=false"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	p.SettingsHandler().ServeHTTP(rec, req)
	if rec.Body.String() != `{"suspend":false,"wake":false}`+"\n" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	// Auto-suspend off: no suspend call, even when idle after an auto-wake.
	p.autoWoken.Store(true)
	p.idleAt.Store(0)
	p.suspendIfIdle(t.Context())
	if !p.autoWoken.Load() {
		t.Fatal("suspended with auto-suspend off")
	}
	// Auto-wake off: Awake wakes nothing.
	if err := p.WaitReachable(t.Context(), "t", "127.0.0.1:1"); err != nil || compute.sends.Load() != 0 {
		t.Fatalf("auto-wake off: %v, %d packets", err, compute.sends.Load())
	}
}

func TestManualWakeAlwaysSendsAndIsLogged(t *testing.T) {
	compute, log := &fakeCompute{}, &fakeLogger{}
	p := newPower(t, PowerConfig{Sender: compute, Logger: log})
	p.autoWake.Store(false) // the UI's Wake ignores the switch
	p.Wake("nik@github")
	p.Wake("nik@github") // no guard against repeats
	if len(compute.macs) != 2 || compute.macs[0] != testMAC {
		t.Fatalf("packets %v", compute.macs)
	}
	if e := log.events[:2]; e[0] != (loggedEvent{"wake_requested", "requested", "nik@github"}) || e[1] != (loggedEvent{"wake_succeeded", "succeeded", "nik@github"}) {
		t.Fatalf("events %+v", e)
	}
	if !p.Snapshot().WakePending {
		t.Fatal("a manual Wake should show as pending")
	}

	compute.err, log.events = errors.New("network is unreachable"), nil
	if p.Wake("nik@github") == nil || log.events[len(log.events)-1] != (loggedEvent{"wake_failed", "failed", "nik@github"}) {
		t.Fatalf("failed wake: %+v", log.events)
	}
}

func TestSnapshotTracksWakesAndSuspends(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state.json")
	p := newPower(t, PowerConfig{StateFile: file})
	p.observe(false, time.Now()) // first probe: state known, no event
	p.Wake("nik@github")
	p.observe(true, time.Now().Add(8*time.Second))
	p.observe(true, time.Now().Add(9*time.Second)) // no change, no event
	p.observe(false, time.Now().Add(time.Hour))

	st := p.Snapshot()
	if st.Awake == nil || *st.Awake || len(st.Events) != 2 || st.Events[0].Type != "woke" || st.Events[1].Type != "suspended" {
		t.Fatalf("got %+v", st)
	}
	if st.LastWakeSeconds < 7.5 || st.LastWakeSeconds > 8.5 {
		t.Fatalf("last wake %vs, want ~8s", st.LastWakeSeconds)
	}
	if w, sl := st.Events[0], st.Events[1]; w.By != "nik@github" || w.Seconds != st.LastWakeSeconds || sl.Reason != "" {
		t.Fatalf("event details %+v %+v", w, sl)
	}

	// A restart keeps the history, and a first probe that agrees adds nothing.
	p2 := newPower(t, PowerConfig{StateFile: file})
	p2.observe(false, time.Now())
	if st2 := p2.Snapshot(); len(st2.Events) != 2 || st2.LastWakeSeconds != st.LastWakeSeconds {
		t.Fatalf("after restart: %+v", st2)
	}
	// Events older than eventsKept drop off.
	p2.observe(true, time.Now().Add(eventsKept+2*time.Hour))
	if st2 := p2.Snapshot(); len(st2.Events) != 1 || st2.WokenBy != "" {
		t.Fatalf("old events kept or stale woken_by: %+v", st2)
	}
}

func TestStatePersists(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state.json")
	p := newPower(t, PowerConfig{StateFile: file})
	p.autoWoken.Store(true)
	p.autoSuspend.Store(false)
	p.save()
	p2 := newPower(t, PowerConfig{StateFile: file})
	if !p2.autoWoken.Load() || p2.autoSuspend.Load() || !p2.autoWake.Load() {
		t.Fatalf("restored woken=%v suspend=%v wake=%v", p2.autoWoken.Load(), p2.autoSuspend.Load(), p2.autoWake.Load())
	}
}

func TestIdleSuspendAndJobsAreLogged(t *testing.T) {
	p := newPower(t, PowerConfig{})
	now := time.Now()
	p.observe(true, now)
	p.setSuspend("idle", "")
	p.observe(false, now.Add(time.Minute))

	p.JobsPending(map[string]int{"immich": 12})
	p.JobsPending(map[string]int{"immich": 9}) // 3 finished
	p.JobsPending(map[string]int{})            // the other 9, folded into one event

	evs := p.Snapshot().Events
	if len(evs) != 2 || evs[0].Reason != "idle" {
		t.Fatalf("events %+v", evs)
	}
	if j := evs[1]; j.Type != "jobs" || j.Stack != "immich" || j.Count != 12 {
		t.Fatalf("jobs event %+v", j)
	}
}

func TestUISuspendGoesThroughComputeAndIsLogged(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/suspend" {
			calls++
		}
	}))
	defer srv.Close()
	p := newPower(t, PowerConfig{ComputeURL: srv.URL})
	p.observe(true, time.Now())

	req := httptest.NewRequest(http.MethodPost, "/suspend", nil)
	req.Header.Set(tailnet.IdentityHeader, "nik@github")
	rec := httptest.NewRecorder()
	tailnet.RequireTailnetIdentity(p.SuspendHandler()).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || calls != 1 {
		t.Fatalf("got %d, %d compute calls", rec.Code, calls)
	}
	p.observe(false, time.Now().Add(time.Second))
	evs := p.Snapshot().Events
	if e := evs[len(evs)-1]; e.Reason != "button" || e.By != "nik@github" {
		t.Fatalf("suspend event %+v", e)
	}
}
