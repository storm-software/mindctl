package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileTokenFollowsRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.key")
	write := func(value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("svc_old\n")
	verifier := NewFileToken("client", path)
	now := time.Now()
	verifier.now = func() time.Time { return now }
	check := func(presented string, want error) {
		t.Helper()
		id, err := verifier.Verify(context.Background(), presented)
		if !errors.Is(err, want) || (want == nil && id != "client") {
			t.Errorf("Verify(%q) = %q, %v; want %v", presented, id, err, want)
		}
	}

	check("", ErrUnauthorized)
	write("svc_new\n")
	check("svc_new", nil)
	check("svc_old", nil)
	check("", ErrUnauthorized)
	now = now.Add(rotatedTokenGrace)
	check("svc_old", ErrUnauthorized)
	check("svc_new", nil)
	write("\n")
	check("svc_new", ErrAuthUnavailable)
	check("", ErrAuthUnavailable)
}
