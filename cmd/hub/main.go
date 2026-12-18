package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nikbogman/homelab/internal/agent"
	"github.com/nikbogman/homelab/internal/eventlog"
	"github.com/nikbogman/homelab/internal/hub"
	"github.com/nikbogman/homelab/internal/hubstacks"
	"github.com/nikbogman/homelab/internal/routes"
	"github.com/nikbogman/homelab/internal/stacks"
	"github.com/nikbogman/homelab/internal/tailnet"
	"github.com/nikbogman/homelab/ui"
)

// version is set at build time (-ldflags "-X main.version=..."): a release
// tag for release builds, which update themselves; anything else doesn't.
var version = "dev"

func main() {
	log.Printf("hub %s", version)
	cfg := hub.ConfigFromEnv()
	rs, err := routes.Load(cfg.RoutesFile)
	if err != nil {
		log.Fatal(err)
	}
	for _, r := range rs.Routes {
		if r.Name == cfg.Hostname {
			log.Fatalf("route %q has hub's own hostname", r.Name)
		}
	}

	grafanaCfg := eventlog.MustGrafanaConfig()
	logger := eventlog.NewGrafanaCloudLogger(grafanaCfg.LokiURL, grafanaCfg.LokiUser, grafanaCfg.LokiAPIKey, "hub")
	sender := hub.NewWakeOnLanSender()
	router := hub.NewRouter(cfg.ComputeURL, cfg.MACAddress, sender, logger)
	router.SetStacks(rs.Stacks)
	if err := router.LoadState(cfg.StateFile); err != nil {
		log.Fatal(err)
	}

	cfg.Config.OnWake = router.WakeRequested
	handler, err := hub.NewHandler(cfg.Config, sender, logger)
	if err != nil {
		log.Fatal(err)
	}

	// hub's own tailnet node (homelab.<tailnet>.ts.net): hub runs no
	// tailscaled, so this node is both how the UI reaches /wake and /settings
	// and how hub reaches compute.
	node := hub.Node(cfg.Hostname, cfg.TsnetDir)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	tsStatus, err := node.Up(ctx)
	if err != nil {
		log.Fatalf("tsnet node %s: %v", cfg.Hostname, err)
	}
	cancel()
	tailnetClient := node.HTTPClient()
	router.SetHTTPClient(tailnetClient)

	mux := http.NewServeMux()
	mux.Handle("/", handler)
	mux.Handle("/settings", tailnet.RequireTailnetIdentity(router.SettingsHandler()))
	mux.Handle("GET /status", tailnet.RequireTailnetIdentity(router.StatusHandler()))
	// Loopback too, like /wake: hub-side jobs (a stack's backup) suspend compute after waking it.
	mux.Handle("POST /suspend", tailnet.RequireTailnetIdentityOrLoopback(router.SuspendHandler()))
	// The coding agent, a stack on hub (deploys hub/agent): read every 15 s
	// for /status, and stopped or started from the UI.
	agentWatch := agent.New(logger)
	router.SetAgent(agentWatch.Status)
	go agentWatch.Run(context.Background(), 15*time.Second)
	for _, action := range []string{"stop", "start"} {
		mux.Handle("POST /agent/"+action, tailnet.RequireTailnetIdentity(agentWatch.Control(action)))
	}
	// hub's own Stacks, for the UI's memory split and alerts.
	var hubStacks atomic.Pointer[[]hubstacks.Stack]
	router.SetHubStacks(func() []hubstacks.Stack {
		if s := hubStacks.Load(); s != nil {
			return *s
		}
		return nil
	})
	go func() {
		for {
			s := hubstacks.Read(context.Background())
			hubStacks.Store(&s)
			time.Sleep(15 * time.Second)
		}
	}()
	// The control page itself, built from the same data as /status.
	ui.New(router.StatusJSON).Mount(mux, tailnet.RequireTailnetIdentity)

	for _, r := range rs.Routes {
		h, err := router.RouteHandler(r)
		if err != nil {
			log.Fatal(err)
		}
		if r.Path == "" {
			log.Printf("hub route %s on tsnet host %s -> %s", r.Name, r.Name, r.Upstream)
			go func() { log.Fatal(hub.ServeHostname(r, cfg.TsnetDir, h)) }()
			continue
		}
		// The stack sees the path without its prefix; /<path> redirects to /<path>/.
		log.Printf("hub route %s on %s%s -> %s", r.Name, cfg.Hostname, r.Path, r.Upstream)
		mux.Handle(r.Path+"/", http.StripPrefix(r.Path, h))
	}
	// "homelab.tail1234.ts.net." -> "tail1234.ts.net", for the routes' URLs.
	if _, domain, ok := strings.Cut(strings.TrimSuffix(tsStatus.Self.DNSName, "."), "."); ok {
		router.SetURLs(cfg.Hostname, domain)
	}
	// Every upstream is on compute, so the first one tells whether it's up.
	probeAddr := ""
	if len(rs.Routes) > 0 {
		u, err := url.Parse(rs.Routes[0].Upstream)
		if err != nil {
			log.Fatal(err)
		}
		probeAddr = u.Host
		go router.RunProbe(context.Background(), probeAddr, 15*time.Second)
	}
	if cfg.JobsURL != "" && len(rs.Jobs) > 0 {
		// ponytail: Waking for Jobs needs a route to probe; every setup has one.
		if probeAddr == "" {
			log.Print("hub: x-jobs stacks but no route to probe compute with; Jobs won't Wake it")
		}
		log.Printf("hub: watching homelab-jobs for %d stack(s)", len(rs.Jobs))
		go (&hub.JobsWatch{URL: cfg.JobsURL, Token: cfg.JobsToken, Jobs: rs.Jobs, Router: router, ProbeAddr: probeAddr}).Run(context.Background())
	}

	log.Printf("hub serving https://%s on the tailnet", cfg.Hostname)
	go func() { log.Fatal(hub.ServeNode(node, false, mux)) }()
	// Loopback too, for /wake from a shell on the hub (no identity there).
	addr := net.JoinHostPort(cfg.BindHost, cfg.Port)
	log.Printf("hub listening on %s", addr)
	go func() { log.Fatal(http.ListenAndServe(addr, mux)) }()

	go router.RunIdleSuspend(context.Background())

	// hub's own stacks (deploys/hub), synced like compute's. hub is always on,
	// so a push reaches them within cfg.Update.Every.
	if cfg.StacksDir != "" {
		sync, report := stacks.New(cfg.StacksDir, "", logger), eventlog.Once(logger, "stacks_sync_failed")
		go func() {
			for {
				report(sync.Sync(context.Background()))
				time.Sleep(cfg.Update.Every)
			}
		}()
	}

	// Returns when the routes or the binary changed: exit, and systemd
	// (Restart=always) starts hub again on the new ones.
	(&hub.Updates{
		ComputeURL: cfg.ComputeURL,
		RoutesFile: cfg.RoutesFile,
		Current:    rs,
		Binary:     cfg.Update.Updater("hub", version),
		Router:     router,
		Logger:     logger,
		Every:      cfg.Update.Every,
		Client:     &http.Client{Transport: tailnetClient.Transport, Timeout: 10 * time.Second},
	}).Run(context.Background())
	// Exit 0 straight away: closing the node first would make the listener
	// goroutines log.Fatal (exit 1), which systemd counts as a failure.
	log.Print("restarting for an update")
	os.Exit(0)
}
