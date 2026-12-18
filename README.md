<div align="center">

<img src="ui/static/icons/logo.svg" width="88" alt="">

# homelab

My home server, which sleeps until an app or a job needs it and deploys my apps on a git push.

![Go](https://img.shields.io/badge/Go-00ADD8?logo=go&logoColor=white)
![Tailscale](https://img.shields.io/badge/Tailscale-242424?logo=tailscale&logoColor=white)
![Docker Compose](https://img.shields.io/badge/Docker_Compose-2496ED?logo=docker&logoColor=white)
![Armbian](https://img.shields.io/badge/Armbian-FF6D00?logo=armbian&logoColor=white)
![AMD Ryzen](https://img.shields.io/badge/AMD_Ryzen-ED1C24?logo=amd&logoColor=white)
![Ubuntu](https://img.shields.io/badge/Ubuntu-E95420?logo=ubuntu&logoColor=white)
![GitHub Actions](https://img.shields.io/badge/GitHub_Actions-2088FF?logo=githubactions&logoColor=white)
![SOPS + age](https://img.shields.io/badge/SOPS_+_age-3A3F47)
![Grafana Loki](https://img.shields.io/badge/Grafana_Loki-F46800?logo=grafana&logoColor=white)

</div>

## What it does

- **Wake on request.** Open an app and the server wakes up: hub, on an always-on box, holds the request, sends Wake-on-LAN, and proxies once the app answers, in about 7 seconds. When nothing has used it for a while, it goes back to sleep, but only if hub woke it.
- **Push to deploy, on both machines.** Apps are plain Docker Compose stacks in the [deploys](https://github.com/nikbogman/deploys) repo, in a folder per machine (`compute/`, `hub/`). Pushing to `main` deploys them: each machine's program pulls the repo and brings up what changed in its folder.
- **Background jobs from the cloud.** Apps on Cloudflare queue Jobs in homelab-jobs; the server wakes for them, a runner stack runs them, and the app reads the result. Nothing at home is reachable from the internet.
- **Secrets in git, encrypted.** Each stack's secrets are SOPS-encrypted for two age keys, the dev machine's and its own machine's, and decrypted only where they're used.
- **Self-updating, with rollback.** Tagging a release ships both programs: each device installs the new binary on its own, and puts the old one back if the new one won't start.
- **One hostname per app, tailnet only.** Every app gets `https://<app>.<tailnet>.ts.net`, with TLS and the caller's identity from Tailscale. A firewall lets only hub reach an app's port on the LAN.
- **A control page.** homelab, the UI, shows the server as a chip: its cores light up while it's awake, and its pins count down to suspend. Pages for Home (state, why it woke, Wake and Suspend, hub's memory), Apps (each stack, its status and settings), Activity (two days of wakes, suspends and finished Jobs), Agent (the coding agent on hub: its state, what it did, Stop and Start) and System (both machines' hardware, memory and disk, plus the auto-wake and auto-suspend switches).

## How it works

![Architecture, left to right: a phone or laptop on the tailnet sends a request to the hub program (1), which sends compute a Wake-on-LAN packet (2) and proxies the request to its app stacks once compute answers (3); a firewall lets only hub reach those ports. The hub program also serves the homelab UI, calls the compute program for Suspend and compute's hardware (/health), and deploys hub's own stacks: Home Assistant, and the coding agent, a sandboxed Claude Code that reaches only the internet and connects out to Anthropic, where the phone's Claude app drives it over Remote Control. It holds a WebSocket to homelab-jobs on Cloudflare, where apps queue Jobs that runner stacks on compute claim. Both programs pull the deploys repo from GitHub, and events go to Grafana Cloud.](docs/architecture.svg)

Two machines, named for their jobs: hub is always on and wakes the other, compute does the heavy work. Each runs one Go program named after it.

| Machine | Hardware | Role |
|---|---|---|
| **compute** | Ryzen 3 3250U, 8GB RAM, Ubuntu Server, Ethernet | The server. Runs the compute program and the heavy stacks. Suspended until needed. |
| **hub** | H96 Max TV box, Armbian, Ethernet | Always on, low power. Runs the hub program and small always-on stacks (Home Assistant, the coding agent). On the same LAN as compute, so its Wake-on-LAN broadcast lands. |

### The hub program <img src="https://cdn.simpleicons.org/go/00ADD8" height="16" alt="">

The Go program on hub: it serves the UI, wakes compute and proxies to it. Its tailnet presence is in-process tsnet nodes, separate from hub's own tailscaled: `homelab` serves the UI at `https://homelab.<tailnet>.ts.net/`, and each app gets its own.

1. **Wake.** A request to an app while compute sleeps sends one magic packet and holds the request until the app's port answers on the LAN.
2. **Proxy.** Then it reverse-proxies, with the caller's tailnet identity checked.
3. **Suspend.** After each app's `idle_minutes` without traffic, it asks compute to suspend, if it did the waking.
4. **Status.** It probes compute every 15 seconds and keeps two days of wakes and suspends for the UI.
5. **hub's stacks.** It deploys `deploys/hub/` the same way the compute program deploys compute's.

Routes come from each compute stack's `x-route` block, which the compute program serves at `/routes`. [More](cmd/hub/README.md).

### The compute program <img src="https://cdn.simpleicons.org/go/00ADD8" height="16" alt="">

The Go program on compute: it suspends compute, answers the health check and deploys compute's stacks. It runs outside Docker so it stays in control while Docker redeploys: every few minutes while awake, it pulls deploys, decrypts each stack's secrets, runs `docker compose up` for the `compute/` folders that changed (or `down` for removed ones), and keeps the firewall's port list current. The stack sync is shared code ([`internal/stacks`](internal/stacks/stacks.go)); the hub program runs it on `hub/`. [More](cmd/compute/README.md).

### Stacks <img src="https://cdn.simpleicons.org/docker/2496ED" height="16" alt="">

The apps: plain Compose projects in [deploys](https://github.com/nikbogman/deploys), one folder per machine. On compute, Immich and a shared Postgres (with pgvector) and Valkey; data lives under `/srv/stacks/`, and the photo library on the HDD, which spins down when idle. On hub, Home Assistant and the coding agent (Claude Code in a sandbox, reached through Remote Control in the Claude app; the UI's Agent page shows and stops it). homelab doesn't know what the apps are; it only runs them. [More](https://github.com/nikbogman/deploys/blob/main/README.md).

### Jobs <img src="https://cdn.simpleicons.org/cloudflareworkers/F38020" height="16" alt="">

Work an app on Cloudflare needs done on compute (a headed browser, the home IP, the HDD). Every connection starts from home.

1. **homelab-jobs** ([`deployments/homelab-jobs`](deployments/homelab-jobs/)), a Cloudflare Worker with a SQLite Durable Object, holds the Jobs: queued, running, done, or dead after 5 failed attempts. Apps enqueue and read results with [`@homelab/jobs`](packages/jobs/), over a service binding or HTTPS.
2. **The hub program** keeps a WebSocket open to homelab-jobs. While a stack with an `x-jobs` block has Jobs pending, it wakes compute and holds off suspend.
3. **Runner stacks** are the stacks that run Jobs. Their entrypoint is runner ([`cmd/runner`](cmd/runner/main.go), Go package [`internal/worker`](internal/worker/worker.go)): it claims Jobs, heartbeats their 2-minute lease, and hands each to the stack's worker process, in any language, as one JSON line on stdin; the process writes one line back on stdout. Leases, retries and backoff live in runner, so the worker process is a ten-line loop.

[More](https://github.com/nikbogman/deploys/blob/main/README.md#job-stacks) on how a stack opts in; rationale in [DESIGN.md](DESIGN.md#design-decisions).

### The UI <img src="https://cdn.simpleicons.org/go/00ADD8" height="16" alt="">

The control page, served by the hub program at `https://homelab.<tailnet>.ts.net/`: Go templates rendered from the hub program's own state, embedded in its binary, so it ships with the hub program's releases and only exists on the tailnet. A small script refreshes it and sends Wake, Suspend and the switches; no framework, no build step. Dark, in a status-board palette: green, yellow and red mark state only, and each state also has a shape and a word. [More](ui/README.md).

### Releases <img src="https://cdn.simpleicons.org/githubactions/2088FF" height="16" alt="">

How hub and compute ship. CI vets, tests and cross-builds on every push. A `vX.Y.Z` tag publishes a release; both services poll for it, check its `SHA256SUMS`, swap themselves, and are rolled back by systemd if they fail to start three times. Events from both go to Grafana Cloud's Loki. [More](DEPLOY.md).

## Run it

Notes for me, or an AI agent, to set it up again. Everything goes through [Task](https://taskfile.dev) over ssh; details in [DEPLOY.md](DEPLOY.md).

```sh
cp .env.example .env    # hosts, MAC address, tailnet URLs, Grafana token
task hub                # hub's base system: packages, Docker, zram, tailscaled
task                    # converge both machines: Docker, HDD spindown, network,
                        # stack sync setup, firewall, both programs
```

The UI comes with the hub program: open `https://homelab.<tailnet>.ts.net/` from a tailnet device.

Checks:

```sh
go vet ./... && go test ./...
```

After that, day to day:

- **Deploy an app:** push to deploys' `main`.
- **Change a secret:** `sops <machine>/<stack>/secrets.env` in deploys, then push.
- **Ship both programs:** tag `vX.Y.Z` here and push the tag.

## Docs

- [CONTEXT.md](CONTEXT.md): domain glossary, the vocabulary everything else uses
- [DESIGN.md](DESIGN.md): design decisions, request paths, security, limitations
- [DEPLOY.md](DEPLOY.md): deploying both machines and their programs, releases, stack sync setup
- A README next to each component's code: [hub](cmd/hub/README.md), [compute](cmd/compute/README.md), [ui](ui/README.md), [stacks](https://github.com/nikbogman/deploys/blob/main/README.md)

## Planned

- **Deploy status in the UI.** Both programs reporting each stack's last deploy (ok, or failed and why) for Apps and System.

## Notes

- Built for one person, me: one operator, one server, one tailnet.
- Names say what each thing does: homelab is the whole setup and the UI's address, hub is the always-on box and its program, compute is the server that does the work and its program, and runner stacks run the Jobs.
- The UI exists only on the tailnet: the hub program serves it, and every page needs a tailnet login.
- Wake-on-LAN needs both machines on one broadcast domain; a cold wake takes about 7 seconds, most of it firmware resume and the link training.
