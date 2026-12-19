# The hub program

The Go program on hub, the always-on TV box (called gateway until v0.9.0). It
serves the UI, sends Wake-on-LAN to compute, and deploys hub's own Stacks.
It wakes compute in two cases:

- **The UI.** It serves it on its own node, `https://homelab.<tailnet>.ts.net/` ([`ui/`](../../ui/README.md)), and handles its Wake, Suspend and switches.
- **A request to a stack route flagged `wake`** in the [routes file](#routes-file).
  hub holds the request until the route's upstream accepts a TCP connection
  on the LAN, then reverse-proxies it. Once every route has been quiet for its
  `idle_minutes` it calls compute `/suspend`, but only if it auto-woke compute.

hub also probes compute every 15s, dialing the first route's upstream
(every 250ms while a wake it sent is pending), so it knows when compute
woke or went to sleep whoever caused it, and how long a wake took. That's
`GET /status`.

Both are switchable at runtime from the UI (`/settings`). The switches,
whether hub did the last wake, and the status history are saved to
`$HUB_STATE_FILE`, so the
restarts that updates cause keep them.

It lives on hub because the magic packet is a LAN broadcast, which needs
hub and compute on one L2 broadcast domain. Rationale:
[DESIGN.md](../../DESIGN.md#design-decisions). Vocabulary is in
[`CONTEXT.md`](../../CONTEXT.md).

It also runs the same stack sync as the compute program
([`internal/stacks`](../../internal/stacks/stacks.go)) on hub's folder of the
deploys repo (`$STACKS_DIR`, `/srv/deploys/hub`), every `UPDATE_MINUTES`:
hub is always on, so a push to a hub Stack deploys within minutes. See
[the compute program's stack sync](../compute/README.md#stack-sync) for the rules.

Code: [`internal/hub/`](../../internal/hub), entrypoint [`cmd/hub/`](.).
[`power.go`](../../internal/hub/power.go) is compute's power state (Wake,
Suspend, the switches, the idle timer), with what hub sees of compute
(Reachable, its history, Snapshot) in [`history.go`](../../internal/hub/history.go),
the state file in [`state.go`](../../internal/hub/state.go) and its HTTP
handlers in [`handlers.go`](../../internal/hub/handlers.go);
[`site.go`](../../internal/hub/site.go) is what the homelab node serves (the UI, the
endpoints below and path routes); [`router.go`](../../internal/hub/router.go)
proxies the routes; [`jobs.go`](../../internal/hub/jobs.go) watches
homelab-jobs. `GET /status` is [`internal/status`](../../internal/status/status.go),
which the UI reads in-process.

## Routes

| Route | Behavior |
|---|---|
| `POST /wake` on `$HUB_PORT` (published on 443) | Requires the identity header or a `127.0.0.1` caller. Sends WoL to `COMPUTE_MAC_ADDRESS`, logs `wake_requested`/`_succeeded`/`_failed`, returns `{"wake": ...}`. |
| `POST /settings` on `$HUB_PORT` (published on 443) | Requires the identity header. Sets, from form fields `wake`/`suspend` (`true`/`false`), the auto-wake and auto-suspend switches (either may be left out); returns `{"wake": ..., "suspend": ...}`. Logs `settings_changed`. Off auto-wake makes `wake` routes 502 while asleep; off auto-suspend keeps a pending auto-wake for when it's back on. |
| `POST /suspend` | Requires the identity header or a `127.0.0.1` caller. The UI's Suspend: calls the compute program's `/suspend` as the hub program's node (so compute sees hub, not the user) and logs `suspend_requested`/`_succeeded`/`_failed` with the caller's login; the `suspended` event gets `reason` `button` and `by`. Returns `{"suspend": ...}`, 502 if compute failed. |
| `POST /agent/stop`, `/agent/start` | Requires the identity header. `docker stop`/`start` of the coding agent's container (deploys' `hub/agent`, [`internal/hubdocker`](../../internal/hubdocker/agent.go)); 204, or 502 with Docker's error. Start is refused (409) unless the agent's firewall sidecar is healthy, since `docker start` skips Compose's wait for it. Logs `agent_stop`/`agent_start` with the caller's login. |
| `GET /`, `/apps`, `/apps/{name}`, `/activity`, `/agent`, `/system`, `/settings`, `/static/` | Requires the identity header. The UI's pages, rendered from the same data as `/status`; with `X-Partial` just the page's `#app` contents. See [`ui/`](../../ui/README.md). |
| `GET /status` | Requires the identity header. Everything the UI shows: `awake` (null until the first probe), `since`, `woken_by` (a route name or a login; empty if hub didn't send the wake), `last_wake_seconds`, `sleeps_at` and `idle_window_seconds` (only when hub did the waking and auto-suspend is on), `wake_pending`, the switches, each route's `url` and `last_request`, every stack and its services from the routes file (`stacks`), the last 48h of `events` (`woke` with `by` and `seconds`, `suspended` with `reason` `idle` (the hub program's idle suspend) or `button` (the UI's Suspend, with `by`), and `jobs` with `stack` and `count` when a Stack's pending Jobs go down, folded together within 10 minutes), `hub` (hub's `model`, `os`, `cpu`, `mem_total`, `mem_available`, `uptime_seconds`), `program_since`, and `compute` with `compute_at`: the compute program's `/health` from when compute was last awake, refreshed at most every 10 minutes. `agent`, once read (every 15 s): the coding agent's `state` (`running`, `restarting`, `stopped`, `missing`), `started_at`, `mem_used` and `mem_limit` from its cgroup, `firewall` (its sidecar healthy), and while running `remote` (`connected`, `signed_out`, `untrusted`, `not_enabled`, `starting`, from the tail of its log) with `session_url`; and `actions`, the last 48 h (at most 100, oldest first) of what it did and what its firewall blocked: `kind` `cmd`, `edit`, `net` or `session` from the hook log in its home volume (`.claude/homelab-actions.jsonl`), and `blocked` from hub's kernel log (`journalctl -k -g 'agent-blocked: '`), with `at`, `title` and `detail`. `hub_stacks`: hub's own Compose projects from `docker ps`, each `name`, `up` (a container runs and none failed) with Docker's `status` when not, and `mem_used` from their cgroups; `program_mem`, the hub program's resident memory. |
| Each stack route, at its own hostname or under its `path` on 443 | Reverse-proxies to `upstream`, waking compute first if the route has `wake`. Logs `autowake_*` and `autosuspend_*`. |

## Routes file

Generated, not hand-written, from the top-level `x-route` block of every
`*/compose.yml` in the [deploys](https://github.com/nikbogman/deploys) repo,
through `docker compose config` ([`internal/routes`](../../internal/routes)).
A stack without `x-route` isn't routed. Two ways in, same result:

- **Automatically.** compute serves it at `GET /routes` from its clone of
  deploys. hub polls that every `$UPDATE_MINUTES`; compute only answers while
  compute is awake, which is also the only time stacks change. A different,
  valid file is written to `/etc/hub/routes.json` and hub restarts on it
  (`routes_updated`); an invalid one is ignored (`routes_rejected`).
- **`task hub-program`**, from a dev machine checkout (`$STACKS_DIR`, default
  `../deploys`), via [`cmd/routes`](../routes/main.go).
  `go run ./cmd/routes ../deploys` prints it without deploying.

A path route removed from the file is gone on the next start.

| Field | Meaning |
|---|---|
| `idle_minutes` | Quiet time before hub suspends compute. Top level: the default, 30 (`cmd/routes -idle-minutes`). Per route: an override, shorter for SSD-only stacks, so the HDD only stays spun up for stacks that use it (immich). A route's use keeps compute up for at least its own time. |
| `name` | The Compose project's `name`. Label for logs, and the route's own tailnet hostname: `https://<name>.<tailnet>.ts.net` on 443, from an in-process tsnet node. A lowercase DNS label, unique. |
| `service` | `x-route` only. The service whose first published port is the upstream; optional when the stack has one service. |
| `path` | Optional. Serves the route at `https://homelab.<tailnet>.ts.net<path>/`, on the hub program's own node, instead of at its own hostname. Looks like `/name`, and can't start with a path the hub program serves itself (`routes.Reserved`: `/wake`, `/suspend`, `/settings`, `/status`, `/agent`, `/static`, `/apps`, `/activity`, `/system`); hub checks its own endpoints against that list, and an invalid file is rejected before it's written. hub strips the prefix, so the stack sees `/`. Only for stacks that work behind a prefix (APIs, not web UIs). Can't be `public`. |
| `upstream` | Not set by hand: `http://<host_ip>:<published>` of `service`'s first port. That port must be bound to compute's LAN IP, never `0.0.0.0`. |
| `public` | `true` publishes the route's hostname on Funnel, with no identity check. `false` accepts tailnet callers only; the route's tsnet node looks the caller up and sets the identity header. |
| `wake` | `true` sends WoL and holds the request while compute is asleep. `false` returns 502 while it's asleep. |
| `stacks` | Top level, not set by hand: every stack in the repo, routed or not, with its services' `name` and `image`. Only for the UI's Apps page. |

## Environment

Read by [`internal/hub/config.go`](../../internal/hub/config.go), the
source of truth for names and defaults. Set in the repo root `.env` on the dev
machine; `task hub-program` passes them to the unit. Bold variables are required.

| Variable | Purpose |
|---|---|
| **`COMPUTE_MAC_ADDRESS`** | MAC address the magic packet targets. Validated at startup. |
| **`COMPUTE_URL`** | The compute program's tailnet URL, as hub reaches it. |
| **`GRAFANA_CLOUD_LOKI_URL`** | Grafana Cloud's Loki push endpoint. |
| **`GRAFANA_CLOUD_LOKI_USER`** | Loki basic-auth username (numeric instance ID). |
| **`GRAFANA_CLOUD_LOKI_API_KEY`** | Grafana Cloud Access Policy token, scoped to `logs:write`. |
| `HUB_HOSTNAME` | The hub program's own tsnet node (default `homelab`): `https://<name>.<tailnet>.ts.net` serves the UI, `/wake`, `/suspend`, `/settings` and path routes, and carries the hub program's calls to compute. No route may use the name. |
| `HUB_PORT` | Loopback listen port (default `5000`), for `/wake` and `/suspend` from hub itself (a shell, or a Stack's backup job). |
| `STACKS_DIR` | hub's folder in the deploys clone (the deploy sets `/srv/deploys/hub`). Unset turns hub's stack sync off. |
| `SOPS_AGE_KEY_FILE` | hub's age key, for its Stacks' `secrets.env` (the deploy sets `/etc/hub/age.key`). |
| `HUB_BIND` | Bind address of the plain-HTTP listener on `HUB_PORT` (default `127.0.0.1`). Must be loopback or tailnet. The deploy never sets it. |
| `HUB_ROUTES` | Routes file path (default `/etc/hub/routes.json`). The deploy never sets it. |
| `HUB_TSNET_DIR` | Where each hostname route keeps its tsnet node state (default `/var/lib/hub/tsnet`). Losing it makes every route re-join as a new device. |
| `HUB_STATE_FILE` | Saved switches, auto-wake flag and 48h of compute's history for the UI (default `/var/lib/hub/state.json`). The deploy never sets it. |
| `UPDATE_MINUTES` | How often to poll the compute program's routes and GitHub's latest release (default `2`). |
| `RELEASE_URL` | Where releases come from (default `https://github.com/nikbogman/homelab`). Empty turns binary updates off. |
| `TS_AUTHKEY` | Read by tsnet when a route's node first joins the tailnet; `task hub-program` passes `TAILSCALE_AUTH_KEY`. Use a reusable key, since each route is its own node. Not needed after the first start. |

## Updates

Every `$UPDATE_MINUTES`, besides the routes file above, hub checks the
latest [release](https://github.com/nikbogman/homelab/releases) (the
`/releases/latest` redirect, not the rate-limited API). A newer one is
downloaded, checked against `SHA256SUMS`, and swapped in by rename, keeping
the old binary as `hub.prev` (`binary_updated`). Either kind of update
waits up to a minute for held requests and running wakes, then exits;
systemd (`Restart=always`) starts the new one. Failures log `update_failed`,
once per distinct error.

Only release builds update themselves: their version is a `vX.Y.Z` tag. A
binary built from anything else (`task hub-program` on an untagged or dirty
checkout) stays as deployed, which is how to pin one. If a new binary fails
three starts in a minute, `hub-rollback.service` moves it to `hub.bad`
and puts `hub.prev` back; that release isn't installed again.

## Deployment

`task hub-program` ships the routes file, cross-compiles for hub's architecture, and
ships the binary, a systemd unit and its rollback unit (the device never runs a
Go toolchain). It doesn't use hub's tailscaled: at startup hub brings up its
own tsnet node (`$HUB_HOSTNAME`) and one per hostname route, all under
`$HUB_TSNET_DIR`. Funnel must be enabled in the tailnet policy for public
routes. See
[`DEPLOY.md`](../../DEPLOY.md).
