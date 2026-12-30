package control

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// LocalDevice is the ID of the machine that runs this router.
	LocalDevice = "local"

	pairingTime = 10 * time.Minute
	// connectTime is how long a machine that was just paired or let back in
	// counts as connecting. It covers the longest wait between its attempts.
	connectTime = 45 * time.Second
	pingEvery   = 20 * time.Second
	pingTimeout = 15 * time.Second
	helloPath   = "/hello"
)

// Device is another machine whose threads this router controls. The machine
// opens the connection, so it can be behind a firewall.
type Device struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Token is the hash of the secret the machine connects with.
	Token     []byte    `json:"token"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"createdAt"`
	// SSH is the destination of a server that was set up over SSH. Port is
	// the port on it that leads to this router through an SSH tunnel, or
	// zero for a server that reaches the router itself.
	SSH  string `json:"ssh,omitempty"`
	Port int    `json:"port,omitempty"`
}

// DeviceView is a machine as clients see it.
type DeviceView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Status is online, connecting or offline.
	Status string `json:"status"`
	Relay  bool   `json:"relay"`
	// SSH is the destination of a server that was set up over SSH.
	SSH string `json:"ssh,omitempty"`
}

// serverPairing is the code of a server that is being set up over SSH, and
// the machine that joined with it.
type serverPairing struct {
	Pairing
	ssh    string
	port   int
	device string
}

// Pairing is a code that lets one machine join.
type Pairing struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expiresAt"`
}

var (
	errNoDevice = &Error{NotFound: true, Message: "machine not found"}
	errPairing  = fail("that pairing code is wrong or has expired")
	// ErrDeviceRefused is for a machine that was removed or never paired.
	ErrDeviceRefused = fail("this machine is not paired with the router; join again with a new code")
	// ErrDevicePaused is for a machine that was disconnected in the dashboard.
	ErrDevicePaused = fail("this machine was disconnected in the dashboard")
)

func hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

func plainCode(code string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(code))
}

// StartPairing makes a new code, which replaces the previous one.
func (m *Manager) StartPairing() Pairing {
	text := rand.Text()[:10] // 50 bits, for ten minutes
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pairing = Pairing{Code: text[:5] + "-" + text[5:], ExpiresAt: time.Now().Add(pairingTime).UTC()}
	return m.pairing
}

// Pair trades a code for a machine's ID and the token it connects with.
func (m *Manager) Pair(code, name string) (id, token string, err error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return "", "", fail("the machine needs a name of at most 100 characters")
	}
	m.mu.Lock()
	matches := func(pairing Pairing) bool {
		return pairing.Code != "" && time.Now().Before(pairing.ExpiresAt) &&
			subtle.ConstantTimeCompare([]byte(plainCode(code)), []byte(plainCode(pairing.Code))) == 1
	}
	server := matches(m.setup.Pairing)
	if !(server || matches(m.pairing)) || m.closed {
		m.mu.Unlock()
		return "", "", errPairing
	}
	token = rand.Text() + rand.Text()
	device := &Device{ID: rand.Text(), Name: name, Token: hash(token), Enabled: true, CreatedAt: time.Now().UTC()}
	if server {
		device.SSH, device.Port = m.setup.ssh, m.setup.port
		m.setup.Pairing, m.setup.device = Pairing{}, device.ID
	} else {
		m.pairing = Pairing{}
	}
	m.devices[device.ID] = device
	m.expect(device)
	m.mu.Unlock()
	return device.ID, token, m.flush()
}

// expect shows a machine as connecting for a while. The caller holds mu.
func (m *Manager) expect(device *Device) {
	m.expected[device.ID] = time.Now().Add(connectTime)
	m.touchDevice(device)
	time.AfterFunc(connectTime, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if device := m.devices[device.ID]; device != nil && !m.closed {
			m.publish("", map[string]any{"type": "device", "device": m.deviceView(device)})
		}
	})
}

