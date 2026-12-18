package hub

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/nikbogman/homelab/internal/routes"
	"github.com/nikbogman/homelab/internal/status"
	"github.com/nikbogman/homelab/internal/tailnet"
)

// router fronts compute's routes: each request is a use of compute (Power.Use),
// a Wake route's request is held until compute answers (Power.WaitReachable), and
// then it's reverse-proxied. It remembers each route's last request for the UI.
type router struct {
	power *Power
	stats []*routeStat
}

type routeStat struct {
	route routes.Route
	url   string
	last  atomic.Int64 // unix nanos of the latest request, 0 for none
}

// handler is r's proxy. link is where the UI links to it.
func (rt *router) handler(r routes.Route, link string) (http.Handler, error) {
	u, err := url.Parse(r.Upstream)
	if err != nil {
		return nil, err
	}
	target := routes.UpstreamAddr(u)
	proxy := httputil.NewSingleHostReverseProxy(u)
	director := proxy.Director
	proxy.Director = func(req *http.Request) {
		director(req)
		req.Host = u.Host
		req.Header.Del(tailnet.IdentityHeader) // upstreams never trust it
	}

	stat := &routeStat{route: r, url: link}
	rt.stats = append(rt.stats, stat)

	idle := time.Duration(r.IdleMinutes) * time.Minute
	var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer rt.power.Use(idle)()
		stat.last.Store(time.Now().UnixNano())
		if r.Wake {
			if err := rt.power.WaitReachable(req.Context(), r.Name, target); err != nil {
				w.Header().Set("Retry-After", "30")
				http.Error(w, "compute is waking, retry shortly", http.StatusServiceUnavailable)
				return
			}
		}
		proxy.ServeHTTP(w, req)
	})
	// Public routes sit on Funnel; the rest are only ever reached through a
	// tsnet node that injects the identity header (ServeNode).
	if !r.Public {
		h = tailnet.RequireTailnetIdentity(h)
	}
	return h, nil
}

func (rt *router) statuses() []status.Route {
	out := []status.Route{}
	for _, s := range rt.stats {
		rs := status.Route{Name: s.route.Name, URL: s.url, Wake: s.route.Wake}
		if n := s.last.Load(); n != 0 {
			t := time.Unix(0, n)
			rs.LastRequest = &t
		}
		out = append(out, rs)
	}
	return out
}
