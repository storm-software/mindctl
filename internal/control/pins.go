package control

import (
	"crypto/rand"
	"slices"
	"strings"
)

// PinPath is where agents of threads that are bound to an account reach the
// router, followed by the thread's token.
const PinPath = "/v8/pin/"

// pinURL returns the address that binds an agent's requests to its thread's
// account, or nothing for a thread without one. The caller holds mu.
func (m *Manager) pinURL(t *thread) (string, error) {
	if t.Account == nil {
		return "", nil
	}
	local, ok := loopback(m.listen)
	if !ok || m.usage == nil {
		return "", fail("this machine's router cannot bind the thread to " + t.Account.String())
	}
	if t.pin == "" {
		t.pin = rand.Text()
		m.pins[t.pin] = t.ID
	}
	return "http://" + local + PinPath + t.pin, nil
}

// Pinned returns the account that a pinned request must use, and notes that
// the thread's agent does go through this router.
func (m *Manager) Pinned(token string) (AccountRef, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.threads[m.pins[token]]
	if t == nil || t.Account == nil {
		delete(m.pins, token)
		return AccountRef{}, false
	}
	t.routed = true
	return *t.Account, true
}

// canUse checks that an agent with these settings can be bound to an account.
func (m *Manager) canUse(settings Settings, account AccountRef) error {
	kind, err := m.harness(settings.Harness)
	if err != nil {
		return err
	}
	model := strings.TrimSuffix(settings.Model, "[1m]")
	switch {
	case !kind.Accounts:
		return fail(kind.Name + " cannot be bound to an account; use Claude Code or Codex")
	case model == "" || model == "default" || model == "mindctl-auto":
		return fail("name a model: automatic routing may change accounts")
	case kind.ID == "claude" && !strings.Contains(model, "-"):
		model = "claude-" + model // Claude Code's short names, such as opus.
	}
	if m.usage == nil || !m.usage.Serves(account, model) {
		return fail("account " + account.String() + " cannot use " + settings.Model)
	}
	return nil
}

// UsageAccount is a billing account that a task may check and use.
type UsageAccount struct {
	AccountRef
	// Billing is "api" or "subscription".
	Billing string `json:"billing"`
	Enabled bool   `json:"enabled"`
	// Allowances names the windows its provider has reported.
	Allowances []string `json:"allowances"`
	// Credentials are the IDs that all stand for this account.
	Credentials []string `json:"-"`
}

func (u UsageAccount) is(ref AccountRef) bool {
	return u.Provider == ref.Provider && slices.Contains(u.Credentials, ref.ID)
}
