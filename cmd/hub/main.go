package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/nikbogman/homelab/internal/eventlog"
	"github.com/nikbogman/homelab/internal/hub"
	"github.com/nikbogman/homelab/internal/hubdocker"
	"github.com/nikbogman/homelab/internal/routes"
	"github.com/nikbogman/homelab/internal/stacks"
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
	grafanaCfg := eventlog.MustGrafanaConfig()
	logger := eventlog.NewGrafanaCloudLogger(grafanaCfg.LokiURL, grafanaCfg.LokiUser, grafanaCfg.LokiAPIKey, "hub")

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

	power, err := hub.NewPower(hub.PowerConfig{
		ComputeURL: cfg.ComputeURL, MAC: cfg.MACAddress, Probe: rs.ProbeAddr(), StateFile: cfg.StateFile,
		Sender: hub.NewWakeOnLanSender(), Logger: logger, Client: tailnetClient,
	})
	if err != nil {
		log.Fatal(err)
	}
	go power.Run(context.Background())

	// hub's Docker: its own Stacks and the coding agent, for the UI.
	docker := hubdocker.New(logger)
	go docker.Run(context.Background(), 15*time.Second)

	// "homelab.tail1234.ts.net." -> "tail1234.ts.net", for the routes' URLs.
	_, domain, _ := strings.Cut(strings.TrimSuffix(tsStatus.Self.DNSName, "."), ".")
	homelab, err := hub.NewHomelab(hub.HomelabConfig{
		Hostname: cfg.Hostname, Domain: domain, BindHost: cfg.BindHost, Routes: rs, Power: power, Docker: docker,
	})
	if err != nil {
		log.Fatal(err)
	}
	for _, r := range homelab.HostnameRoutes {
		log.Printf("hub route %s on tsnet host %s -> %s", r.Route.Name, r.Route.Name, r.Route.Upstream)
		go func() { log.Fatal(hub.ServeHostname(r.Route, cfg.TsnetDir, r.Handler)) }()
	}
	if cfg.JobsURL != "" && len(rs.Jobs) > 0 {
		log.Printf("hub: watching homelab-jobs for %d stack(s)", len(rs.Jobs))
		go (&hub.JobsWatch{URL: cfg.JobsURL, Token: cfg.JobsToken, Jobs: rs.Jobs, Power: power}).Run(context.Background())
	}

	log.Printf("hub serving https://%s on the tailnet", cfg.Hostname)
	go func() { log.Fatal(hub.ServeNode(node, false, homelab)) }()
	// Loopback too, for /wake from a shell on the hub (no identity there).
	addr := net.JoinHostPort(cfg.BindHost, cfg.Port)
	log.Printf("hub listening on %s", addr)
	go func() { log.Fatal(http.ListenAndServe(addr, homelab)) }()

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
		Power:      power,
		Logger:     logger,
		Every:      cfg.Update.Every,
		Client:     &http.Client{Transport: tailnetClient.Transport, Timeout: 10 * time.Second},
	}).Run(context.Background())
	// Exit 0 straight away: closing the node first would make the listener
	// goroutines log.Fatal (exit 1), which systemd counts as a failure.
	log.Print("restarting for an update")
	os.Exit(0)
}
