# Design

Why the system is shaped the way it is, and what it can't do. Overview: [README](README.md#how-it-works). Vocabulary: [`CONTEXT.md`](CONTEXT.md). Routes, environment and deployment per surface: [hub](cmd/hub/README.md), [compute](cmd/compute/README.md), [ui](ui/README.md), [deploy](DEPLOY.md), [stacks](https://github.com/nikbogman/deploys/blob/main/README.md).

## Request paths

```mermaid
sequenceDiagram
    participant B as Browser (on the tailnet)
    participant W as hub program
    participant H as compute

    B->>W: GET / (Identity header from the hub program's tsnet node)
    W-->>B: the page, rendered from the hub program's state

    loop every 12 s
        B->>W: GET <page> (X-Partial)
        W-->>B: #app's contents
    end

    B->>W: POST /wake
    W->>H: WoL magic packet (UDP broadcast)
    W-->>B: 200/500 {wake: ...}

    B->>W: POST /suspend
    W->>H: POST /suspend (as the hub program's node)
    W-->>B: 200/502 {suspend: ...}

    loop while compute is awake, at most every 10 min
        W->>H: GET /health
        H-->>W: hardware, memory, disk
    end
```

Stacks in the hub program's routes file are reached through the hub program, which wakes compute on the first request:

```mermaid
sequenceDiagram
    participant C as Client (Immich app)
    participant G as hub program
    participant H as compute
    participant S as stack

    C->>G: request (Funnel, or tailnet-only)
    G->>S: TCP dial on the LAN (300ms)
    alt compute asleep
        G->>G: WoL (one packet, shared by concurrent requests)
        loop every 250ms until it connects, or 90s
            G->>S: TCP dial on the LAN
        end
    end
    G->>S: proxied request
    S-->>C: response
    Note over G,H: no route traffic for idle_minutes, and hub did the waking: POST /suspend
```

Workload traffic never touches compute. On hub it goes only through the hub program's stack routes, never its `/wake`.

Every wake, suspend and reachability change is logged as an event to Grafana Cloud. hub also keeps the last 48h in its state file for the UI (see "hub keeps compute's history" below).

## External integrations

| Integration | Purpose | Gotcha |
|---|---|---|
| **Tailscale** (`tailscale serve`) | TLS and identity injection in front of compute, on compute. WoL is a raw LAN broadcast, not over Tailscale. | The browser's device must be on the tailnet as a user-owned node, or no identity is injected. |
| **Tailscale tsnet** | All of hub's tailnet presence: the hub program's own node (`homelab`, for `/wake`, `/settings`, path routes, and its calls to compute) and one per hostname route (`<name>.<tailnet>.ts.net` on 443); Funnel for `public` ones. hub sets the identity header from a `WhoIs` lookup. | Each node is a separate tailnet device and needs `TS_AUTHKEY` on first start; it must be a user-owned (untagged) key, or compute sees no identity on the hub program's calls. Funnel must be enabled in the tailnet policy. |
| **Grafana Cloud Loki** | Event log. | No local collector, no retry: a transient outage drops the event. |

## Design decisions

