<div align="center">

<img src="ui/static/icons/logo.svg" width="88" alt="">

# homelab

My home server, asleep until an app or a job needs it, with apps deployed on a git push.

![Go](https://img.shields.io/badge/Go-00ADD8?logo=go&logoColor=white)
![Tailscale](https://img.shields.io/badge/Tailscale-242424?logo=tailscale&logoColor=white)
![Docker Compose](https://img.shields.io/badge/Docker_Compose-2496ED?logo=docker&logoColor=white)
![GitHub Actions](https://img.shields.io/badge/GitHub_Actions-2088FF?logo=githubactions&logoColor=white)

</div>

## Why I built it

I wanted to host my photos and apps at home and reach them from anywhere, without leaving a server running 24/7.

So the server sleeps, and a small TV box that is always on wakes it when something needs it.

![The server at home sleeps while idle. When a phone opens an app, an always-on TV box wakes the server, and about seven seconds later the photos come back through the box.](docs/diagrams/wake.svg)

## What it does

- **Wakes when I open an app.** The TV box holds the request, wakes the server and passes the request on, in about 7 seconds.
- **Goes back to sleep by itself.** When nothing has used the server for a while, it suspends again.
- **Deploys on a git push.** Each machine pulls its own apps and restarts only what changed.
- **Runs jobs for my cloud apps.** Apps on Cloudflare can queue work for the server, which collects it without opening my home network to them.
- **Updates itself.** Both machines install new releases, and go back to the old version if the new one won't start.
- **Shows what is going on.** A control page has the server's state, what woke it, and buttons to wake or suspend it.

## How it works

![A phone or laptop opens an app through hub, an always-on TV box, which wakes the sleeping server called compute and passes the request on. The home network also collects jobs from Cloudflare and pulls apps from GitHub.](docs/diagrams/overview.svg)

Each machine runs one Go program. The apps are Docker Compose projects in a separate private repo, and everything is reached over Tailscale.

[Architecture](docs/architecture.md) shows every component and how jobs and deploys work. Read more in [Setup](docs/setup.md). [Design decisions](DESIGN.md) explains why it is built this way.
