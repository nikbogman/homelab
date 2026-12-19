package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nikbogman/homelab/internal/hubdocker"
	"github.com/nikbogman/homelab/internal/routes"
	"github.com/nikbogman/homelab/internal/status"
	"github.com/nikbogman/homelab/internal/tailnet"
)

func newSite(t *testing.T, p *Power, rs routes.Routes) *Site {
	t.Helper()
	h, err := NewSite(SiteConfig{Hostname: "homelab", DNSName: "homelab.tail1.ts.net.", BindHost: "127.0.0.1", Routes: rs, Power: p,
		Docker: hubdocker.New(noopLogger{}, "")}) // mounts /agent/*; never runs docker here
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func serve(h http.Handler, method, path, remote, identity string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = remote
	if identity != "" {
		req.Header.Set(tailnet.IdentityHeader, identity)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestWakeNeedsATailnetCallerOrLoopback(t *testing.T) {
	compute := &fakeCompute{}
	h := newSite(t, newPower(t, PowerConfig{Sender: compute}), routes.Routes{})
	if rec := serve(h, "POST", "/wake", "10.0.0.5:1", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no identity: %d", rec.Code)
	}
	for _, c := range []struct{ remote, identity string }{{"127.0.0.1:1", ""}, {"10.0.0.5:1", "nik@github"}} {
		if rec := serve(h, "POST", "/wake", c.remote, c.identity); rec.Code != 200 || rec.Body.String() != `{"wake":"succeeded"}`+"\n" {
			t.Fatalf("%+v: %d %s", c, rec.Code, rec.Body.String())
		}
	}
	if compute.sends.Load() != 2 {
		t.Fatalf("%d packets, want 2", compute.sends.Load())
	}
	compute.err = errors.New("network is unreachable")
	if rec := serve(h, "POST", "/wake", "127.0.0.1:1", ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("failed send: %d", rec.Code)
	}
}

func TestNewSiteRefusesOffTailnetBindHost(t *testing.T) {
	_, err := NewSite(SiteConfig{BindHost: "0.0.0.0", Power: newPower(t, PowerConfig{})})
	var bindErr *tailnet.BindOffTailnetError
	if !errors.As(err, &bindErr) {
		t.Fatalf("got %v, want *tailnet.BindOffTailnetError", err)
	}
}

func TestNewSiteRefusesARouteNamedLikeItself(t *testing.T) {
	_, err := NewSite(SiteConfig{Hostname: "homelab", BindHost: "127.0.0.1", Power: newPower(t, PowerConfig{}),
		Routes: routes.Routes{Routes: []routes.Route{{Name: "homelab", Upstream: "http://x:1"}}}})
	if err == nil || !strings.Contains(err.Error(), "own hostname") {
		t.Fatalf("got %v", err)
	}
}

func TestEverythingTheSiteServesIsReserved(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatal(r) // a new endpoint or page is missing from routes.Reserved
		}
	}()
	newSite(t, newPower(t, PowerConfig{}), routes.Routes{})
	mustPanic := func() {
		defer func() {
			if recover() == nil {
				t.Fatal("mounted a path outside routes.Reserved")
			}
		}()
		reservedMux{http.NewServeMux()}.Handle("GET /photos", http.NotFoundHandler())
	}
	mustPanic()
}

func TestPathRoutesAndStatus(t *testing.T) {
	stack := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("api " + r.URL.Path)) }))
	defer stack.Close()
	rs := routes.Routes{
		Routes: []routes.Route{{Name: "api", Path: "/api", Upstream: stack.URL, IdleMinutes: 5}, {Name: "immich", Upstream: "http://10.0.0.2:2283", Wake: true}},
		Stacks: []routes.Stack{{Name: "immich"}},
	}
	h := newSite(t, newPower(t, PowerConfig{}), rs)
	if rec := serve(h, "GET", "/api/v1", "10.0.0.5:1", "nik@github"); rec.Body.String() != "api /v1" {
		t.Fatalf("path route: %d %q", rec.Code, rec.Body.String())
	}
	if len(h.HostnameRoutes) != 1 || h.HostnameRoutes[0].Route.Name != "immich" {
		t.Fatalf("hostname routes %+v", h.HostnameRoutes)
	}

	rec := serve(h, "GET", "/status", "10.0.0.5:1", "nik@github")
	var st status.Status
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err, rec.Body.String())
	}
	if len(st.Routes) != 2 || st.Routes[0].URL != "https://homelab.tail1.ts.net/api/" || st.Routes[0].LastRequest == nil ||
		st.Routes[1].URL != "https://immich.tail1.ts.net/" || st.Routes[1].LastRequest != nil || len(st.Stacks) != 1 {
		t.Fatalf("status %s", rec.Body.String())
	}
	// The UI renders from the same value.
	if rec := serve(h, "GET", "/apps/immich", "10.0.0.5:1", "nik@github"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "immich.tail1.ts.net") {
		t.Fatalf("app page: %d", rec.Code)
	}
}

// Routes that never went through routes.Parse still can't take a path the
// site serves.
func TestNewSiteRefusesAPathRouteOnItsOwnPaths(t *testing.T) {
	for _, path := range []string{"/agent", "/static/x", "/settings"} {
		_, err := NewSite(SiteConfig{Hostname: "homelab", BindHost: "127.0.0.1", Power: newPower(t, PowerConfig{}),
			Routes: routes.Routes{Routes: []routes.Route{{Name: "a", Path: path, Upstream: "http://x:1"}}}})
		if err == nil || !strings.Contains(err.Error(), "site's own") {
			t.Errorf("%s: got %v", path, err)
		}
	}
}

func TestSettingsPostSetsSwitchesAndGetIsThePage(t *testing.T) {
	p := newPower(t, PowerConfig{})
	s := newSite(t, p, routes.Routes{})
	req := httptest.NewRequest("POST", "/settings", strings.NewReader("wake=false"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set(tailnet.IdentityHeader, "nik@github")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if wake, suspend := p.Switches(); rec.Code != 200 || wake || !suspend {
		t.Fatalf("POST: %d %s, wake=%v suspend=%v", rec.Code, rec.Body.String(), wake, suspend)
	}
	if rec := serve(s, "POST", "/settings", "10.0.0.5:1", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST without identity: %d", rec.Code)
	}
	if rec := serve(s, "GET", "/settings", "10.0.0.5:1", "nik@github"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Auto-suspend") {
		t.Fatalf("GET is the page: %d", rec.Code)
	}
}
