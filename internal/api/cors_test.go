package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAllowOriginsAnswersOnlyListedOrigins(t *testing.T) {
	reached := 0
	handler := AllowOrigins([]string{"https://dashboard.example.test"}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached++
		w.WriteHeader(http.StatusUnauthorized)
	}))
	request := func(method, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/v8/management/models", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if method == http.MethodOptions {
			r.Header.Set("Access-Control-Request-Method", "GET")
			r.Header.Set("Access-Control-Request-Headers", "authorization")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	// A preflight from a listed origin is answered without credentials.
	preflight := request(http.MethodOptions, "https://dashboard.example.test")
	if preflight.Code != http.StatusNoContent || reached != 0 ||
		preflight.Header().Get("Access-Control-Allow-Origin") != "https://dashboard.example.test" ||
		preflight.Header().Get("Access-Control-Allow-Headers") != "Authorization, Content-Type" {
		t.Fatalf("preflight: %d %v reached=%d", preflight.Code, preflight.Header(), reached)
	}
	if preflight.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatal("credentials mode must stay off; the token travels in Authorization")
	}

	// The real request still reaches authentication.
	if got := request(http.MethodGet, "https://dashboard.example.test"); got.Code != http.StatusUnauthorized || reached != 1 ||
		got.Header().Get("Access-Control-Allow-Origin") != "https://dashboard.example.test" || got.Header().Get("Vary") != "Origin" {
		t.Fatalf("listed: %d %v", got.Code, got.Header())
	}

	// Other origins, look-alikes and same-origin requests get no grant.
	for _, origin := range []string{"https://evil.example.test", "https://dashboard.example.test.evil.test", "http://dashboard.example.test", "null", ""} {
		for _, method := range []string{http.MethodGet, http.MethodOptions} {
			if got := request(method, origin); got.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Fatalf("%s %q was granted", method, origin)
			}
		}
	}
}

func TestAllowOriginsWithoutListIsUnchanged(t *testing.T) {
	next := http.NotFoundHandler()
	if handler := AllowOrigins(nil, next); handler == nil {
		t.Fatal("nil handler")
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Origin", "https://dashboard.example.test")
	AllowOrigins(nil, next).ServeHTTP(w, r)
	if len(w.Header().Values("Vary")) != 0 || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("headers = %v", w.Header())
	}
}
