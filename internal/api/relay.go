package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/storm-software/mindctl/internal/control"
)

const controlPath = "/v8/management/control/"

type relayedKey struct{}

// relayed reports whether a request came from the router this machine joined.
func relayed(r *http.Request) bool { return r.Context().Value(relayedKey{}) != nil }

// RelayHandler answers the router that this machine joined. It offers harness
// control and nothing else: no accounts, no configuration, and no machines
// that are paired with this one.
func (m *Management) RelayHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, found := strings.CutPrefix(r.URL.Path, controlPath)
		parts := strings.Split(strings.Trim(path, "/"), "/")
		if !found || parts[0] == "on" || parts[0] == "devices" {
			WriteError(w, errNoRoute)
			return
		}
		m.serveControl(w, r.WithContext(context.WithValue(r.Context(), relayedKey{}, true)), parts)
	})
}

// forward passes a request on to a paired machine.
func (m *Management) forward(w http.ResponseWriter, r *http.Request, device string, parts []string) {
	link, err := m.Control.Link(device)
	if relayed(r) {
		err = errNoRoute
	}
	if err != nil {
		WriteError(w, err)
		return
	}
	proxy := &httputil.ReverseProxy{
		Transport: link,
		Rewrite: func(request *httputil.ProxyRequest) {
			request.Out.URL = deviceURL(device, strings.Join(parts, "/"), request.In.URL.RawQuery)
			request.Out.Host = device
			// The machine tells A2A clients the address that they used.
			request.Out.Header.Set("X-Forwarded-Host", request.In.Host)
			request.Out.Header.Set("X-Forwarded-Proto", scheme(request.In))
			// The machine trusts the connection. The viewer's credentials
			// are for this router only.
			for _, name := range []string{"Authorization", "Cookie", "Origin", "Referer"} {
				request.Out.Header.Del(name)
			}
		},
		ModifyResponse: func(response *http.Response) error {
			// The machine must not act as this router in the browser.
			for _, name := range []string{"Set-Cookie", "Clear-Site-Data", "Location"} {
				response.Header.Del(name)
			}
			if parts[0] == agentRoute && response.StatusCode == http.StatusNotFound {
				return &control.Error{Message: "that machine does not take calls from agents; update mindctl there"}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			refused := &control.Error{Message: "the machine did not answer; check that mindctl still runs there"}
			_ = errors.As(err, &refused)
			WriteError(w, refused)
		},
	}
	proxy.ServeHTTP(w, r)
}

// deviceURL escapes nothing twice: path comes decoded from the router.
func deviceURL(device, path, query string) *url.URL {
	return &url.URL{Scheme: "http", Host: device, Path: controlPath + path, RawQuery: query}
}

// followDevices sends the events of every connected machine to out until ctx
// ends. The transcript of thread is included if it is on device.
func (m *Management) followDevices(ctx context.Context, device, thread string, out chan<- []byte) {
	following := map[*control.Link]bool{}
	for {
		links, changed := m.Control.Links()
		for id, link := range links {
			if following[link] {
				continue
			}
			following[link] = true
			own := ""
			if id == device {
				own = thread
			}
			go followDevice(ctx, link, id, own, out)
		}
		for link := range following {
			select {
			case <-link.Done():
				delete(following, link)
			default:
			}
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return
		}
	}
}

func followDevice(ctx context.Context, link *control.Link, id, thread string, out chan<- []byte) {
	send := func(event []byte) bool {
		message, err := json.Marshal(map[string]any{"type": "remote", "device": id, "event": json.RawMessage(event)})
		if err != nil {
			return true // Not JSON, so not an event.
		}
		select {
		case out <- message:
			return true
		case <-ctx.Done():
			return false
		}
	}
	for ctx.Err() == nil {
		err := readDeviceEvents(ctx, link, id, thread, send)
		if errors.Is(err, errThreadGone) {
			gone, _ := json.Marshal(map[string]string{"type": "threadDeleted", "id": thread})
			thread = ""
			if !send(gone) {
				return
			}
			continue
		}
		// The stream ends now and then by itself. The connection may live on.
		select {
		case <-ctx.Done():
			return
		case <-link.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

var errThreadGone = errors.New("the thread is not on that machine")

func readDeviceEvents(ctx context.Context, link *control.Link, id, thread string, send func([]byte) bool) error {
	target := deviceURL(id, "events", url.Values{"thread": {thread}}.Encode())
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return err
	}
	response, err := link.RoundTrip(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound && thread != "" {
		return errThreadGone
	}
	if response.StatusCode != http.StatusOK {
		return errors.New(response.Status)
	}
	reader := bufio.NewReaderSize(response.Body, 64<<10)
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return err
		}
		if event, found := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data: ")); found && !send(event) {
			return ctx.Err()
		}
	}
}

// Relay lets other machines join this router and connect to it. It needs no
// management access: a pairing code or the machine's token says who calls.
func Relay(manager *control.Manager) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+control.RelayPairPath, func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Code, Name string }
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<10))
		if err != nil || json.Unmarshal(body, &request) != nil {
			WriteError(w, &control.Error{Message: "the request body is not valid JSON"})
			return
		}
		id, token, err := manager.Pair(request.Code, request.Name)
		if err != nil {
			WriteError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]string{"id": id, "token": token})
	})
	mux.HandleFunc("GET "+control.RelayConnectPath, func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(control.RelayDeviceHeader)
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if err := manager.AuthorizeDevice(id, token); err != nil {
			WriteError(w, err)
			return
		}
		socket, err := websocket.Accept(w, r, nil)
		if err != nil {
			return // Accept has answered.
		}
		socket.SetReadLimit(-1)
		// Not the request's context, which a hijacked connection outlives.
		ctx := context.WithoutCancel(r.Context())
		_ = manager.Attach(ctx, id, websocket.NetConn(ctx, socket, websocket.MessageBinary))
	})
	return mux
}
