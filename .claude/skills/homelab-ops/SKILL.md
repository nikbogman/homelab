---
name: homelab-ops
description: Operate homelab from the Windows dev machine. Use when testing or building homelab's Go code, waking or suspending compute, shipping a hub/compute/runner release, running a task Deploy, deploying homelab-jobs or adding its tokens, adding a runner stack, or redrawing the architecture diagram.
---

# Operating homelab

Vocabulary is in `CONTEXT.md` (hub, compute, hub program, compute program, homelab node, Stack, Job, homelab-jobs, runner stack). Decisions are in `DESIGN.md`.

## Tools live in WSL

`task`, `docker`, `sops` and `age` are in WSL Debian, not Windows; Go runs in both. `gh` and `npx wrangler` (logged in) are on Windows.

Run WSL commands from a script file; inline quoting through Git Bash breaks:

```sh
cat > "$SCRATCH/run.sh" <<'EOF'
export PATH=$HOME/.local/bin:$HOME/go/bin:/usr/local/bin:$PATH
cd /mnt/c/Users/nikbogman/dev/metal
go vet ./... && go test ./...
EOF
MSYS_NO_PATHCONV=1 wsl.exe -d Debian -e sh /mnt/c/.../run.sh
```

- **Tests:** `go vet ./... && go test ./...` passes on Windows too; WSL is the Linux check, like CI.
- **Builds:** `GOOS=linux go build ./...` works on Windows for a quick check.
- **gofmt:** the worktree has CRLF (`core.autocrlf=true`). Check with `tr -d '\r' < f | gofmt -d`.

## Reaching the machines

WSL can't resolve tailnet names. Use LAN IPs: hub `192.168.0.17`, compute `192.168.0.196`. Sudo passwords are in the root `.env` (`*_SUDO_PASSWORD`); load it with `set -a; . ./.env; set +a`. Never print them.

- **Wake compute:** `ssh root@192.168.0.17 'curl -s -X POST http://127.0.0.1:5000/wake'`. This is the hub program's loopback listener; a manual Wake is never auto-suspended.
- **hub logs:** `printf '%s\n' "$HUB_SUDO_PASSWORD" | ssh root@192.168.0.17 "sudo -S -p '' journalctl -u hub -n 30 --no-pager"`

## Shipping

| What changed | How it ships |
|---|---|
| Go code in hub, compute or runner | Push `main`, wait for CI (`gh run watch <id> --exit-status`), then tag `vX.Y.Z` and push the tag. hub and compute update themselves; runner ships as the `runner-linux-amd64` release asset. |
| hub's base system (`deployments/hub`: packages, Docker, zram, tailscaled) | `task --dry hub`, then `task hub`; it prints changed/ok per step and never touches the hub program or its stacks. If it stops at tailscale, run `tailscale up --auth-key=...` on hub once. |
| The hub program's env or unit (`Taskfile.yml` `ENV:`) | A Deploy: check out the release tag clean, then `task --dry hub-program`, then `task hub-program`. A build that isn't a clean tag pins the binary and stops self-update. |
| Stacks, `x-route`, `x-jobs` | Push the deploys repo's `main`; each machine's program syncs its folder (`compute/` while compute is awake, `hub/` within minutes). |
| homelab-jobs | `npx wrangler deploy` in `deployments/homelab-jobs` (tests: `npx vitest run`, `npx tsc -p .`). |
| The UI | Part of the hub program: tag a release. To check a change locally, serve `ui.New` with a fake status from a throwaway test and screenshot it at phone width. |

Deploys are manual only: run `task` only when the user asks.

## homelab-jobs tokens

The Worker reads three secrets. `HUB_TOKEN` is a string; `APP_TOKENS` and `STACK_TOKENS` are JSON maps from name to token. `wrangler secret put` replaces the whole value, so read what's there from the user's records first. Never invent a value or print one.

1. Generate a token: `node -e "console.log(require('crypto').randomBytes(32).toString('base64url'))"`.
2. Write the updated map to a scratch file, then `npx wrangler secret bulk <file>`, then delete the file.
3. A stack token also goes in that stack's sops `secrets.env` as `HIVE_JOBS_TOKEN`, next to `HIVE_JOBS_URL=https://homelab-jobs.nicola-manoilov.workers.dev`.
4. Check with `curl -H "Authorization: Bearer $T" $URL/pending`: no token gives 401.

## Adding a runner stack

Follow "Job stacks" in the deploys README: the worker process speaks JSON lines, the image uses `ENTRYPOINT ["runner", "--", ...]`, the stack has an `x-jobs` block, and the stack token is added as above. hub only watches stacks listed in the compute program's `/routes`, so compute must run v0.5.0 or later.

## The diagrams

Each SVG in `docs/diagrams/` is hand-edited and explains one thing.

| File | Shows | Used in |
|---|---|---|
| `wake.svg` | The server asleep, woken and awake | README |
| `overview.svg` | The main parts | README |
| `architecture.svg` | Processes, containers and stacks on each machine, without naming the apps | `docs/architecture.md` |
| `sleep.svg` | One request, until the server sleeps again | `docs/architecture.md` |
| `jobs.svg` | A Job from Cloudflare and back | `docs/architecture.md` |
| `deploys.svg` | App changes and releases | `docs/architecture.md` |

Boxes are only for places (a machine, a network, Cloudflare), processes and their parts, containers and stacks, and `architecture.svg` has a key for all but places. Draw every other part as a line icon, or its real logo from Simple Icons (CC0), with its name beside it. In `overview.svg` each main part has its own box.

GitHub shows them about 830px wide, so keep the viewBox near 860 and text at 14 or more. No project title inside, green only for the main path or an awake server, and no crossing lines or labels on borders. Update the image's alt text with its `<title>`.

Render one before committing, with the window set to its viewBox size, then read the PNG:

```sh
"/c/Program Files (x86)/Microsoft/Edge/Application/msedge.exe" --headless=new --disable-gpu --hide-scrollbars --window-size=860,1000 --screenshot="$SCRATCH/arch.png" "file:///C:/Users/nikbogman/dev/metal/docs/diagrams/architecture.svg"
```