- **The hub program serves the UI, rendered from its own state.** The pages are Go `html/template`s ([`ui/`](ui/)) embedded in the hub program's binary and served on its `homelab` node, so the UI ships with the hub program's releases and only exists on the tailnet. The UI does nothing without hub anyway, since every number on it comes from hub. The browser talks only to hub: Suspend goes through the hub program's `POST /suspend`, which calls compute as the hub program's node, and compute's hardware comes from the hub program's cached copy of the compute program's `/health`. A small script (~70 lines) refreshes the page and sends the actions; there's no framework and no build step. This replaced static files on Cloudflare Pages calling hub and compute across origins with CORS (`UI_ORIGIN`), a separate `task ui` deploy with wrangler, and a 650-line client that duplicated the formatting the hub program's data needed; the formatting is now Go, tested with `go test`. Before that, edge, a Go relay on Railway, had no authentication and needed a volume and an MTU workaround. Costs: compute sees hub, not the user, as the caller of Suspend (hub logs who pressed it, and the event carries their login); the countdown and pins move per refresh, not per second; times are in hub's time zone; no Wake or Suspend from a device that isn't on the tailnet.
- **Tailnet membership is the whole authorization boundary.** No allow-list: every page, `/status`, `/wake`, `/suspend` and `/settings` needs the identity header that only a tailnet caller gets.
- **One tsnet hostname per gated stack by default; a path prefix only for APIs.** Per-app prefix support is inconsistent: Jellyfin wants the prefix kept, Immich refuses subpaths outright. That also ruled out a generic `/proxy/<stack>/` route. hub runs an in-process tsnet node per route, so each gets `<name>.<tailnet>.ts.net` on 443, with no port limit and no Caddy on hub. This replaced one HTTPS port per route on hub's single hostname, which capped Funnel routes at two (ports 8443, 10000). A route may instead set `path` (e.g. `/api`), served by the hub program's own node beside `/wake`; hub strips the prefix, so the stack sees `/`. That suits an API whose client just takes a base URL, not a web UI that emits absolute links. Path routes are always tailnet-only: Funnel is per node, so a public path route would put `/wake` on Funnel too. A stack without an `x-route` block isn't reachable from outside compute at all: hub is the only way in. That replaced a Caddy stack (`caddy-tailscale`) that gave such stacks their own tsnet node with no auto-wake; once every reachable stack was gated, it served nothing. Cost: one node's RAM per route on hub, and a new tailnet device each.
- **One program on hub for both kinds of Wake.** The UI's Wake and wake-on-request both end in the same WoL packet from the same device, so they share one binary, one unit and one config. Auto-wake lives there because hub is the always-on device. Wake is still never implicit: only routes flagged `wake` in a stack's `x-route` block, and Stacks with an `x-jobs` block, trigger it; those are the opt-ins.
- **hub holds the request instead of answering 503.** The Immich mobile app doesn't render a "waking" page and doesn't reliably retry background uploads, so the request waits up to 90s for compute. Only on timeout does it return 503 with `Retry-After`.
- **compute keeps its DHCP address through suspend.** Without `ignore-carrier` in [its netplan config](deployments/compute/netplan.yaml), systemd-networkd dropped the address when the link went down at suspend and re-ran DHCP on every wake: ~4.7s of a ~9s cold wake. The lease now renews in the background.
- **The hub program's tailnet presence is its own tsnet nodes, not hub's tailscaled.** Its node `homelab` serves `/wake` and `/settings` and carries its calls to compute; hostname routes are tsnet nodes too. A hub release updates its Tailscale with it, and its identity checks are the hub program's own `WhoIs`, so hub doesn't depend on what else hub runs. hub does run a tailscaled (node `hub`, for apps like Home Assistant, which `tailscale serve` on 443), installed by `task hub`; hub ignores it. Costs: two kinds of tailnet device on one box, the nodes' RAM, and no Tailscale SSH to hub (deploys use its LAN address). Path routes, formerly `tailscale serve --set-path`, are a prefix on `homelab`'s mux.
- **hub checks the stack's own port on the LAN, not compute over the tailnet.** A TCP dial to the upstream takes ~15ms; a fresh TLS call to compute from the old Pi Zero hub took ~0.7s, and after resume also waits for tailscaled to reconnect. It also proves the stack itself is up, not just compute. 300ms per check, every 250ms. Cold wake went from ~17s to ~8–9s. compute is still used for `/suspend`.
- **Wake-path events ship after the packet, or in the background.** `SendEvent` is a synchronous HTTPS call to Grafana; on the old Pi Zero hub it delayed both the WoL and the release of held requests.
- **No shared state between hub and compute.** Awake is derived by probing the stack, not stored. The routes file comes from the compute program's `GET /routes` (or `task hub-program`). A single hub process makes one WoL per burst with an in-memory lock, so there's no Redis or other store.
- **Routes are declared in each stack's `compose.yml`, not in this repo.** A top-level `x-route` block (a Compose extension field, ignored by Docker) holds the route fields; `cmd/routes` reads every stack in the [deploys](https://github.com/nikbogman/deploys) repo with `docker compose config --format json`, takes the upstream from the service's published port, and generates both the hub program's routes file and stack-firewall's `PORTS`. The port lives in one place, so the three copies that used to drift (compose, routes file, firewall) can't. `docker compose config` resolves the `.env` interpolation locally, without Docker or compute, and returns JSON, so this repo stays stdlib-only, with no YAML parser. Cost: `task hub-program` and `task firewall` need a checkout of the stacks repo and each stack's `.env` (`STACKS_DIR`, default `../deploys`).
- **hub auto-suspends only what it auto-woke.** After `idle_minutes` with no request in flight and none finished, hub calls compute `/suspend`, but only if its own auto-wake brought compute up. A manual Wake from the UI is never undone behind your back.
- **Idle time is per route, shorter for stacks that never touch the HDD.** A route's request keeps compute up for that route's `idle_minutes`, and never shortens a longer one already running. An SSD-only stack can set e.g. 10 min; Immich (library on the HDD) keeps the 30-min default, matching `hd-idle`'s spin-down so a spun-up drive isn't suspended mid-idle. Fewer awake hours on the SSD-only path, same spin-up count on the HDD path.
- **Public vs tailnet-only is per route.** Path routes share 443 and are never public. A `public` hostname route listens with Funnel; the rest accept tailnet callers only. A tailnet-only route is never on Funnel, and hub sets its identity header from a `WhoIs` lookup (hostname routes) or Tailscale injects it (path routes), rejecting any request without it.
- **One Postgres and one Valkey for all of compute ([`db` stack](https://github.com/nikbogman/deploys/tree/main/db)).** Fewer containers, one place to back up, and less RAM on an 8GB machine. The image is the official Postgres 17 plus pgvector (`pgvector/pgvector`), not Immich's own Postgres 14 + VectorChord build: Immich needs a vector extension for its schema even with machine learning off, and auto-detects pgvector. VectorChord is faster for smart search; switch to `tensorchord/vchord-postgres` if machine learning is ever turned on. Costs: the Postgres version must stay in Immich's supported range (14–19); Immich's role is a superuser (Immich requires it), so it can read every other stack's database, and Immich's built-in backup (`pg_dumpall`) dumps them all. Valkey separates stacks by DB index, not by user.
- **Suspend-to-RAM only.** WoL after full shutdown (ACPI S5) is unreliable across BIOS/NIC configs. The suspend command isn't configurable.
- **No workload drain before suspend.** Suspend-to-RAM freezes every process and resumes it in place, so nothing is torn down. In-flight requests stall, though, and can run twice on retry; see [compute](cmd/compute/README.md#suspend-never-waits-for-in-flight-work).
- **The HDD spins down via `hd-idle`, not the drive's own timer.** The WD10EZEX ignores `hdparm -S` (tested), so `hd-idle` sends ATA standby after 30 min without I/O ([`deployments/compute/hd-idle`](deployments/compute/hd-idle)), and a system-sleep hook restarts it on resume, when the drive powers up spinning. `/mnt/hdd` is mounted `noatime` so reads don't cause writes. 30 min, not less: each spin-up wears the drive too.
- **Programs are named after their machines; the UI's address after the project.** The Go program on hub is `hub` and the one on compute is `compute` (until v0.9.0, gateway and hostd); the UI lives at `homelab.<tailnet>.ts.net` (until v0.9.0, waker). The old names each described one job of a program that had several. Cost: "hub" means the box or its program, and the context says which.
- **WoL needs one L2 broadcast domain.** Accepted rather than building a cross-subnet relay.
- **Events go straight to Grafana Cloud.** A self-hosted collector isn't worth it for low-volume audit events.
- **Go binaries under systemd for hub and compute.** No runtime to install on hub, and compute must stay controllable while Docker itself redeploys.
- **The UI is pages, and Home shows only what needs you.** One phone page grew a honeycomb, switches and two days of history; the redesign ([homelab](https://claude.ai/artifact/96bS5R5gymbBVo1EQiVYmS)) splits it into Home (state, Wake/Suspend, a tile per area), Apps, Activity, Agent and System, all from the same data as `GET /status`. Per-app settings show on each app's page but stay read-only, since they live in the stack's `x-route` block and deploy by push; making them editable needs hub to own them. Cost: five tabs where one scroll used to do.
- **Deploys are manual only, except what updates by pull.** A Deploy (`task`) sets devices up and ships units, environment and secrets. Stacks, routes and the two binaries update themselves by polling, because compute sleeps and nothing outside the LAN can reach either device: a push would have nowhere to land. Unit and environment changes stay manual: a bad one can't roll itself back.
- **compute deploys the Stacks.** It pulls deploys every few minutes while awake and runs `docker compose` for the folders that changed. In compute rather than a timer and script, so events, error handling and the routes file share code with the rest; it still decides from the repo alone, never from Docker's state. A fresh clone adopts `main` as deployed instead of applying it, so enabling the sync changes nothing that's running. A failed stack isn't retried until the next push touching it: a retry every poll would spam events and pull loops.
- **hub gets its routes from compute, not GitHub.** compute has the clone, Docker and the decrypted `.env` files that `docker compose config` needs, so `GET /routes` serves the same file `cmd/routes` makes on a dev machine. It answers only while compute is awake, which is the only time stacks change. The alternative, CI publishing the file to a release in the private deploys repo, needed a GitHub token on hub that expires every year.
- **hub and compute update from tagged releases, with rollback.** Release builds poll the `/releases/latest` redirect (not the API: 60 requests an hour per IP, shared by both devices), verify `SHA256SUMS`, and swap by rename. Tags, not every push, because hub is the only way to wake compute. Only binaries whose version is a release tag update, so a local build is pinned by construction, and a manual Deploy is never silently reverted. Three failed starts in a minute restore `.prev`, and the failed release is never reinstalled. A release that starts but misbehaves isn't caught; recovery is `task hub-program` over the LAN.
- **The UI's Apps page shows what deploys says should run, not what Docker reports.** `cmd/routes` and the compute program's `/routes` add every stack and its services (`stacks`) to the routes file, from the same `docker compose config` output, and hub passes them on in `GET /status`. compute still never reads Docker's state. Cost: a crashed container still shows its stack as up.
- **hub keeps compute's history for the UI, not Grafana.** The UI shows what woke compute, when it sleeps, wake times and today's events. Reading them from Loki would need a Loki read token on hub and a query per page. hub already sends every wake and sees every route request, and a 15s probe of a stack's upstream catches suspends from anywhere; it keeps 48h of events in its state file and serves them at `GET /status`. Cost: "awake" means that stack answers, and history before the probe started is unknown.
- **hub saves its switches and auto-wake flag to a file.** Updates restart it routinely; without the file, a restart after an auto-wake would leave compute up for good, and the UI's switches would silently turn back on.
- **Stack secrets are in git, encrypted with sops + age.** One copy, with history and an off-machine backup, and a secret change deploys on push like any other. Two age keys: the dev machine's and compute's, which never leaves it. GitHub Actions secrets don't work here: only a workflow can read them, and no workflow can reach a sleeping compute. The hub program's and the compute program's own secrets stay plain dev-machine env vars, shipped by a Deploy: one operator, and they change rarely.
- **Jobs from Cloudflare apps run on compute through homelab-jobs, a Worker homelab owns.** Apps enqueue Jobs in a SQLite Durable Object; runners on compute claim them over HTTPS and heartbeats a 2-minute lease; hub keeps one outbound WebSocket to it and treats a Stack's pending Jobs (queued and running) like requests to a Wake route. Every connection starts from hub or compute, so nothing at home is reachable from Cloudflare. Cloudflare Queues was the alternative: less code, but a wake up to ~30s late from polling its metrics, an "approximate" backlog, and no clear answer on whether leased messages count. A WebSocket over polling because a 1–2s poll is 43k–86k requests a day; while the socket is down hub polls `GET /pending` before each reconnect, at most a minute apart. Costs: ~300 lines of our own lease, retry and dead-Job code, and a socket held open from hub.
- **Runner stacks: Stacks run Jobs through runner and a stdin/stdout worker process, not an SDK.** A worker in any language reads one JSON line per Job and writes one back; leases, heartbeats, backoff and retries live once, in runner. A sidecar calling the Stack over HTTP was rejected because it makes a one-function worker run a web server. runner ships as a release asset (`runner-linux-amd64`), added to a Stack's image with `ADD`.
- **hub is an always-on TV box, not the Pi Zero.** hub moved to an H96 Max (Armbian on eMMC, Ethernet) on the same LAN as compute, so the Wake-on-LAN broadcast still lands. It is wired and faster than the Pi's Wi-Fi, which removes the TLS and event-shipping delays described above, and it is the one always-on box, so it also hosts apps that must stay up (see below). Same tsnet nodes (state copied over), an arm64 build, and compute's stack firewall allows its LAN IP.
- **Apps' config lives in deploys, including hub's; the diagram shows hub's apps.** Home Assistant and the coding agent are apps that happen to run on hub, so their config is Stacks in [deploys](https://github.com/nikbogman/deploys)' `hub/` folder. Until 2026-12-18 they appeared in neither this repo's diagram nor its docs by name; now the diagram shows them, because a picture of hub with no apps hid half of what it does, and the agent's outbound link to Anthropic is the one connection from home that doesn't start at the hub program. The agent is also the one app homelab knows by name: hub reads its container, cgroup and log ([`internal/hubdocker`](internal/hubdocker/agent.go), which also reads every Compose project on hub) for the UI's Agent page and can stop and start it, since a sandboxed coding agent is something to see and switch off at a glance. Cost: the container names `agent-agent-1` and `agent-firewall-1`, and the wording of `claude remote-control`'s log, are coupled to deploys and to Claude Code. `task hub` converges only what homelab itself needs from the box: hostname, packages, Docker, zram, tailscaled. An app's own state (Home Assistant's `/opt/ha`) is data, not config: it's backed up, not managed.
- **Both machines run Stacks the same way: Docker Compose, deployed by push.** deploys has a folder per machine (`compute/`, `hub/`), and each machine's program runs the same stack sync ([`internal/stacks`](internal/stacks/stacks.go)) on its own folder, in its own clone. hub is always on, so its Stacks deploy within minutes of a push; compute's whenever it's awake. Secrets are encrypted per machine (`.sops.yaml` has a rule per folder), so neither machine can read the other's. Only compute's Stacks feed the routes file and the firewall. This replaced Podman quadlets on hub, applied by hand with an `apply.sh`: one way to run apps on both machines beats saving Docker's ~80 MB on a 1.8 GB box. Cost: Docker's daemons on hub.
- **Names say what each thing does (renamed 2026-12-09).** hive is homelab, comb is compute (it does the work), scout is hub (the always-on centre of the LAN), and the hub program's tsnet node is homelab, which wakes compute. The beehive metaphor no longer fit a TV box that does more than scout did; the Cloudflare Worker is homelab-jobs and its package `@homelab/jobs`. homelab stays as the node name although it once named a separate service. Services keep theirs (hub, compute), and bee became runner the same day (no bee theme left to fit), and the `HIVE_JOBS_*` env vars, the Worker's `GATEWAY_TOKEN` secret and its `/gateway` path keep their spelling: renaming them means changing secrets on hub, in the Worker and in every runner Stack's sops file at once, for no change in behaviour. Names only code sees did change (2026-12-19): the Worker's entrypoint class is `HomelabJobs` (a default export's class name binds nothing) and `@homelab/jobs` 0.6.0 exports `JobsBinding`.

## Security

- **A public hub route with `wake` is a public wake trigger:** anyone who finds the Funnel URL can wake compute, which then stays up for `idle_minutes`. Flag `wake` only on routes that need it, and make the rest tailnet-only.
- hub and compute refuse to start unless bound to loopback or a tailnet address.
- **Gated stacks are reachable on the LAN only from hub.** They publish plain HTTP on compute's LAN IP, so [`stack-firewall`](deployments/compute/stack-firewall.service) (`task firewall`) drops connections to their ports from any other source. The rule is in Docker's `DOCKER-USER` chain, because published ports bypass ufw and `INPUT`, and matches the pre-DNAT port with conntrack, Docker's documented pattern. The unit is `PartOf=docker.service`, so the rule is re-added whenever Docker restarts. compute itself can still reach them (its traffic doesn't go through `FORWARD`). compute keeps `PORTS` current from the synced stacks through a drop-in; `task firewall` sets the same from a dev machine.
- `/wake` also accepts a loopback caller with no identity (see Identity header in [`CONTEXT.md`](CONTEXT.md)).

## Known limitations

- Wake and Suspend from the UI work only on a tailnet device. Browsers that restrict public pages calling private addresses (Chrome's local network access) may prompt or block, since `*.ts.net` resolves to 100.x addresses.
- Wake is manual, except on routes flagged `wake` and while a Stack with an `x-jobs` block has Jobs pending. Any other request to a sleeping compute just fails.
- hub sends one WoL packet per wake. If it's lost, requests wait out the 90s timeout and get a 503.
- A cold wake is mostly hardware: ~2.7s firmware resume, ~2.2s for the gigabit link to train, ~0.5s until the stack answers (measured with the old Pi Zero hub, which added ~1.1s of TLS per new connection). None of it is software on compute.
- The hub program's idle timer sees only its routes' traffic: Immich's background jobs, or a stack used directly on the tailnet, don't keep compute awake, and suspend stalls them (see No workload drain).
- The hub program's upstreams must be reachable from hub over the LAN: a port on compute's LAN IP.
- If hub and compute end up on different broadcast domains, WoL silently stops working.
- compute can log compute becoming reachable, never unreachable: it's asleep whenever that happens.
- The bind-address check runs at startup only; `task` doesn't verify it.
- Single operator, one compute, no concurrent deploys.
- Polls use Go's monotonic clock, which stops in suspend: the first sync and update check after a wake can be up to `UPDATE_MINUTES` late.
- A push lands only when compute next wakes. A stack sync can be frozen mid-pull by an auto-suspend; it resumes on wake.
- hub can't see a broken release until it fails to start. A `/wake` that's broken but running stays deployed.
- Losing the dev machine's age key together with compute's disk loses every stack secret.
