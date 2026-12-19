# homelab

Domain glossary for this monorepo: the services and UI that let the user wake, monitor, and suspend compute from anywhere; the Stacks they wake compute for; and the root [`Taskfile.yml`](Taskfile.yml) that converges every device.

## Language

### Machines and their programs

Machines go by their homelab names everywhere: docs, config, env vars, hostnames. Each runs one Go program named after it, so "hub" is the box or its program, and the context says which; write "the hub program" where it matters.

**hub**:
Always-on device (an H96 Max TV box, Armbian, Ethernet). Runs the **hub program** and hub's own Stacks (Docker, from `deploys/hub/`). Runs its own tailscaled (the `hub` node, for its Stacks' `tailscale serve`); the hub program's tsnet nodes are separate devices. On the LAN because the magic packet is a broadcast. In the workload path only for the hub program's routes; other Stacks skip it. Called scout until 2026-12-09, and raspberry (a Pi Zero) until 2026-11-27.
_Avoid_: scout, raspberry, Pi

**hub program**:
The Go program on hub ([`cmd/hub`](cmd/hub/README.md)). Serves the UI; sends Wake on `POST /wake`; fronts compute's Stacks in its routes file (reverse-proxies each route at its own tsnet hostname or under a path, wakes compute on request for routes flagged `wake`, holding the request until compute is Reachable); suspends compute again once each route has been idle for its `idle_minutes`, if it did the waking; watches homelab-jobs; and syncs hub's Stacks. Called gateway until v0.9.0 (2026-12-09); before 2026-10-23 it was two services, waker (`/wake`) and gate (the routes).
_Avoid_: gateway, gate, proxy, reverse proxy, wake service

**homelab node**:
The hub program's own tsnet node, `homelab.<tailnet>.ts.net`: the UI, `/wake`, `/suspend`, `/settings`, `/status` and path routes; it also carries the hub program's calls to the compute program. Called waker until v0.9.0.
_Avoid_: waker

**compute**:
The machine that sleeps and wakes, and runs compute's Stacks. Called comb until 2026-12-09, and blackberry until 2026-11-27.
_Avoid_: comb, blackberry, server

**compute program**:
The Go program on compute ([`cmd/compute`](cmd/compute/README.md)): Suspend, a health check that also reports compute's hardware and disk, the routes file, and compute's Stack sync. Carries no workload traffic and never reads Docker's state: the repo alone decides what runs. Fronted by compute's own `tailscale serve`; called only by the hub program. Called hostd until v0.9.0.
_Avoid_: hostd

### In the hub program's code

Names for the hub program's modules, so code and talk about it agree.

**Power**:
compute's power state as the hub program drives and sees it: Wake, Reachable, Suspend (by the UI, or once idle after an auto-wake), compute's history and the auto-wake and auto-suspend switches, saved across restarts. One module, `Power` in [`internal/hub`](internal/hub/power.go).
_Avoid_: router (that only proxies routes)

**Site**:
Everything the homelab node serves: the UI, `/wake`, `/suspend`, `/settings`, `/status`, `/agent/*` and path routes ([`internal/hub/site.go`](internal/hub/site.go)). Its own paths are listed in `routes.Reserved`, which no path route may take.
_Avoid_: homelab (no code object is named after the project)

**Project**:
One Compose project running on hub as Docker reports it ([`internal/hubdocker`](internal/hubdocker/projects.go)): up or not, and its memory. A Stack is what deploys says should run; a Project is what runs. `GET /status` calls them `hub_stacks`.
_Avoid_: hub stack, for what Docker reports

### System

**homelab**:
Everything in this repo, taken together, and the UI's name: both machines, their programs, the UI, the Stacks and the Taskfile that deploys to both machines. Called hive until 2026-12-09, metal until 2026-11-27, and cloudberry before 2026-11-11.
_Avoid_: hive, metal, cloudberry

