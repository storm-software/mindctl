package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/storm-software/mindctl/internal/a2a"
	"github.com/storm-software/mindctl/internal/control"
)

// Agent serves `mindctl thread` over A2A to the agents that mindctl started.
// The token that harness control gave an agent says which thread calls. It
// reaches that thread's workers, or every thread with management.control.a2a.
func Agent(manager *control.Manager) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		caller, ok := manager.AgentThread(token)
		if !ok {
			WriteError(w, ErrUnauthorized)
			return
		}
		a2a.Handler(manager.A2A(caller, scheme(r)+"://"+r.Host+r.URL.Path)).ServeHTTP(w, r)
	})
}

// agentHeader says which agent calls when a router passes a call on to a
// machine that is paired with it.
const agentHeader = "X-Mindctl-Agent"

var errDevicesOff = &control.Error{Message: "agents reach no other machine; the user can allow it with management.control.a2a.devices"}

// AgentOn serves `mindctl thread --device` to the agents that mindctl
// started: it passes their A2A calls on to a paired machine.
func (m *Management) AgentOn() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		caller, ok := m.Control.AgentThread(token)
		if !ok {
			WriteError(w, ErrUnauthorized)
			return
		}
		if !m.Config.Management.Control.A2A.Devices {
			WriteError(w, errDevicesOff)
			return
		}
		device, err := m.Control.FindDevice(r.PathValue("device"))
		if err != nil {
			WriteError(w, err)
			return
		}
		agent, err := m.Control.AgentHere(caller)
		if err != nil {
			WriteError(w, err)
			return
		}
		about, err := json.Marshal(agent)
		if err != nil {
			WriteError(w, err)
			return
		}
		r.Header.Set(agentHeader, url.QueryEscape(string(about))) // A title may have any character.
		m.forward(w, r, device, []string{agentRoute})
	})
}

// agentRoute is where a machine serves the agents of the router it joined. It
// is not the route for management access, so that a machine with an older
// mindctl refuses an agent, and does not take it for the user.
const agentRoute = "agent"

// serveRemoteAgent answers an agent on the router that this machine joined.
func (m *Management) serveRemoteAgent(w http.ResponseWriter, r *http.Request) {
	var from control.RemoteAgent
	about, err := url.QueryUnescape(r.Header.Get(agentHeader))
	if err != nil || json.Unmarshal([]byte(about), &from) != nil {
		from = control.RemoteAgent{} // It is refused.
	}
	agent, err := m.Control.A2AFrom(from, scheme(r)+"://"+r.Host+r.URL.Path)
	if err != nil {
		WriteError(w, err)
		return
	}
	a2a.Handler(agent).ServeHTTP(w, r)
}

// AgentCard serves the public agent card. It says where the agent is and how
// to authenticate, and nothing about this machine.
func AgentCard(manager *control.Manager) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		card, err := json.Marshal(manager.A2A("", scheme(r)+"://"+r.Host+controlPath+"a2a").Card(false))
		if err != nil {
			WriteError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "private, max-age=300") // It depends on the address used.
		w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(card)))
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(card))
	})
}

// scheme is how a client reached this router, also through a proxy.
func scheme(r *http.Request) string {
	if proto := r.Header.Get("X-Forwarded-Proto"); proto == "https" || r.TLS != nil {
		return "https"
	}
	return "http"
}

// a2aURL is the address that a client uses for A2A. A paired machine is
// reached through its router, which says how the client reached that.
func a2aURL(r *http.Request) string {
	if relayed(r) {
		return scheme(r) + "://" + r.Header.Get("X-Forwarded-Host") + controlPath + "on/" + r.Host + "/a2a"
	}
	return scheme(r) + "://" + r.Host + controlPath + "a2a"
}