func (m *Manager) touchDevice(device *Device) {
	m.dirty[document{"device", "", device.ID}] = true
	m.publish("", map[string]any{"type": "device", "device": m.deviceView(device)})
}

func (m *Manager) deviceView(device *Device) DeviceView {
	status := "offline"
	switch {
	case m.links[device.ID] != nil:
		status = "online"
	case device.Enabled && time.Now().Before(m.expected[device.ID]):
		status = "connecting"
	}
	return DeviceView{ID: device.ID, Name: device.Name, Status: status, Relay: true, SSH: device.SSH}
}

func (m *Manager) deviceList() []DeviceView {
	devices := []*Device{}
	for _, device := range m.devices {
		devices = append(devices, device)
	}
	slices.SortFunc(devices, func(a, b *Device) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	views := []DeviceView{{ID: LocalDevice, Name: m.name, Status: "online"}}
	for _, device := range devices {
		views = append(views, m.deviceView(device))
	}
	return views
}

// Devices lists this machine and those that joined it.
func (m *Manager) Devices() []DeviceView {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deviceList()
}

// DeviceChanges are the parts of a machine a client can set.
type DeviceChanges struct {
	Name      *string `json:"name"`
	Connected *bool   `json:"connected"`
}

// UpdateDevice renames a machine, disconnects it, or lets it back in.
func (m *Manager) UpdateDevice(id string, changes DeviceChanges) error {
	m.mu.Lock()
	device := m.devices[id]
	if device == nil {
		m.mu.Unlock()
		return errNoDevice
	}
	if changes.Name != nil {
		if name := strings.TrimSpace(*changes.Name); name != "" && len(name) <= 100 {
			device.Name = name
		}
	}
	var link *Link
	if changes.Connected != nil {
		if device.Enabled = *changes.Connected; device.Enabled {
			m.expect(device)
		} else {
			delete(m.expected, id)
			link = m.links[id]
			m.unlink(id)
		}
		m.tunnel(device)
	}
	m.touchDevice(device)
	m.mu.Unlock()
	link.Close()
	return m.flush()
}

// DeleteDevice removes a machine, which can then no longer connect.
func (m *Manager) DeleteDevice(id string) error {
	m.mu.Lock()
	if m.devices[id] == nil {
		m.mu.Unlock()
		return errNoDevice
	}
	device := m.devices[id]
	link := m.forget(device)
	m.mu.Unlock()
	link.Close()
	if device.SSH != "" {
		m.leave(device.SSH)
	}
	return m.flush()
}

// forget drops a machine and its tunnel, and returns its link for the caller
// to close. The caller holds mu.
func (m *Manager) forget(device *Device) *Link {
	link := m.links[device.ID]
	device.Enabled = false
	m.tunnel(device)
	delete(m.devices, device.ID)
	delete(m.expected, device.ID)
	m.unlink(device.ID)
	m.dirty[document{"device", "", device.ID}] = true
	m.publish("", map[string]any{"type": "deviceDeleted", "id": device.ID})
	return link
}

// AuthorizeDevice checks the token a machine connects with.
func (m *Manager) AuthorizeDevice(id, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	device := m.devices[id]
	if device == nil || subtle.ConstantTimeCompare(device.Token, hash(token)) != 1 {
		return ErrDeviceRefused
	}
	if !device.Enabled {
		return ErrDevicePaused
	}
	return nil
}

// Link is the connection of a machine. It speaks HTTP/2 with the machine as
// the server, so many requests and event streams share it.
type Link struct {
	conn      *watchedConn
	transport *http.Transport
}

// RoundTrip sends a request to the machine.
func (l *Link) RoundTrip(request *http.Request) (*http.Response, error) {
	return l.transport.RoundTrip(request)
}

// Done is closed when the connection ends.
func (l *Link) Done() <-chan struct{} { return l.conn.closed }

// Close ends the connection. It accepts a nil link.
func (l *Link) Close() {
	if l != nil {
		_ = l.conn.Close()
	}
}

// watchedConn reports when it is closed.
type watchedConn struct {
	net.Conn
	once   sync.Once
	closed chan struct{}
}

func watch(conn net.Conn) *watchedConn {
	return &watchedConn{Conn: conn, closed: make(chan struct{})}
}

func (c *watchedConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

// onlyHTTP2 selects HTTP/2 without its own TLS: the tunnel is already secure.
func onlyHTTP2() (*http.Protocols, *http.HTTP2Config) {
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	return protocols, &http.HTTP2Config{SendPingTimeout: pingEvery, PingTimeout: pingTimeout}
}

// Attach serves the connection of an authorized machine until it ends.
func (m *Manager) Attach(ctx context.Context, id string, conn net.Conn) error {
	link := &Link{conn: watch(conn)}
	defer link.Close()
	dial := make(chan net.Conn, 1)
	dial <- link.conn
	protocols, config := onlyHTTP2()
	link.transport = &http.Transport{
		Protocols: protocols, HTTP2: config, DisableCompression: true,
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			select {
			case conn := <-dial:
				return conn, nil
			default:
				return nil, net.ErrClosed
			}
		},
	}
	defer link.transport.CloseIdleConnections()
	// The first request opens the HTTP/2 connection, whose pings then notice
	// a machine that went away.
	hello, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(hello, http.MethodGet, "http://"+id+helloPath, nil)
	if err != nil {
		return err
	}
	response, err := link.RoundTrip(request)
	if err != nil {
		return err
	}
	_ = response.Body.Close()

	m.mu.Lock()
	device := m.devices[id]
	if device == nil || !device.Enabled || m.closed {
		m.mu.Unlock()
		return ErrDevicePaused
	}
	old := m.links[id]
	m.links[id] = link
	delete(m.expected, id)
	m.relink()
	m.touchDevice(device)
	m.mu.Unlock()
	old.Close() // The machine connected anew before the old end was noticed.

	select {
	case <-link.Done():
	case <-ctx.Done():
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.links[id] == link {
		m.unlink(id)
		if device := m.devices[id]; device != nil {
			m.publish("", map[string]any{"type": "device", "device": m.deviceView(device)})
		}
	}
	return nil
}

// unlink forgets a machine's connection. The caller holds mu and closes it.
func (m *Manager) unlink(id string) {
	if m.links[id] != nil {
		delete(m.links, id)
		m.relink()
	}
}

// relink tells those who wait in Links. The caller holds mu.
func (m *Manager) relink() {
	close(m.linked)
	m.linked = make(chan struct{})
}

// Links returns the machines that are connected now, and a channel that is
// closed when that changes.
func (m *Manager) Links() (map[string]*Link, <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	links := make(map[string]*Link, len(m.links))
	for id, link := range m.links {
		links[id] = link
	}
	return links, m.linked
}

// FindDevice returns the ID of the machine with that ID or name. The refusal
// names the machines there are, for an agent that has no other way to know.
func (m *Manager) FindDevice(name string) (string, error) {
	found, names := []string{}, []string{}
	for _, device := range m.Devices() {
		if !device.Relay {
			continue
		}
		if device.ID == name {
			return device.ID, nil
		}
		if strings.EqualFold(device.Name, name) {
			found = append(found, device.ID)
		}
		names = append(names, device.Name)
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return "", fail(fmt.Sprintf("several machines are called %q; give the ID, one of %s", name, strings.Join(found, ", ")))
	case len(names) == 0:
		return "", fail("no machine is paired with this router")
	}
	return "", fail(fmt.Sprintf("no machine is called %q; there is %s", name, strings.Join(names, ", ")))
}

// Link returns the connection of one machine.
func (m *Manager) Link(id string) (*Link, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	device := m.devices[id]
	if device == nil {
		return nil, errNoDevice
	}
	if m.links[id] == nil {
		return nil, fail(device.Name + " is not connected")
	}
	return m.links[id], nil
}
