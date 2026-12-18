package hub

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/nikbogman/homelab/internal/routes"
)

func TestRoutesChanged(t *testing.T) {
	body := `{"idle_minutes":30,"routes":[{"name":"immich","upstream":"http://10.0.0.2:2283","public":false,"wake":true}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/routes" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(body))
	}))
	defer srv.Close()

	file := filepath.Join(t.TempDir(), "routes.json")
	u := &Updates{ComputeURL: srv.URL, RoutesFile: file, Logger: noopLogger{}, Client: srv.Client()}

	u.Current, _ = routes.Parse([]byte(`{"idle_minutes":30,"routes":[]}`), "old")
	if !u.routesChanged(t.Context()) {
		t.Fatal("new route not picked up")
	}
	if got, _ := os.ReadFile(file); string(got) != body {
		t.Fatalf("routes file = %s", got)
	}

	u.Current, _ = routes.Load(file)
	if u.routesChanged(t.Context()) {
		t.Fatal("unchanged routes should not restart hub")
	}

	body = `{"idle_minutes":0,"routes":[]}` // invalid: kept out
	if u.routesChanged(t.Context()) {
		t.Fatal("invalid routes accepted")
	}

	srv.Close() // asleep
	if u.routesChanged(t.Context()) {
		t.Fatal("unreachable compute should change nothing")
	}
}
