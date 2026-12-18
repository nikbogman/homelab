# Deploy

[Task](https://taskfile.dev/) over plain `ssh`, defined in the repo root
[`Taskfile.yml`](Taskfile.yml). One run converges hub and compute:
Docker installed on both, the stack sync set up, and the hub and compute
programs deployed as systemd services served on the tailnet. The UI is part
of the hub program: it ships with its releases.

A Deploy is for setting a device up, and for what doesn't update itself:
unit files, environment and secrets. After that:

- **Stacks** deploy on a push to [deploys](https://github.com/nikbogman/deploys)'
  `main`: each machine's program pulls its own folder
  ([stack sync](cmd/compute/README.md#stack-sync)), and the hub program picks
  up route changes from the compute program.
- **The hub and compute programs** update themselves to the latest
  [release](https://github.com/nikbogman/homelab/releases), if they're a
  release build ([updates](cmd/hub/README.md#updates)).

Per-service deploy details:
[hub](cmd/hub/README.md),
[compute](cmd/compute/README.md),
[ui](ui/README.md). Vocabulary is in
[`CONTEXT.md`](CONTEXT.md).

## Setup

Needs `task` (`go install github.com/go-task/task/v3/cmd/task@latest`), a Go
toolchain, and ssh access to both devices.

Copy `.env.example` to `.env` (gitignored) and fill it in. Task loads it via
`dotenv`, into its own process only.

## Configuration

| Variable | Default | Purpose |
|---|---|---|
| `HUB_HOST`, `HUB_SSH_USER` | `hub`, `root` | hub's ssh target |
| `COMPUTE_HOST`, `COMPUTE_SSH_USER` | `compute`, `admin` | compute's ssh target |
| `HUB_SUDO_PASSWORD`, `COMPUTE_SUDO_PASSWORD` | — | Fed to `sudo -S`; only needed where sudo asks for one (e.g. sudo-rs on compute) |
| `TAILSCALE_AUTH_KEY` | — | Only needed for a device's first join |

`HUB_HOST`/`COMPUTE_HOST` are ssh targets — on a fresh device that hasn't
joined the tailnet, use a LAN address. Any `~/.ssh/config` alias works too,
including one with a non-default port.

Service-specific variables are documented in
[hub](cmd/hub/README.md#environment) and
[compute](cmd/compute/README.md#environment).

## Running a Deploy

```sh
task                  # Docker + HDD spindown + power + network + stacks + firewall + both programs
task stacks           # sops/age/keys/deploys clone on both machines; encrypt stack secrets (see below)
task hub              # hub's base system: hostname, timezone, packages, Docker, zram, tailscaled (not part of `task`)
task hub-program      # just the hub program (routes generated from STACKS_DIR/compute)
task firewall       # just the gated-stack firewall, on compute
task network        # just compute's netplan config; auto-rolls back after 2 min if compute drops off
task hdd            # just hd-idle (HDD spindown), on compute
task power          # just compute's deep-sleep-only and power-button settings
task compute-program  # just the compute program
task docker         # just Docker on compute
task tailscale      # install + join the tailnet, compute only (not part of `task`)
task --dry          # print the commands without running them
task --list
```

Every run re-ships and restarts each service it targets: there is no change
detection.

### hub's base system (`task hub`)

Idempotent; prints `changed` or `ok` per step ([`deployments/hub`](deployments/hub/README.md)).
It sets the hostname and `/etc/hosts`, timezone, installs zram-tools, rsync,
curl, git, Docker and Tailscale, removes Podman, and configures zram. It stops
with a message if hub's Tailscale isn't logged in: run
`tailscale up --auth-key=<key>` on hub once. It never touches the hub program
or hub's stacks, so run `task stacks` and `task hub-program` separately, the
latter from a clean release tag (anything else pins the binary; see
Releases).

hub's stacks (Home Assistant, the coding agent) are in deploys' `hub/` folder and deploy on a
push, like compute's.

### Rebuilding hub after a reflash

1. Flash Armbian as in the tvbox repo's `reflash.md`, reserve 192.168.0.17 in the router, and put your ssh key in root's `authorized_keys`.
2. On hub, once: `tailscale up --auth-key=<key>` (install Tailscale first if `task hub` hasn't: it does that, then stops at the login).
3. `task hub`, then `tailscale up` if it stopped, then `task hub` again.
4. `task stacks`, then check out the latest release tag and `task hub-program`. The hub program's tsnet state in `/var/lib/hub/tsnet` is gone, so `homelab` and each hostname route rejoin as new devices; remove the stale ones from the tailnet.
5. Stacks: the hub program adopts deploys' current `main` without starting anything, so bring each hub stack up once (`./up.sh hub/<stack>` in deploys, with the `hub` Docker context), then follow its README (Home Assistant: `tailscale serve`, and the backup key on compute).
6. Restore Home Assistant from its latest backup on compute's HDD (`/mnt/hdd/backups/ha`); see deploys' README.

### Stack sync setup (`task stacks`)

Idempotent; rerun it after replacing either machine's age key.

- On each machine ([`deployments/stacks-setup.sh`](deployments/stacks-setup.sh)):
  installs git, age and a pinned sops; generates `/etc/<machine>/age.key` and a
  deploy key, `/etc/<machine>/deploy_key`, if missing (neither private key ever
  leaves it); clones deploys to `/srv/deploys`. The program syncs
  `/srv/deploys/<machine>`.
- Registers both deploy keys on deploys, read-only (titles `hostd@comb`, kept
  from before the rename, and `hub-deploys`), if `gh` is installed and logged
  in. Otherwise it prints each key and where to add it; then rerun.
- On this machine: installs sops and age with `go install`, generates
  `~/.config/sops/age/keys.txt` if missing, and writes deploys' `.sops.yaml`:
  `compute/*/secrets.env` for the dev keys and compute's, `hub/*/secrets.env`
  for the dev keys and hub's. Encrypts any stack's `.env` that has no
  `secrets.env` yet, and re-encrypts every `secrets.env` for the current keys.
  Commit and push what it changed in deploys.

Back this machine's age key up in a password manager: with it and both
machines gone, the stack secrets are unreadable.

### Releases

Tag `vX.Y.Z` on `main` and push the tag. [CI](.github/workflows/ci.yml)
vets, tests and builds `hub-linux-arm64`, `hub-linux-arm`, `compute-linux-amd64`, `runner-linux-amd64` and
`SHA256SUMS` into a GitHub release; both devices pick it up within
`UPDATE_MINUTES`. A `task hub-program`/`task compute-program` from a clean checkout of that
tag deploys a binary that updates itself from then on; from anything else, a
binary that stays as deployed. A restart is a second of downtime, which nothing here cares
about. Nothing runs a Deploy automatically.

### Renaming a program

A Deploy only knows the current binary names, so the old unit keeps running
after a rename. Remove the old one first — it still holds the port — then
deploy the new name:

```sh
task cleanup DEVICE=HUB OLD=old-binary-name
task hub-program
```

`cleanup` stops and disables `OLD`, deletes its unit and binary, and reloads
systemd. On compute, if the old service listened on a different port, also
drop its `tailscale serve` entry by hand.

## Testing

Run against systemd-capable throwaway containers by pointing the ssh targets at
them:

```sh
docker run -d --name hub-test --privileged --cgroupns=host \
  -v /sys/fs/cgroup:/sys/fs/cgroup:rw -p 2201:22 jrei/systemd-debian:12
# enable openssh-server, install sudo, seed authorized_keys via `docker exec`

# ~/.ssh/config: Host hub-test / HostName localhost / Port 2201 / User root
HUB_HOST=hub-test HUB_SSH_USER=root task hub-program
```

Whatever needs the tailnet (the compute program's `tailscale serve`, the hub
program's tsnet nodes) fails in a container that isn't on it; everything before
it is exercised.

Bind-address enforcement and the system's other limitations are in
[`DESIGN.md`](DESIGN.md#known-limitations).
