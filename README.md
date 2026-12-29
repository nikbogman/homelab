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

## What it does

- **Wakes when I open an app.** The TV box holds the request, wakes the server and passes the request on, in about 7 seconds.
- **Goes back to sleep by itself.** When nothing has used the server for a while, it suspends again.
- **Deploys on a git push.** Each machine pulls its own apps and restarts only what changed.
- **Runs jobs for my cloud apps.** Apps on Cloudflare can queue work for the server, which collects it without opening my home network to them.
- **Updates itself.** Both machines install new releases, and go back to the old version if the new one won't start.
- **Shows what is going on.** A control page has the server's state, what woke it, and buttons to wake or suspend it.

## How it works

![A phone or laptop sends a request to the hub program, which wakes compute and passes the request to its apps. Hub also runs Home Assistant and a coding agent, serves the control page, and watches a job queue on Cloudflare. Both machines pull their apps from GitHub and send events to Grafana Cloud.](docs/architecture.svg)

| Machine | Hardware | Job |
|---|---|---|
| **hub** | H96 Max TV box | Always on. Wakes compute, passes requests to it and runs small apps such as Home Assistant |
| **compute** | Ryzen 3 3250U, 8 GB RAM | Sleeps until needed. Runs the heavy apps, such as Immich for photos |

Each machine runs one Go program. The apps are Docker Compose projects in a separate private repo, and everything is reached over Tailscale.

Read more in [Architecture](docs/architecture.md) and [Setup](docs/setup.md). [Design decisions](DESIGN.md) explains why it is built this way.
