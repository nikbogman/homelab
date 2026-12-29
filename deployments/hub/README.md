# hub

Config for hub's base system, shipped by `task hub` ([`setup.sh`](setup.sh) runs on hub over ssh; every step prints `changed` or `ok`, so a second run shows it changed nothing).

| Step | What |
|---|---|
| hostname, `/etc/hosts`, timezone | `hub`, `Europe/Amsterdam` |
| packages | zram-tools, rsync, curl, git; Tailscale from its official installer |
| Docker | Docker Engine from get.docker.com, for hub's stacks (as on compute) |
| Podman | Removed with its quadlet units: it ran Home Assistant before hub had stacks |
| zram | [`zramswap`](zramswap) to `/etc/default/zramswap`: zstd, about 900 MB of swap on a 1.8 GB box |
| Tailscale login | Not done: it stops with a message until you run `tailscale up --auth-key=<key>` on hub once |

hub's tailscaled is the `hub` node, which its stacks use for `tailscale serve`. The hub program doesn't use it: its tsnet nodes (`homelab`, one per hostname route) are separate devices, and `task hub-program` deploys it.

Not here: the hub program (`task hub-program`, from a release tag), its stack sync setup (`task stacks`), and the stacks hub runs, which live in the [deploys](https://github.com/nikbogman/deploys) repo's `hub/` folder. See [Setup](../../docs/setup.md) and [DESIGN.md](../../DESIGN.md#design-decisions).
