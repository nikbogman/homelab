package hub

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

type Sender interface {
	Send(macAddress string) error
}

type EventLogger interface {
	SendEvent(eventType, outcome string, identity *string, extra map[string]any)
}

// PowerConfig is everything Power needs, given once.
type PowerConfig struct {
	ComputeURL string // the compute program, for /suspend and /health
	MAC        string // compute's, for the magic packet
	// Probe is a Stack's upstream on compute (host:port), dialed to tell
	// whether compute is Reachable. Empty: no probe, and Jobs can't Wake.
	Probe string
	// StateFile keeps the switches, the auto-wake flag and compute's history
	// across restarts, which self-updates make routine. Empty: memory only.
	StateFile string
	Sender    Sender
	Logger    EventLogger
	// Client calls compute: hub's tsnet node's, whose identity compute sees.
	Client *http.Client
}

// Power is compute's power state as hub drives and sees it: Wake (from the
// UI, a route or Jobs), Reachable (a probe of a Stack's upstream), Suspend
// (from the UI, or once idle after an auto-wake), compute's history for
// GET /status, and the auto-wake and auto-suspend switches.
type Power struct {
	cfg          PowerConfig
	wakeTimeout  time.Duration
	pollEvery    time.Duration // probe interval while a wake is pending
	probeEvery   time.Duration
	probeTimeout time.Duration

	inflight   atomic.Int64
	idleAt     atomic.Int64 // unix nanos: latest last-use + that use's idle time
	idleWindow atomic.Int64 // the idle time that set idleAt, for the UI's countdown
	autoWoken  atomic.Bool  // only an auto-wake is ever auto-suspended

	autoWake    atomic.Bool
	autoSuspend atomic.Bool
	saveMu      sync.Mutex

	mu     sync.Mutex
	waking *wakeAttempt

	statusMu    sync.Mutex
	host        hostState
	pending     pendingWake
	jobsPending map[string]int // homelab-jobs' latest counts per Stack
	kick        chan struct{}
	// suspendReason is why the next suspend happens, for its event: "idle"
	// while hub's own idle suspend is in flight, "button" for the UI's,
	// else "" (the power button: hub can't tell it apart).
	suspendReason string
	suspendBy     string // the login that pressed Suspend, for reason "button"
}

type pendingWake struct {
	by string
	at time.Time
}

type wakeAttempt struct {
	done chan struct{}
	err  error
}

// NewPower checks the MAC and restores the saved state, if any.
func NewPower(c PowerConfig) (*Power, error) {
	if _, err := BuildMagicPacket(c.MAC); err != nil {
		return nil, err
	}
	if c.Client == nil {
		c.Client = &http.Client{Timeout: 10 * time.Second}
	}
	p := &Power{
		cfg:          c,
		wakeTimeout:  90 * time.Second,
		pollEvery:    250 * time.Millisecond,
		probeEvery:   15 * time.Second,
		probeTimeout: 300 * time.Millisecond,
		kick:         make(chan struct{}, 1),
	}
	p.idleAt.Store(time.Now().UnixNano())
	p.autoWake.Store(true)
	p.autoSuspend.Store(true)
	if err := p.load(); err != nil {
		return nil, err
	}
	return p, nil
}

// Run probes compute and suspends it once idle, until ctx ends.
func (p *Power) Run(ctx context.Context) {
	if p.cfg.Probe != "" {
		go p.runProbe(ctx)
	}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.suspendIfIdle(ctx)
		}
	}
}

// Probes reports whether Power has an address to tell compute is Reachable
// by. Without one, nothing but the UI's Wake can wake compute.
func (p *Power) Probes() bool { return p.cfg.Probe != "" }

// Switches are auto-wake and auto-suspend.
func (p *Power) Switches() (wake, suspend bool) { return p.autoWake.Load(), p.autoSuspend.Load() }

// SetSwitches sets either switch (nil leaves it as it is) for by, and saves
// them. Turning auto-suspend off and on again keeps a pending auto-wake, so
// it still gets suspended.
func (p *Power) SetSwitches(by string, wake, suspend *bool) {
	if wake != nil {
		p.autoWake.Store(*wake)
	}
	if suspend != nil {
		p.autoSuspend.Store(*suspend)
	}
	p.save()
	w, sp := p.Switches()
	go p.cfg.Logger.SendEvent("settings_changed", "succeeded", &by, map[string]any{"wake": w, "suspend": sp})
}

// Idle reports whether nothing is using compute through hub and no wake is
// running, so a restart drops nothing.
func (p *Power) Idle() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inflight.Load() == 0 && p.waking == nil
}

// Use marks compute in use for idle from now and until done is called, then
// idle from then: a request to a route, or a Stack's pending Jobs. It never
// pulls the idle deadline in: a short-idle use after a long-idle one doesn't
// cut the long one's time short.
func (p *Power) Use(idle time.Duration) (done func()) {
	p.inflight.Add(1)
	p.touch(idle)
	return func() { p.touch(idle); p.inflight.Add(-1) }
}

func (p *Power) touch(idle time.Duration) {
	until := time.Now().Add(idle).UnixNano()
	for {
		cur := p.idleAt.Load()
		if cur >= until {
			return
		}
		if p.idleAt.CompareAndSwap(cur, until) {
			p.idleWindow.Store(int64(idle))
			return
		}
	}
}

