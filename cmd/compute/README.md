# The compute program

The Go program on compute (called hostd until v0.9.0). Exposes a health check
and the Suspend action, and deploys compute's Stacks: it keeps compute in step
with the `compute/` folder of the [deploys](https://github.com/nikbogman/deploys)
repo. Fronted by compute's own `tailscale serve`; called only by the hub program: auto-suspend and the
[UI](../../ui/README.md)'s Suspend, `/health` for compute's hardware, and
`/routes`.

Vocabulary (compute, Reachable, Suspend) is in [`CONTEXT.md`](../../CONTEXT.md).

Code: [`internal/compute/`](../../internal/compute),
entrypoint [`cmd/compute/`](.).

## Routes

| Route | Behavior |
|---|---|
| `GET /health` | Requires the identity header. Returns `{"reachable": true}` plus compute's `model`, `cpu`, `os`, `mem_total` and the usage of the disk at `COMPUTE_DISK` (default `/`; the Taskfile sets the HDD), for the UI's System page. Logs `reachability_changed` the first time; it can never observe going unreachable, since the process is asleep whenever that's true. |
| `GET /routes` | Requires the identity header. The hub program's routes file, built from the synced stacks' `x-route` blocks; see [the hub program's routes file](../hub/README.md#routes-file). 404 without `STACKS_DIR`. |
| `POST /suspend` | Requires the identity header. Runs `systemctl suspend` (see [`suspend.go`](../../internal/compute/suspend.go)), logs `suspend_requested`/`_succeeded`/`_failed`, returns `{"suspend": ...}`. |

The suspend command isn't configurable via env var, so misconfiguration can't
reintroduce a full shutdown.

### Suspend never waits for in-flight work

Userspace freezes mid-request: no FIN, no 503, just silence. Clients stall
until their own timeout; on resume the handler finishes the work and answers a
socket nobody is reading. A non-idempotent request can therefore run twice if
the client retries after the next Wake. Not fixed yet. Two systemd-side fixes,
neither of which makes the compute program learn about Docker (inhibitors are
held per command, so they suit one-shot jobs, not always-up containers):

- **Seconds of grace**: run the job under `systemd-inhibit --mode=delay
  --what=sleep`, and raise `InhibitDelayMaxSec` (default 5s) in `logind.conf`.
  Suspend waits for the job, then proceeds anyway once the cap expires.
- **Refuse while busy**: run the job under `systemd-inhibit --what=sleep`
  (block mode) and add `--check-inhibitors=yes` to `DefaultSuspendCommand`;
  `systemctl suspend` defaults to `auto`, which honors block inhibitors only
  when invoked from a TTY. The UI already shows the resulting 500 as a failed
  Suspend. Pair it with `CombinedOutput()` in `suspend.go` so the log can tell
  busy from broken.

## Stack sync

Every `$UPDATE_MINUTES` while awake, the program runs `git fetch` in its clone
of deploys and looks only at its own folder (`$STACKS_DIR`, `compute/`; the
hub program does the same on `hub/`). If `main` moved past the `deployed`
branch, the last applied commit, it:

1. `git reset --hard origin/main`. The repo is the source of truth; hand edits
   in the clone are discarded.
2. Decrypts each `<stack>/secrets.env` to `<stack>/.env` (mode 600) with sops,
   using `SOPS_AGE_KEY_FILE`.
3. For each top-level folder the diff touched that has (or had) a
   `compose.yml`, in name order: `docker compose up -d --remove-orphans`, or
   `docker compose -p <folder> down` if it's gone (and its `.env` is deleted).
   A stack whose secrets didn't decrypt is skipped, never started.
4. Moves `deployed` to the new commit, even if a stack failed: it's retried on
   the next push, not every poll.
5. Writes the routed stacks' ports to stack-firewall's drop-in
   (`$FIREWALL_DROPIN`) and restarts it, if they changed.

With no `deployed` branch (a fresh clone), the first sync only records `main`
as deployed (`stacks_adopted`): starting compute never restarts a running stack
or starts one left down. Events: `stack_deployed`, `stack_removed`,
`stack_skipped`, `stack_failed`, `firewall_updated`, and `stacks_sync_failed`
(once per distinct error, e.g. GitHub unreachable).

compute decides from the repo alone and never reads Docker's state. The clone,
the deploy key and the age key come from `task stacks`; see
[`DEPLOY.md`](../../DEPLOY.md).

## Updates

After each sync, compute checks for a new release and swaps itself to it like
hub does: release builds only, `.prev` kept, three failed starts in a
minute roll back to it. See [the hub program's updates](../hub/README.md#updates).

## Environment

Read by [`internal/compute/config.go`](../../internal/compute/config.go), the source
of truth for names and defaults. Set in the repo root `.env` on the dev
machine; `task compute-program` passes them to the unit. Bold variables are required.

| Variable | Purpose |
|---|---|
| **`GRAFANA_CLOUD_LOKI_URL`** | Grafana Cloud's Loki push endpoint. |
| **`GRAFANA_CLOUD_LOKI_USER`** | Loki basic-auth username (numeric instance ID). |
| **`GRAFANA_CLOUD_LOKI_API_KEY`** | Grafana Cloud Access Policy token, scoped to `logs:write`. |
| `COMPUTE_PORT` | Listen port (default `5000`). The deploy pins it, since `tailscale serve` must point at it. |
| `STACKS_DIR` | compute's folder in the deploys clone (the deploy sets `/srv/deploys/compute`). Unset turns the sync and `GET /routes` off. |
| `SOPS_AGE_KEY_FILE` | Read by sops: compute's age key (the deploy sets `/etc/compute/age.key`). |
| `FIREWALL_DROPIN` | stack-firewall's `PORTS` override (default `/etc/systemd/system/stack-firewall.service.d/ports.conf`). |
| `UPDATE_MINUTES` | How often to sync and check for a release (default `2`). The clock stops in suspend, so the first check after a wake can be up to one interval late. |
| `RELEASE_URL` | Where releases come from (default `https://github.com/nikbogman/homelab`). Empty turns binary updates off. |
| `COMPUTE_BIND` | Bind address (default `127.0.0.1`). Must be loopback or tailnet. The deploy never sets it. |

## Deployment

`task compute-program` builds for compute's architecture (read over ssh), ships the
binary, a systemd unit and its rollback unit, and runs `tailscale serve` for
`$COMPUTE_PORT`. It's
a systemd unit rather than a container so it stays controllable while Docker
itself redeploys. See [`DEPLOY.md`](../../DEPLOY.md).