**UI**:
The control page, branded **homelab**, served by the hub program (`https://homelab.<tailnet>.ts.net/`): shows compute's state, from the same data as the hub program's `GET /status`, with Wake and Suspend. The only user-facing surface. Works only from a tailnet device. It was static files on Cloudflare Pages until v0.8.0, and before 2026-10-23 was served by edge, a relay on Railway, now removed.

**Reachable**:
Whether compute currently answers: the hub program probes a Stack's upstream every 15 s. The UI shows Wake or Suspend from it.

**Wake**:
Sending a WoL magic packet to bring compute out of suspend. Always sent by hub: on the UI's Wake button, on a request to a route flagged `wake`, or while a Stack with an `x-jobs` block has Jobs pending. Nothing else wakes compute.

**Suspend**:
Putting compute into suspend-to-RAM — the only sleep state supported. Full shutdown (ACPI S5) is out of scope: WoL after full power-off is unreliable across BIOS/NIC configs. Always done by the compute program, asked by the hub program: for the UI's Suspend button, or after its idle timeout (only when it auto-woke compute).
_Avoid_: shutdown, sleep, power off

**Identity header**:
`Tailscale-User-Login`, injected by `tailscale serve` in front of the compute program, and by the hub program itself (a `WhoIs` lookup in its tsnet nodes). The entire auth mechanism — tailnet membership is the authorization boundary, no separate allow-list. The UI's calls carry the login of the user on the browser's device. Exception: the hub program's `/wake` and `/suspend` also accept a `127.0.0.1` caller in its place, for a shell or a Stack on hub itself. Auto-wake doesn't use it: it sends WoL in-process.
_Avoid_: auth token, login header

### Provisioning

**Deploy**:
A `task` run (repo root `Taskfile.yml`) that converges hub and compute over ssh. Manual only — never automatic or scheduled. Sets devices up and ships what doesn't update itself (units, environment, secrets); Stacks, routes and the hub and compute binaries update by pull.
_Avoid_: playbook run, apply

### Workloads

**Stack**:
A user-facing workload at `<machine>/<name>/` in the [deploys](https://github.com/nikbogman/deploys) repo, run as plain Docker Compose on that machine and deployed by its program's stack sync on a push to `main`, outside this repo's Deploy. Its secrets are in `secrets.env` beside it, sops-encrypted for that machine. Only compute's Stacks can have an `x-route` or `x-jobs` block; the hub program knows only those. See its [README](https://github.com/nikbogman/deploys/blob/main/README.md).
_Avoid_: service (say program for hub/compute; Platform and homelab-service are old names for the set), workload (fine informally, but "stack" is the file/directory unit)

**Job**:
One unit of background work an app asks a Stack to do: a `type`, a JSON payload, and later a result or an error. Held by homelab-jobs as queued, running, done or dead (after 5 failed attempts). Queued and running Jobs are its Stack's pending count, which keeps compute awake.
_Avoid_: task (that's `task`, the Deploy), message, runner stack (it runs Jobs; it isn't one)

**homelab-jobs**:
The Cloudflare Worker and Durable Object at [`deployments/homelab-jobs`](deployments/homelab-jobs/) that holds the Jobs. Apps enqueue with [`@homelab/jobs`](packages/jobs/); runners claim; hub keeps a WebSocket to it for the pending counts. It never calls out: every connection starts from the caller. Called hive-jobs until 2026-12-09.
_Avoid_: hive-jobs, queue (fine informally), jobs service

**runner stack**:
A Stack that runs Jobs: its container's entrypoint is **runner** ([`cmd/runner`](cmd/runner/main.go), Go package [`internal/worker`](internal/worker/worker.go)), which claims Jobs from homelab-jobs, heartbeats their leases, and passes each to the Stack's own long-running **worker process** as one JSON line on stdin, reading one JSON line back from stdout. In code the package is `worker`; in docs, say runner stack for the whole and runner for the binary. Called bee worker (and the binary bee) until 2026-12-09.
_Avoid_: bee, bee worker, consumer, sidecar
