package hub

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/nikbogman/homelab/internal/httpresponse"
	"github.com/nikbogman/homelab/internal/hubdocker"
	"github.com/nikbogman/homelab/internal/routes"
	"github.com/nikbogman/homelab/internal/status"
	"github.com/nikbogman/homelab/internal/sysinfo"
	"github.com/nikbogman/homelab/internal/tailnet"
	"github.com/nikbogman/homelab/ui"
)

// SiteConfig is everything the homelab node serves.
type SiteConfig struct {
	Hostname string // the homelab node's name; no route may take it
	// DNSName is the node's own ("homelab.tail1234.ts.net."), for the
	// routes' URLs on the UI. Empty leaves them empty.
	DNSName string
	// BindHost is where the hub program also listens with plain HTTP, for
	// loopback callers; it must not be reachable off the tailnet.
	BindHost string
	Routes   routes.Routes
	Power    *Power
	Docker   *hubdocker.Watch // nil: no agent and no hub projects
}

// Site is the homelab node's handler: the UI, the control endpoints
// (/wake, /suspend, /settings, /status, /agent/*) and the path routes. Every
// path it serves itself is in routes.Reserved, so a path route can never
// shadow one or be shadowed.
type Site struct {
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

func NewSite(c SiteConfig) (*Site, error) {
	if err := tailnet.AssertTailnetOnlyBind(c.BindHost); err != nil {
		return nil, err
	}
	s := &Site{
		mux: http.NewServeMux(), power: c.Power, router: &router{power: c.Power},
		stacks: c.Routes.Stacks, docker: c.Docker, started: time.Now(),
	}
	m := reservedMux{s.mux}
	auth, authOrLoopback := tailnet.RequireTailnetIdentity, tailnet.RequireTailnetIdentityOrLoopback
	// Loopback too, for a shell or a Stack on hub itself (a backup wakes
	// compute, then suspends it).
	m.Handle("POST /wake", authOrLoopback(c.Power.WakeHandler()))
	m.Handle("POST /suspend", authOrLoopback(c.Power.SuspendHandler()))
	m.Handle("POST /settings", auth(c.Power.SettingsHandler())) // GET /settings is the UI's page
	m.Handle("GET /status", auth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		httpresponse.WriteJSON(w, http.StatusOK, s.Status())
	})))
	if c.Docker != nil {
		for _, action := range []string{"stop", "start"} {
			m.Handle("POST /agent/"+action, auth(c.Docker.Control(action)))
		}
	}
	ui.New(s.Status).Mount(m, auth)

	// "homelab.tail1234.ts.net." -> "tail1234.ts.net"
	_, domain, _ := strings.Cut(strings.TrimSuffix(c.DNSName, "."), ".")
	for _, r := range c.Routes.Routes {
		if r.Name == c.Hostname {
			return nil, fmt.Errorf("route %q has the homelab node's own hostname", r.Name)
		}
		url := ""
		if domain != "" {
			url = "https://" + r.Name + "." + domain + "/"
			if r.Path != "" {
				url = "https://" + c.Hostname + "." + domain + r.Path + "/"
			}
		}
		rh, err := s.router.handler(r, url)
		if err != nil {
			return nil, err
		}
		if r.Path == "" {
			s.HostnameRoutes = append(s.HostnameRoutes, HostnameRoute{r, rh})
			continue
		}
		// routes.Parse rejects these too; checked again here, since a mux would
		// silently let the more specific pattern win.
		if seg := routes.FirstSegment(r.Path); seg == "" || slices.Contains(routes.Reserved, seg) {
			return nil, fmt.Errorf("route %q: path %q is the site's own", r.Name, r.Path)
		}
		// The stack sees the path without its prefix; /<path> redirects to /<path>/.
		s.mux.Handle(r.Path+"/", http.StripPrefix(r.Path, rh))
	}
	return s, nil
}

func (s *Site) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

// Status is GET /status, and what the UI's pages are built from.
func (s *Site) Status() status.Status {
	st := s.power.Snapshot()
	st.Routes = s.router.statuses()
	st.Stacks = append([]routes.Stack{}, s.stacks...)
	st.Hub = sysinfo.Read("")
	st.ProgramSince = s.started
	st.ProgramMem = sysinfo.ProgramMem()
	if s.docker != nil {
		st.Agent, st.HubProjects = s.docker.Agent(), s.docker.Projects()
	}
	return st
}
