package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/coder/websocket"

	"github.com/storm-software/mindctl/internal/config"
)

// Paths of the relay on the router that machines join. Their callers prove
// who they are with a pairing code or a machine's token.
const (
	RelayPairPath    = "/v8/relay/pair"
	RelayConnectPath = "/v8/relay/connect"
	// RelayDeviceHeader carries the ID of the machine that connects.
	RelayDeviceHeader = "X-Mindctl-Device"
)

const (
	relayTimeout = 30 * time.Second
	maxRelayWait = 30 * time.Second // below connectTime
)

// relayPoll is how soon a running mindctl notices that it joined or left.
var relayPoll = 5 * time.Second

// Relay is the router this machine joined.
type Relay struct {
	Router string `json:"router"`
	ID     string `json:"id"`
	Token  string `json:"token"`
}

// RelayPath is where a machine keeps the relay it joined.
func RelayPath(dir string) string { return filepath.Join(dir, "relay.json") }

// ReadRelay returns the relay saved at path. A missing file is os.ErrNotExist.
func ReadRelay(path string) (Relay, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return Relay{}, err
	}
	var relay Relay
	if json.Unmarshal(body, &relay) != nil || relay.Router == "" || relay.ID == "" || relay.Token == "" {
		return Relay{}, fmt.Errorf("%s is damaged; join the router again", path)
	}
	return relay, nil
}

// relayClient returns a client for a router. It never follows a redirect,
// which could take the token elsewhere.
func relayClient(router string) *http.Client {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if u, err := url.Parse(router); err == nil && u.Scheme == "http" && config.IsMeshIP(net.ParseIP(u.Hostname())) {
		client.Transport = meshTransport
	}
	return client
}

// meshTransport carries plain HTTP to a Mesh IP. It uses no proxy, which
// would be reached outside Mesh.
var meshTransport = &http.Transport{DialContext: dialMesh, IdleConnTimeout: relayTimeout}

// dialMesh connects only from a Mesh IP of this machine. While Mesh is off,
// the same address leads into the local network, where whoever answers would
// get the token and could run commands here.
func dialMesh(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := (&net.Dialer{Timeout: relayTimeout}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	if local, ok := conn.LocalAddr().(*net.TCPAddr); !ok || !config.IsMeshIP(local.IP) {
		_ = conn.Close()
		return nil, errors.New("this machine is not connected to Cloudflare Mesh, and plain HTTP is not safe without it")
	}
	return conn, nil
}

// JoinRelay pairs this machine with a router and saves the result at path.
func JoinRelay(ctx context.Context, path, router, code, name string) error {
	body, err := json.Marshal(map[string]string{"code": code, "name": name})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, relayTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, router+RelayPairPath, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := relayClient(router).Do(request)
	if err != nil {
		return fmt.Errorf("reach the router: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return refusal(response)
	}
	relay := Relay{Router: router}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&relay); err != nil || relay.ID == "" || relay.Token == "" {
		return errors.New("the router's answer was not understood; is it a mindctl router?")
	}
	relay.Router = router
	saved, err := json.MarshalIndent(relay, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// Written aside first, so a running mindctl never reads half a file.
	next := path + ".new"
	if err := os.WriteFile(next, append(saved, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(next, path)
}

// refusal turns an error response into its message.
func refusal(response *http.Response) error {
	var body struct{ Error struct{ Message string } }
	if json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&body) == nil && body.Error.Message != "" {
		return errors.New(body.Error.Message)
	}
	return fmt.Errorf("the router answered %s", response.Status)
}

// RunRelay keeps this machine connected to the router it joined, whenever it
// joined one, and serves that router's requests with handler until ctx ends.
func RunRelay(ctx context.Context, path string, handler http.Handler, logf func(string, ...any)) {
	wait, said := time.Second, ""
	say := func(text string) {
		if text != said {
			logf("relay: %s", text)
			said = text
		}
	}
	for ctx.Err() == nil {
		relay, err := ReadRelay(path)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				say(err.Error())
			}
			pause(ctx, relayPoll)
			continue
		}
		began := time.Now()
		err = serveRelay(ctx, path, relay, handler, func() { say("connected to " + relay.Router) })
		if ctx.Err() != nil {
			return
		}
		if time.Since(began) > maxRelayWait {
			wait = time.Second
		}
		say(fmt.Sprintf("not connected to %s: %v", relay.Router, err))
		for end := time.Now().Add(wait); ctx.Err() == nil && time.Now().Before(end); {
			pause(ctx, min(relayPoll, time.Until(end)))
			// A machine that joined again meanwhile connects at once.
			if now, err := ReadRelay(path); err != nil || now != relay {
				wait = 0
				break
			}
		}
		wait = min(max(wait*2, time.Second), maxRelayWait)
	}
}

func pause(ctx context.Context, wait time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(wait):
	}
}

// serveRelay connects once and serves until the connection ends, or until
// this machine leaves the router or joins another.
func serveRelay(ctx context.Context, path string, relay Relay, handler http.Handler, connected func()) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	dialing, dialed := context.WithTimeout(ctx, relayTimeout)
	defer dialed()
	header := http.Header{}
	header.Set("Authorization", "Bearer "+relay.Token)
	header.Set(RelayDeviceHeader, relay.ID)
	socket, response, err := websocket.Dial(dialing, relay.Router+RelayConnectPath, &websocket.DialOptions{
		HTTPHeader: header, HTTPClient: relayClient(relay.Router),
	})
	if err != nil {
		if response != nil && response.StatusCode >= 400 && response.Body != nil {
			return refusal(response)
		}
		return err
	}
	socket.SetReadLimit(-1)
	conn := watch(websocket.NetConn(ctx, socket, websocket.MessageBinary))
	defer conn.Close()

	protocols, config := onlyHTTP2()
	server := &http.Server{
		Protocols: protocols, HTTP2: config, ReadHeaderTimeout: relayTimeout, ErrorLog: log.New(io.Discard, "", 0),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == helloPath {
				connected()
				w.WriteHeader(http.StatusNoContent)
				return
			}
			handler.ServeHTTP(w, r)
		}),
	}
	go func() {
		defer server.Close()
		ticker := time.NewTicker(relayPoll)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-conn.closed:
				return
			case <-ticker.C:
				if now, err := ReadRelay(path); err != nil || now != relay {
					return
				}
			}
		}
	}()
	_ = server.Serve(&singleListener{conn: conn})
	return errors.New("the connection ended")
}

// singleListener hands out one connection, and ends with it.
type singleListener struct {
	conn  *watchedConn
	given bool
}

func (l *singleListener) Accept() (net.Conn, error) {
	if !l.given {
		l.given = true
		return l.conn, nil
	}
	<-l.conn.closed
	return nil, net.ErrClosed
}

func (l *singleListener) Close() error   { return l.conn.Close() }
func (l *singleListener) Addr() net.Addr { return l.conn.LocalAddr() }
