package hub

import (
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/nikbogman/homelab/internal/httpresponse"
	"github.com/nikbogman/homelab/internal/hubdocker"
	"github.com/nikbogman/homelab/internal/routes"
	"github.com/nikbogman/homelab/internal/status"
	"github.com/nikbogman/homelab/internal/sysinfo"
	"github.com/nikbogman/homelab/internal/tailnet"
	"github.com/nikbogman/homelab/ui"
)

// HomelabConfig is everything the homelab node serves.
type HomelabConfig struct {
	Hostname string // the homelab node's name; no route may take it
	// Domain is the tailnet's DNS domain ("tail1234.ts.net"), for the routes'
	// URLs on the UI. Empty leaves them empty.
	Domain string
	// BindHost is where the hub program also listens with plain HTTP, for
	// loopback callers; it must not be reachable off the tailnet.
	BindHost string
	Routes   routes.Routes
	Power    *Power
	Docker   *hubdocker.Watch // nil: no agent and no hub projects
}

// Homelab is the homelab node's handler: the UI, the control endpoints
// (/wake, /suspend, /settings, /status, /agent/*) and the path routes. Every
// path it serves itself is in routes.Reserved, so a path route can never
// shadow one or be shadowed.
type Homelab struct {
	mux     *http.ServeMux
	power   *Power
	router  *router
	stacks  []routes.Stack
	docker  *hubdocker.Watch
	started time.Time
	// HostnameRoutes are the routes served on their own tsnet node, for the
	// caller to serve (ServeHostname).
	HostnameRoutes []HostnameRoute
}

type HostnameRoute struct {
	Route   routes.Route
	Handler http.Handler
}

// reservedMux mounts only patterns under routes.Reserved (or the root).
type reservedMux struct{ *http.ServeMux }

func (m reservedMux) Handle(pattern string, h http.Handler) {
	if seg := routes.FirstSegment(pattern); seg != "" && !slices.Contains(routes.Reserved, seg) {
		panic(fmt.Sprintf("hub: %q isn't under routes.Reserved; add %s there so no path route takes it", pattern, seg))
	}
	m.ServeMux.Handle(pattern, h)
}

func NewHomelab(c HomelabConfig) (*Homelab, error) {
	if err := tailnet.AssertTailnetOnlyBind(c.BindHost); err != nil {
		return nil, err
	}
	h := &Homelab{
		mux: http.NewServeMux(), power: c.Power, router: &router{power: c.Power},
		stacks: c.Routes.Stacks, docker: c.Docker, started: time.Now(),
	}
	m := reservedMux{h.mux}
	auth, authOrLoopback := tailnet.RequireTailnetIdentity, tailnet.RequireTailnetIdentityOrLoopback
	// Loopback too, for a shell or a Stack on hub itself (a backup wakes
	// compute, then suspends it).
	m.Handle("POST /wake", authOrLoopback(c.Power.WakeHandler()))
	m.Handle("POST /suspend", authOrLoopback(c.Power.SuspendHandler()))
	m.Handle("/settings", auth(c.Power.SettingsHandler()))
	m.Handle("GET /status", auth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		httpresponse.WriteJSON(w, http.StatusOK, h.Status())
	})))
	if c.Docker != nil {
		for _, action := range []string{"stop", "start"} {
			m.Handle("POST /agent/"+action, auth(c.Docker.Control(action)))
		}
	}
	ui.New(h.Status).Mount(m, auth)

	for _, r := range c.Routes.Routes {
		if r.Name == c.Hostname {
			return nil, fmt.Errorf("route %q has the homelab node's own hostname", r.Name)
		}
		url := ""
		if c.Domain != "" {
			url = "https://" + r.Name + "." + c.Domain + "/"
			if r.Path != "" {
				url = "https://" + c.Hostname + "." + c.Domain + r.Path + "/"
			}
		}
		rh, err := h.router.handler(r, url)
		if err != nil {
			return nil, err
		}
		if r.Path == "" {
			h.HostnameRoutes = append(h.HostnameRoutes, HostnameRoute{r, rh})
			continue
		}
		// The stack sees the path without its prefix; /<path> redirects to /<path>/.
		// routes.Parse already kept it off routes.Reserved.
		h.mux.Handle(r.Path+"/", http.StripPrefix(r.Path, rh))
	}
	return h, nil
}

func (h *Homelab) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

// Status is GET /status, and what the UI's pages are built from.
func (h *Homelab) Status() status.Status {
	st := h.power.Snapshot()
	st.Routes = h.router.statuses()
	st.Stacks = append([]routes.Stack{}, h.stacks...)
	st.Hub = sysinfo.Read("")
	st.ProgramSince = h.started
	st.ProgramMem = sysinfo.ProgramMem()
	if h.docker != nil {
		st.Agent, st.HubProjects = h.docker.Agent(), h.docker.Projects()
	}
	return st
}