// WaitReachable returns once addr (default: the probe address) answers,
// Waking compute for by if it doesn't. With auto-wake off it returns at once and
// wakes nothing. Concurrent callers share one attempt, so a burst sends one
// packet; every upstream is on compute, so the attempt polls whichever addr
// started it.
func (p *Power) WaitReachable(ctx context.Context, by, addr string) error {
	if !p.autoWake.Load() {
		return nil
	}
	if addr == "" {
		addr = p.cfg.Probe
	}
	if addr == "" {
		return errors.New("hub: no address to tell compute is up by")
	}
	if p.up(ctx, addr) {
		return nil
	}
	p.mu.Lock()
	a := p.waking
	if a == nil {
		a = &wakeAttempt{done: make(chan struct{})}
		p.waking = a
		go p.wake(a, addr, by)
	}
	p.mu.Unlock()
	select {
	case <-a.done:
		return a.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// up reports whether the stack accepts TCP connections. Dialing the upstream
// on the LAN, not compute over the tailnet, avoids waiting for TLS on hub and
// for tailscaled to reconnect after resume, and proves the stack itself is up.
func (p *Power) up(ctx context.Context, addr string) bool {
	ctx, cancel := context.WithTimeout(ctx, p.probeTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// wake sends one packet. ponytail: no resend, so a lost packet costs a full
// timeout; resend every ~10s if that ever shows up in the logs.
//
// Events ship in the background: SendEvent is a synchronous HTTPS call to
// Grafana, which would delay the packet and the held requests.
func (p *Power) wake(a *wakeAttempt, addr, by string) {
	defer func() {
		p.mu.Lock()
		p.waking = nil
		p.mu.Unlock()
		close(a.done)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), p.wakeTimeout)
	defer cancel()

	log := p.cfg.Logger
	go log.SendEvent("autowake_requested", "requested", nil, nil)
	if a.err = p.cfg.Sender.Send(p.cfg.MAC); a.err != nil {
		go log.SendEvent("autowake_failed", "failed", nil, nil)
		return
	}
	p.wakeSent(by)
	for !p.up(ctx, addr) {
		select {
		case <-ctx.Done():
			a.err = ctx.Err()
			go log.SendEvent("autowake_failed", "timeout", nil, nil)
			return
		case <-time.After(p.pollEvery):
		}
	}
	p.autoWoken.Store(true)
	p.save()
	go log.SendEvent("autowake_succeeded", "succeeded", nil, nil)
}

// Wake sends the magic packet now, for by (the UI's caller), whatever the
// switches say. It doesn't wait for compute, and it's never auto-suspended.
func (p *Power) Wake(by string) error {
	// Packet first: SendEvent is a synchronous call to Grafana.
	err := p.cfg.Sender.Send(p.cfg.MAC)
	if err == nil {
		p.wakeSent(by) // before Grafana, so the wake's timing starts at the packet
	}
	log := p.cfg.Logger
	log.SendEvent("wake_requested", "requested", &by, nil)
	if err != nil {
		log.SendEvent("wake_failed", "failed", &by, nil)
		return err
	}
	log.SendEvent("wake_succeeded", "succeeded", &by, nil)
	return nil
}

// wakeSent records that a packet just went out on by's behalf, and probes
// fast until compute answers, so the wake's duration is measured to the
// poll interval.
func (p *Power) wakeSent(by string) {
	p.statusMu.Lock()
	p.pending = pendingWake{by: by, at: time.Now()}
	p.statusMu.Unlock()
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

// Suspend asks compute to suspend, for by (the UI's caller). A manual
// suspend also ends any auto-wake, so nothing is left to auto-suspend.
func (p *Power) Suspend(ctx context.Context, by string) error {
	log := p.cfg.Logger
	log.SendEvent("suspend_requested", "requested", &by, nil)
	if err := p.suspend(ctx, "button", by); err != nil {
		log.SendEvent("suspend_failed", "failed", &by, nil)
		return err
	}
	p.autoWoken.Store(false)
	p.save()
	log.SendEvent("suspend_succeeded", "succeeded", &by, nil)
	return nil
}

func (p *Power) suspendIfIdle(ctx context.Context) {
	if !p.autoSuspend.Load() || !p.autoWoken.Load() || p.inflight.Load() > 0 ||
		time.Now().UnixNano() < p.idleAt.Load() {
		return
	}
	if p.suspend(ctx, "idle", "") != nil {
		p.cfg.Logger.SendEvent("autosuspend_failed", "failed", nil, nil)
		return
	}
	p.autoWoken.Store(false)
	p.save()
	p.cfg.Logger.SendEvent("autosuspend_succeeded", "succeeded", nil, nil)
}

// suspend calls compute's /suspend, with the reason (and who asked) its event
// will carry. The reason is set before the call: the probe may see compute go
// down before compute answers.
func (p *Power) suspend(ctx context.Context, reason, by string) error {
	p.setSuspend(reason, by)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.ComputeURL+"/suspend", nil)
	if err == nil {
		var resp *http.Response
		if resp, err = p.cfg.Client.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				err = fmt.Errorf("compute: HTTP %d", resp.StatusCode)
			}
		}
	}
	if err != nil {
		p.setSuspend("", "")
	}
	return err
}

func (p *Power) setSuspend(reason, by string) {
	p.statusMu.Lock()
	p.suspendReason, p.suspendBy = reason, by
	p.statusMu.Unlock()
}
