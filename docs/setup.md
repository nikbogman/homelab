# Setup

These notes are mainly for me. [Task](https://taskfile.dev) sets up both machines over ssh, using the commands in [`Taskfile.yml`](../Taskfile.yml).

You need this once per machine. After that, apps and programs update themselves.

## Day to day

| To do this | Do this |
|---|---|
| Deploy an app | Push to `main` in the `deploys` repo |
| Change a secret | Run `sops <machine>/<stack>/secrets.env` in `deploys`, then push |
| Release both programs | Tag `vX.Y.Z` on `main` and push the tag |
| Change a machine's system files, environment or services | Run the matching `task`, listed under [Tasks](#tasks) |
| Check the code | Run `go vet ./... && go test ./...` |

## First install

You need Task, Go, ssh access to both machines and a copy of the `deploys` repo next to this one.

1. Copy the settings file and fill it in.

   ```sh
   cp .env.example .env
   ```

2. Set up hub's base system. It stops if hub isn't on Tailscale yet. Run `tailscale up --auth-key=<key>` on hub, then run it again.

   ```sh
   task hub
   ```

3. Add compute to Tailscale.

   ```sh
   task tailscale
   ```

4. Check out the latest release tag, so that both programs can update themselves later. Then set up everything else.

   ```sh
   task --dry   # shows the commands without running them
   task
   ```

5. Commit and push what `task stacks` changed in `deploys`.

6. Back up this computer's age key, `~/.config/sops/age/keys.txt`, in a password manager. Without it and both machines, the secrets can't be read.

Then open `https://homelab.<tailnet>.ts.net/` from a device on the tailnet.

## Settings

`.env` is ignored by git, and only Task reads it.

| Variable | Default | Purpose |
|---|---|---|
| `HUB_HOST`, `HUB_SSH_USER` | `hub`, `root` | Where to reach hub over ssh |
| `COMPUTE_HOST`, `COMPUTE_SSH_USER` | `compute`, `admin` | Where to reach compute over ssh |
| `HUB_SUDO_PASSWORD`, `COMPUTE_SUDO_PASSWORD` | None | Only needed where `sudo` asks for a password |
| `TAILSCALE_AUTH_KEY` | None | Only needed when a machine or app address first joins the tailnet |
| `STACKS_DIR` | `../deploys` | Where the `deploys` repo is on this computer |

A new machine isn't on the tailnet yet, so use its home network address as the host. An alias from `~/.ssh/config` works too.

The programs have their own settings, listed for [hub](../cmd/hub/README.md#environment) and [compute](../cmd/compute/README.md#environment).

## Tasks

Tasks are safe to run again, but they restart every service they touch.

| Command | Sets up |
|---|---|
| `task` | Everything below except `hub`, `tailscale` and `cleanup` |
| `task hub` | hub's [base system](../deployments/hub/README.md), such as Docker, swap and Tailscale |
| `task tailscale` | Tailscale on compute |
| `task docker` | Docker on compute |
| `task hdd` | Spinning down compute's hard drive when idle |
| `task power` | compute's sleep and power button |
| `task network` | compute's network. It undoes the change after 2 minutes if compute drops off |
| `task stacks` | Keys, secrets and the `deploys` copy on both machines |
| `task firewall` | The rule that lets only hub reach compute's apps |
| `task hub-program` | The hub program and its routes |
| `task compute-program` | The compute program |
| `task cleanup` | Removing a program after a [rename](#rename-a-program) |

### What `task stacks` does

Run it again after replacing either machine's age key.

- **On each machine** it installs git, age and SOPS, creates an age key and a deploy key if they are missing, and clones `deploys` to `/srv/deploys`. The private keys never leave the machine.
- **On GitHub** it adds both deploy keys as read-only, if `gh` is logged in. Otherwise it prints them for you to add, and you run it again. compute's key is still titled `hostd@comb`, from before a rename.
- **On this computer** it installs SOPS and age, creates an age key if there is none, and writes `.sops.yaml` in `deploys`. It then encrypts any new `.env` and updates existing secrets for the current keys.

## Releases

A version tag makes [CI](../.github/workflows/ci.yml) test, build and publish both programs, plus `runner`. Each machine installs the release within a few minutes while awake.

Only programs built from a clean release tag update themselves. If you run `task hub-program` or `task compute-program` from anything else, that version stays until you deploy again.

## Rebuild hub

1. Flash Armbian as described in the `tvbox` repo's `reflash.md`. Reserve `192.168.0.17` for it in the router, and add your ssh key for root.
2. Run `task hub`. When it stops, run `tailscale up --auth-key=<key>` on hub and run `task hub` again.
3. Run `task stacks`.
4. Check out the latest release tag and run `task hub-program`. The app addresses join the tailnet as new devices, so remove the old ones.
5. Start each of hub's stacks once with `./up.sh hub/<stack>` in `deploys`, using the `hub` Docker context. Then follow that stack's README.
6. Restore Home Assistant from its latest backup in `/mnt/hdd/backups/ha` on compute.

## Rename a program

Task knows only the current names, so the old service keeps running and holds its port. Remove it before deploying the new one.

```sh
task cleanup DEVICE=HUB OLD=old-name
task hub-program
```

If an old service on compute used another port, remove its `tailscale serve` entry by hand.

## Test without the machines

Tasks can run against a container that has systemd.

```sh
docker run -d --name hub-test --privileged --cgroupns=host \
  -v /sys/fs/cgroup:/sys/fs/cgroup:rw -p 2201:22 jrei/systemd-debian:12
```

Install `openssh-server` and `sudo` in it, add your ssh key, and add a `hub-test` entry to `~/.ssh/config` with host `localhost`, port `2201` and user `root`. Then point a task at it.

```sh
HUB_HOST=hub-test HUB_SSH_USER=root task hub-program
```

Steps that need the tailnet fail there, but everything before them is tested.
