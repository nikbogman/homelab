# UI

**homelab**, the control page, served by the [hub program](../cmd/hub/README.md)
at `https://homelab.<tailnet>.ts.net/`: shows whether compute is awake,
what woke it and when it suspends again, and offers Wake/Suspend. The only
user-facing surface in the system. Dark, in a status-board palette (green,
yellow, red on near-black) used only for state and actions; every state also
has a shape and a word (filled = up, hollow = asleep, dashed = Jobs pending),
so it never relies on colour alone. Logo: a house with a status light, lit
while compute is awake. Design:
[homelab](https://claude.ai/artifact/96bS5R5gymbBVo1EQiVYmS), section
"Final v2". Per-app settings stay read-only: they live in `x-route`.

Go `html/template` pages, one stylesheet and one small script, all embedded
in the hub program's binary. No framework, no build step; it ships with the hub program's
releases.

## Pages

One bottom tab bar. Each page needs the caller's tailnet identity, like
`/status`.

| Path | Page |
|---|---|
| `/` | **Home** (the design's "Final v2"): an alerts panel only when something needs you (a hub Stack down, hub memory past 85%, the agent's firewall down, the agent needing a step at a terminal, or a connection it blocked in the last hour); compute as a chip (cores lit while awake; 16 pins count down the idle window to suspend), why it woke, Wake and Suspend; then three tiles, each a glyph: hub's memory as 18 cells coloured by who uses it with a line at 85%, the agent's face (idle, working, blocked, off) and up to three apps as squares. |
| `/apps` | **Apps**: each stack, its hostname, whether it wakes compute, and its state. |
| `/apps/{name}` | One stack: Open, state, pending Jobs, last request, services, and its settings (read-only: they live in its `x-route` block in deploys). |
| `/activity` | Today and yesterday as bars with the day's wakes and suspends, then the log: who woke compute and how fast, why it slept, Jobs finished. The coding agent's commands, edits and fetches show only under `?filter=agent`; its sessions and the connections its firewall blocked show in All too. `?filter=compute`, `jobs` or `agent`; `?yesterday=1` shows yesterday's log. |
| `/agent` | **Agent**: the coding agent on hub (deploys' `hub/agent`): its state and Remote Control's, Open in Claude, Stop and Start, its last 5 actions, memory against its cap, its last 24 h of peak memory and CPU, the sandbox firewall and what the sandbox allows. When it needs a one-time step at a terminal (sign-in, folder trust, enabling Remote Control), the command to run. |
| `/system` | hub (its memory split by its Stacks, the hub program and the system, then a row each for the hub program and hub's Stacks, with Home Assistant's link) and compute (state, last wake, hardware, disk; kept from its last awake moment while it sleeps); a gear opens `/settings`, the auto-wake and auto-suspend switches. |

## How it works

- [`ui.go`](ui.go) serves the pages and turns the hub program's status (the
  same [`status.Status`](../internal/status/status.go) that `GET /status`
  serves, read in-process) into a model per page;
  [`templates/pages.html`](templates/pages.html) renders it. Each page builds
  its part in its own file ([`home.go`](home.go), [`apps.go`](apps.go),
  [`activity.go`](activity.go), [`agent.go`](agent.go),
  [`system.go`](system.go)); the marks (chip, squares, icons, glyphs) are in
  [`svg.go`](svg.go), and how sizes, durations and times print in
  [`format.go`](format.go). Times are in hub's time zone. Tests: `go test ./ui`.
- [`static/ui.js`](static/ui.js) refetches the page every 12 s (every 2 s for
  90 s after Wake or Suspend) with `X-Partial: 1`, which returns only
  `#app`'s contents, and swaps them in when they changed. It pauses while
  the tab is hidden, and never swaps under a finger.
- **Like an app**: links between pages fetch the next page the same way and
  swap `#app` (`history.pushState`), so the tab bar stays put and Back
  returns to where the page was scrolled; anything else is a normal load.
  Pulling down from the top refreshes (the installed app has no browser to
  do it, and `overscroll-behavior` turns a browser's own off). No tap
  flash, no double-tap zoom delay, a pressed state on everything tappable.
- **Wake and Suspend** post to the hub program's `/wake` and `/suspend` (hub
  calls compute for the suspend). **The switches** post to `/settings`.
  **The agent's Stop and Start** post to `/agent/stop` and `/agent/start`;
  Stop asks first.
  Failures show in a line above the tabs.
- **Motion**: only while waking, the chip's cores pulse yellow; reduced
  motion turns it off.
- Static files are under `/static/`, with a content hash in their URLs so a
  release isn't served from cache.

## Development

`go test ./ui` renders every page from a fake status. To look at them, serve
`ui.New(fakeStatus)` on a local port from a throwaway test and open it in a
browser at phone width.
