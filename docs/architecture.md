# Architecture

Two machines share one home network, each running a Go program named after it. The hub program decides when compute is awake, and compute does the heavy work.

![The processes and containers on each machine. A phone or laptop reaches hub, an always-on TV box. The hub program is one Go process that passes requests on to stacks on compute, wakes compute, asks it to suspend when idle, watches for jobs, serves the control page and deploys its own stacks. Compute, a server that sleeps when idle, runs the compute program and its stacks in Docker. In a job stack, one container has two processes, where runner takes jobs from homelab-jobs on Cloudflare and passes them to the worker. Both programs pull from GitHub and send events to Grafana Cloud.](diagrams/architecture.svg)

| Machine | Hardware | Runs |
|---|---|---|
| **hub** | H96 Max TV box, Armbian, Ethernet | The hub program, Home Assistant and a coding agent |
| **compute** | Ryzen 3 3250U, 8 GB RAM, Ubuntu Server, Ethernet | The compute program, Immich, Postgres, Valkey and the stacks that run Jobs |

[DESIGN.md](../DESIGN.md) gives the reasons behind each choice, and [CONTEXT.md](../CONTEXT.md) defines the terms.

## The hub program

The hub program wakes compute, passes requests to it and serves the control page. It joins the tailnet by itself, with one address for the control page and one for each app.

1. **Wake.** A request to an app sends a Wake-on-LAN packet if compute is asleep. The hub program holds the request until the app answers, for up to 90 seconds.
2. **Proxy.** It checks who is calling through Tailscale, then passes the request on.
3. **Suspend.** Each app has its own idle time. When all of them have been quiet long enough, the hub program suspends compute, but only if it did the waking.
4. **Watch.** It checks compute every 15 seconds and keeps two days of history for the control page.

![Opening an app on a phone makes the always-on hub wake the sleeping server, hold the request for about 7 seconds, pass it on, and put the server back to sleep when it is idle.](diagrams/sleep.svg)

It also deploys hub's own stacks. The [hub program's README](../cmd/hub/README.md) lists its routes, settings and environment.

## The compute program

The compute program suspends compute, reports its hardware and deploys its stacks. It runs outside Docker, so it stays in control while Docker restarts.

The [compute program's README](../cmd/compute/README.md) has the details.

## Stacks

A stack is one app, written as a plain Docker Compose project in the private `deploys` repo. The repo has a folder for each machine.

A push to its `main` branch deploys the changes. Every few minutes each program pulls the repo, decrypts the secrets and restarts the stacks that changed in its folder. compute does this only while it is awake.

![Two ways to ship. Pushing an app makes each machine pull its own folder, decrypt the secrets and restart what changed. Tagging a version builds a release that each machine installs, going back to the old version if the new one fails to start.](diagrams/deploys.svg)

- **Routes** come from an `x-route` block in the stack's Compose file, so an app's address, port and idle time are set in one place.
- **Secrets** are in the repo, encrypted with SOPS. Each machine can read only its own.

## Jobs

A Job is work that an app on Cloudflare needs done at home. Every connection starts from home, so Cloudflare never connects in.

![A cloud app queues a job on Cloudflare. Hub sees it and wakes compute, which collects the job, does the work and sends the result back for the app to read. Every connection from home starts at home.](diagrams/jobs.svg)

1. The app adds a Job to [homelab-jobs](../deployments/homelab-jobs), a Cloudflare Worker, using the [`@homelab/jobs`](../packages/jobs) package.
2. The hub program sees the Job over a WebSocket, wakes compute and keeps it awake.
3. [`runner`](../cmd/runner/main.go) claims the Job. It is the first process in the stack's container and starts the app's own code, the worker, as a second process beside it. It passes the Job to the worker as one line of JSON.
4. The worker answers with one line of JSON, and the app on Cloudflare reads the result.

`runner` handles leases and retries. A Job that fails five times is marked dead.

## The control page

The hub program renders the control page from its own state, so the page needs no build step and ships with each release. It exists only on the tailnet. The [UI's README](../ui/README.md) describes each page.

## Releases

A `vX.Y.Z` tag builds both programs and publishes them on GitHub. Each machine finds the new release, checks its checksum and swaps its own program. If the new one fails to start three times in a minute, systemd brings the old one back.

## Request paths

The control page refreshes itself, and sends Wake and Suspend to the hub program.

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

A request to an app goes through the hub program, which wakes compute if needed.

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

Every wake, suspend and change in state is also logged to Grafana Cloud.

## Outside services

| Service | Used for | Watch out for |
|---|---|---|
| **Tailscale** | Addresses, TLS and the caller's identity | Devices must belong to a user. Tagged devices carry no identity |
| **Tailscale tsnet** | The hub program's own addresses, one per app | Each address is a separate device, and needs `TS_AUTHKEY` from an untagged key on first start. Public apps need Funnel turned on in the tailnet policy |
| **Grafana Cloud Loki** | The event log | Events are not retried, so an outage loses them |
| **Cloudflare** | Holding Jobs | The hub program needs an open WebSocket to it, and polls while that is down |

## Security

- **Being on the tailnet is the only permission.** Every page and action needs the identity header that Tailscale callers get. Requests from hub itself can also use `/wake` and `/suspend`.
- **Only hub can reach compute's apps on the home network.** They use plain HTTP there, so [`stack-firewall`](../deployments/compute/stack-firewall.service) drops connections from anywhere else. Its rules are in Docker's `DOCKER-USER` chain, because published ports bypass `ufw`. They are added again whenever Docker restarts, and the compute program keeps the port list current.
- **A public app that can wake compute lets anyone wake it.** Set `wake` only where it is needed, and keep other apps on the tailnet.
- **Both programs refuse to start on an open address.** They accept only loopback or a tailnet address. This is checked at startup, not by `task`.

## Known limitations

**Waking**

- Wake-on-LAN works only while both machines are on the same broadcast domain. If that changes, it fails silently.
- The hub program sends one packet per wake. If it is lost, requests wait 90 seconds and get a 503.
- Most of a cold wake is hardware. Firmware takes about 2.7 seconds and the network link about 2.2.
- Apps without `wake` in their route fail while compute is asleep.

**Suspending**

- Only requests through the hub program and pending Jobs keep compute awake. Immich's background work does not, and stalls on suspend.
- Requests still running at suspend stall too, and can [run twice](../cmd/compute/README.md#suspend-never-waits-for-in-flight-work) if the client retries.

**Deploying**

- A push reaches compute only when it next wakes. The first check after that can be a few minutes late.
- The control page does not show whether a stack's last deploy worked, or whether a container on compute has crashed.
- A release that starts but misbehaves is not rolled back.
- Losing the dev machine's age key and compute's disk together loses the secrets of compute's stacks.

**Everything else**

- The control page's buttons work only from a device on the tailnet. Some browsers ask before opening local network addresses.
- It is built for one person and one server, and two Deploys can't run at once.
