package hub

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/nikbogman/homelab/internal/tailnet"
)

// HTTP adapters for Power, mounted by Site.

// WakeHandler serves POST /wake, the UI's Wake.
func (p *Power) WakeHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := p.Wake(tailnet.GetCallerIdentity(r)); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"wake": "failed"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"wake": "succeeded"})
	})
}

// SuspendHandler serves POST /suspend for the UI's Suspend button. compute
// sees hub as the caller, so hub logs who pressed it.
func (p *Power) SuspendHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := p.Suspend(r.Context(), tailnet.GetCallerIdentity(r)); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"suspend": "failed"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"suspend": "succeeded"})
	})
}

// SettingsHandler serves POST /settings: form fields wake and suspend
// (true|false; either may be left out) set the switches. It answers with both.
func (p *Power) SettingsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var set [2]*bool // wake, suspend
		for i, name := range []string{"wake", "suspend"} {
			v := req.FormValue(name)
			if v == "" {
				continue
			}
			on, err := strconv.ParseBool(v)
			if err != nil {
				http.Error(w, name+" must be true or false", http.StatusBadRequest)
				return
			}
			set[i] = &on
		}
		p.SetSwitches(tailnet.GetCallerIdentity(req), set[0], set[1])
		wake, suspend := p.Switches()
		writeJSON(w, http.StatusOK, map[string]bool{"wake": wake, "suspend": suspend})
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
