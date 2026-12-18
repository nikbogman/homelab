package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/nikbogman/homelab/internal/routes"
)

// JobsWatch Wakes compute while a Stack with an x-jobs block has Jobs pending in
// homelab-jobs, and keeps it up for that Stack's idle_minutes after the last
// one. homelab-jobs pushes the counts over a WebSocket that hub dials out
// to, so nothing on hub is reachable from Cloudflare.
type JobsWatch struct {
	URL, Token string // homelab-jobs and hub's token for it
	Jobs       []routes.Job
	Power      *Power
	Client     *http.Client

	// Every re-applies the last counts: keeps compute's idle deadline moving
	// while Jobs are pending, and retries a Wake that timed out.
	Every time.Duration
}

// Run keeps the WebSocket up until ctx ends. While it's down it polls
// GET /pending before every reconnect, at most a minute apart.
func (j *JobsWatch) Run(ctx context.Context) {
	if j.Client == nil {
		j.Client = &http.Client{Timeout: 10 * time.Second}
	}
	if j.Every == 0 {
		j.Every = 30 * time.Second
	}
	// ponytail: Waking for Jobs needs a route to probe; every setup has one.
	if !j.Power.Probes() {
		log.Print("hub: x-jobs stacks but no route to probe compute with; Jobs won't Wake it")
	}
	counts := make(chan map[string]int, 1)
	go j.apply(ctx, counts)

	backoff := time.Second
	for ctx.Err() == nil {
		connected := time.Now()
		err := j.stream(ctx, counts)
		if ctx.Err() != nil {
			return
		}
		if time.Since(connected) > time.Minute {
			backoff = time.Second
		}
		log.Printf("hub: homelab-jobs socket: %v; reconnecting in %s", err, backoff)
		if p, err := j.poll(ctx); err == nil {
			send(counts, p)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
}

func (j *JobsWatch) stream(ctx context.Context, counts chan map[string]int) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// The Worker keeps its old path name (like its GATEWAY_TOKEN secret).
	c, _, err := websocket.Dial(ctx, j.URL+"/gateway", &websocket.DialOptions{
		HTTPClient: j.Client,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + j.Token}},
	})
	if err != nil {
		return err
	}
	defer c.CloseNow()
	// homelab-jobs answers "ping" with "pong" without waking its DO; a socket
	// that stays silent for three pings is dead, Wi-Fi drop or not.
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				c.Write(ctx, websocket.MessageText, []byte("ping"))
			}
		}
	}()
	for {
		rctx, rcancel := context.WithTimeout(ctx, 100*time.Second)
		_, data, err := c.Read(rctx)
		rcancel()
		if err != nil {
			return err
		}
		if string(data) == "pong" {
			continue
		}
		var msg struct {
			Pending map[string]int `json:"pending"`
		}
		if err := json.Unmarshal(data, &msg); err == nil && msg.Pending != nil {
			send(counts, msg.Pending)
		}
	}
}

func (j *JobsWatch) poll(ctx context.Context) (map[string]int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, j.URL+"/pending", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+j.Token)
	resp, err := j.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("homelab-jobs /pending: %s", resp.Status)
	}
	var msg struct {
		Pending map[string]int `json:"pending"`
	}
	err = json.NewDecoder(resp.Body).Decode(&msg)
	return msg.Pending, err
}

// send keeps only the latest counts: an old snapshot is never worth acting on.
func send(ch chan map[string]int, p map[string]int) {
	select {
	case <-ch:
	default:
	}
	ch <- p
}

func (j *JobsWatch) apply(ctx context.Context, counts chan map[string]int) {
	t := time.NewTicker(j.Every)
	defer t.Stop()
	last := map[string]int{}
	for {
		select {
		case <-ctx.Done():
			return
		case p := <-counts:
			last = p
		case <-t.C:
		}
		j.Power.JobsPending(last)
		// Pending Jobs count as use of compute on their Stack's behalf, like a
		// request to a Wake route.
		for _, job := range j.Jobs {
			if last[job.Stack] > 0 {
				// A use that ends at once: it pushes the idle deadline out by the
				// Stack's idle_minutes, like a request that just finished.
				done := j.Power.Use(time.Duration(job.IdleMinutes) * time.Minute)
				done()
				go j.Power.WaitReachable(ctx, job.Stack, "")
			}
		}
	}
}
