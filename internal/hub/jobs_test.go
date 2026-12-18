package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nikbogman/homelab/internal/routes"
)

// homelab-jobs pushes a pending Job for an x-jobs Stack: hub Wakes compute,
// for that Stack, and pushes the idle deadline out.
func TestJobsWatchWakesForPendingJobs(t *testing.T) {
	homelabJobs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The Worker's path (deployments/homelab-jobs/src/index.ts), kept from before the rename.
		if r.URL.Path != "/gateway" && r.URL.Path != "/pending" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer gw" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		c.Write(r.Context(), websocket.MessageText, []byte(`{"pending":{"unreel":1,"other":3}}`))
		c.Read(r.Context()) // hold until the client goes
	}))
	defer homelabJobs.Close()

	addr, start := asleepAddr(t)
	compute := &fakeCompute{start: start}
	p := newPower(t, PowerConfig{Sender: compute, Probe: addr})
	before := p.idleAt.Load()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go (&JobsWatch{
		URL: homelabJobs.URL, Token: "gw", Power: p,
		Jobs: []routes.Job{{Stack: "unreel", IdleMinutes: 5}}, // "other" has no x-jobs here
	}).Run(ctx)

	for deadline := time.Now().Add(5 * time.Second); !p.autoWoken.Load(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("compute never woke")
		}
	}
	if n := compute.sends.Load(); n != 1 {
		t.Errorf("sent %d magic packets, want 1", n)
	}
	if p.idleAt.Load() < before+int64(4*time.Minute) {
		t.Error("a pending Job didn't push the idle deadline by the Stack's idle_minutes")
	}
	p.statusMu.Lock()
	by := p.pending.by
	p.statusMu.Unlock()
	if pending := p.Snapshot().JobsPending["unreel"]; by != "unreel" || pending != 1 {
		t.Errorf("woken by %q with %d pending, want unreel and 1", by, pending)
	}
}
