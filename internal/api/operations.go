// Package api exposes the gateway's HTTP operations.
package api

import (
	"context"
	"net/http"
)

// Operations exposes exact GET probes. Probe failures never expose diagnostics.
// /healthz also reports when bypassed says requests are sent uncompressed; the
// Claude Code statusline and the Codex status hook read it to warn the user.
func Operations(ready func(context.Context) error, bypassed func() bool) http.Handler {
	return &operations{ready: ready, bypassed: bypassed}
}

type operations struct {
	ready    func(context.Context) error
	bypassed func() bool
}

func (h *operations) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/healthz" && r.URL.Path != "/readyz" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/healthz" {
		if h.bypassed() {
			_, _ = w.Write([]byte("{\"status\":\"ok\",\"compression\":\"bypassed\"}\n"))
			return
		}
		_, _ = w.Write([]byte("{\"status\":\"ok\"}\n"))
		return
	}
	if h.ready(r.Context()) != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("{\"status\":\"unavailable\"}\n"))
		return
	}
	_, _ = w.Write([]byte("{\"status\":\"ready\"}\n"))
}
