package api

import (
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/contentcrypto"
	"github.com/storm-software/mindctl/internal/control"
	"github.com/storm-software/mindctl/internal/storage/sqlite"
)

// A machine that joined gets no credentials, and cannot set cookies here.
func TestForwardKeepsCredentialsApart(t *testing.T) {
	keyring, err := contentcrypto.New("k", map[string][]byte{"k": make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(t.Context(), sqlite.Options{Path: filepath.Join(t.TempDir(), "test.db"), Keyring: keyring})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	manager, err := control.New(control.Options{Store: store, Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	id, _, err := manager.Pair(manager.StartPairing().Code, "machine")
	if err != nil {
		t.Fatal(err)
	}

	seen := make(chan *http.Request, 1)
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	machine := &http.Server{Protocols: protocols, ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/hello" {
			seen <- r
		}
		w.Header().Set("Set-Cookie", "session=stolen")
	})}
	go machine.Serve(listener)
	defer machine.Close()
	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	go manager.Attach(t.Context(), id, conn)
	for {
		if _, err := manager.Link(id); err == nil {
			break
		}
		time.Sleep(time.Millisecond)
	}

	request := httptest.NewRequest("GET", controlPath+"on/"+id+"/search?q=a%26b", nil)
	request.Header.Set("Authorization", "Bearer management")
	request.Header.Set("Cookie", "a=b")
	response := httptest.NewRecorder()
	(&Management{Control: manager}).forward(response, request, id, []string{"search"})
	got := <-seen
	if got.Header.Get("Authorization")+got.Header.Get("Cookie") != "" || got.URL.Path != controlPath+"search" || got.URL.Query().Get("q") != "a&b" {
		t.Fatalf("forwarded %v with %v", got.URL, got.Header)
	}
	if response.Code != http.StatusOK || response.Header().Get("Set-Cookie") != "" {
		t.Fatalf("answered %d with %v", response.Code, response.Header())
	}
}
