package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/storm-software/mindctl/internal/control"
)

// Agent serves `mindctl thread`, with which an agent starts and follows
// workers. The token that harness control gave the agent says which thread
// calls, and reaches that thread's workers only.
func Agent(manager *control.Manager) http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, action func(parent string, r *http.Request, decode func(any) error) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			parent, ok := manager.AgentThread(token)
			if !ok {
				WriteError(w, ErrUnauthorized)
				return
			}
			result, err := action(parent, r, func(value any) error {
				body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
				if err != nil || json.Unmarshal(body, value) != nil {
					return &control.Error{Message: "the request body is not valid JSON"}
				}
				return nil
			})
			switch {
			case err != nil:
				WriteError(w, err)
			case result == nil:
				w.WriteHeader(http.StatusNoContent)
			default:
				writeJSON(w, http.StatusOK, result)
			}
		})
	}
	handle("POST /v8/agent/threads", func(parent string, _ *http.Request, decode func(any) error) (any, error) {
		var request control.NewWorker
		if err := decode(&request); err != nil {
			return nil, err
		}
		return manager.StartWorker(parent, request)
	})
	handle("GET /v8/agent/threads", func(parent string, _ *http.Request, _ func(any) error) (any, error) {
		workers, err := manager.Workers(parent)
		return map[string]any{"threads": workers}, err
	})
	handle("GET /v8/agent/threads/{id}", func(parent string, r *http.Request, _ func(any) error) (any, error) {
		return manager.Worker(parent, r.PathValue("id"))
	})
	handle("POST /v8/agent/threads/{id}/messages", func(parent string, r *http.Request, decode func(any) error) (any, error) {
		var request struct{ Text string }
		if err := decode(&request); err != nil {
			return nil, err
		}
		return nil, manager.TellWorker(parent, r.PathValue("id"), request.Text)
	})
	return mux
}
