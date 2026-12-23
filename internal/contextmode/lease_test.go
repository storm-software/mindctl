package contextmode

import (
	"errors"
	"testing"
	"time"
)

func TestLeaseExpiresAndKeepsItsSession(t *testing.T) {
	const token = "AAAAAAAAAAAAAAAAAAAAAAAAAA"
	leases := NewLeases()
	now := time.Now()
	leases.now = func() time.Time { return now }
	if err := leases.Bind("client", token, "workspace"); err != nil {
		t.Fatal(err)
	}
	first, ok := leases.Scope("client", token)
	if !ok || first.Session == token {
		t.Fatalf("scope = %+v, %v", first, ok)
	}
	now = now.Add(LeaseTTL)
	if _, ok := leases.Scope("client", token); ok {
		t.Fatal("expired lease is live")
	}
	// Binding again, as after a gateway restart, reaches the same sources.
	if err := leases.Bind("client", token, "workspace"); err != nil {
		t.Fatal(err)
	}
	if again, _ := leases.Scope("client", token); again != first {
		t.Fatalf("rebound scope = %+v, want %+v", again, first)
	}
	if err := leases.Bind("client", "short", "workspace"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("guessable token error = %v", err)
	}
}
