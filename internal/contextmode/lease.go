package contextmode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sync"
	"time"
)

const (
	// LeaseTTL is how long a bridge stays bound without renewing.
	LeaseTTL = 2 * time.Minute
	// maxLeases bounds memory held for one client.
	maxLeases = 1024
)

var tokenPattern = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// Binding connects a model request to the live bridge whose retrieval tool it
// advertises. SearchTool is that tool's name as the model sees it.
type Binding struct {
	Scope      Scope
	SearchTool string
	// Scripted is set when the model can call SearchTool only from a script
	// passed to Codex's exec tool.
	Scripted bool
}

type bindingContextKey struct{}

// WithBinding attaches a verified binding to a request context.
func WithBinding(ctx context.Context, binding Binding) context.Context {
	return context.WithValue(ctx, bindingContextKey{}, binding)
}

// BindingFrom returns the verified binding. Without one, tool results must be
// forwarded unchanged because the agent could not retrieve what was removed.
func BindingFrom(ctx context.Context) (Binding, bool) {
	binding, ok := ctx.Value(bindingContextKey{}).(Binding)
	return binding, ok
}

type leaseKey struct{ clientID, session string }

type lease struct {
	workspace string
	expires   time.Time
}

// Leases records the live bridges. A bridge generates its own random token,
// which is the proof that a request comes from the agent the bridge serves:
// clients that share a gateway credential cannot name each other's sessions.
// Leases are in memory, so bridges bind again after a gateway restart; the
// session is derived from the token, so their stored sources stay reachable.
type Leases struct {
	mu     sync.Mutex
	leases map[leaseKey]lease
	now    func() time.Time
}

func NewLeases() *Leases { return &Leases{leases: map[leaseKey]lease{}, now: time.Now} }

func newLeaseKey(clientID, token string) leaseKey {
	sum := sha256.Sum256([]byte("mindctl-context-v1\x00" + token))
	return leaseKey{clientID, hex.EncodeToString(sum[:])}
}

// Bind creates or renews the lease for the client's bridge token.
func (l *Leases) Bind(clientID, token, workspace string) error {
	if clientID == "" || !tokenPattern.MatchString(token) || workspace == "" || len(workspace) > 128 {
		return ErrInvalid
	}
	key := newLeaseKey(clientID, token)
	l.mu.Lock()
	defer l.mu.Unlock()
	now, held := l.now(), 0
	for other, entry := range l.leases {
		if !now.Before(entry.expires) {
			delete(l.leases, other)
		} else if other.clientID == clientID && other != key {
			held++
		}
	}
	if held >= maxLeases {
		return ErrTooManyLeases
	}
	l.leases[key] = lease{workspace: workspace, expires: now.Add(LeaseTTL)}
	return nil
}

// Release revokes the bridge's lease.
func (l *Leases) Release(clientID, token string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.leases, newLeaseKey(clientID, token))
}

// Scope returns the scope of a live lease.
func (l *Leases) Scope(clientID, token string) (Scope, bool) {
	key := newLeaseKey(clientID, token)
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.leases[key]
	if !ok || !l.now().Before(entry.expires) {
		return Scope{}, false
	}
	return Scope{ClientID: clientID, Workspace: entry.workspace, Session: key.session}, true
}
