package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

var assetRef = regexp.MustCompile(`(?:src|href)="([^"]+)"`)

func getDashboard(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	Dashboard(nil, "").ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
	return recorder
}

// The page and every asset it references are served, so a build that embeds
// a page without its assets fails here.
func TestDashboardServesPageAndReferencedAssets(t *testing.T) {
	page := getDashboard(t, "/dashboard/")
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "<html") {
		t.Fatalf("page: status = %d", page.Code)
	}
	refs := 0
	for _, match := range assetRef.FindAllStringSubmatch(page.Body.String(), -1) {
		ref := match[1]
		if strings.HasPrefix(ref, "data:") {
			continue
		}
		// Resolve as a browser does, so relative and absolute references work.
		resolved, err := url.Parse("/dashboard/")
		if err == nil {
			var parsed *url.URL
			if parsed, err = url.Parse(ref); err == nil {
				ref = resolved.ResolveReference(parsed).Path
			}
		}
		if err != nil || !strings.HasPrefix(ref, "/dashboard/") {
			t.Fatalf("asset %q is outside /dashboard/", match[1])
		}
		if asset := getDashboard(t, ref); asset.Code != http.StatusOK || asset.Body.Len() == 0 {
			t.Fatalf("%s: status = %d", ref, asset.Code)
		}
		refs++
	}
	// Without `nx run dashboard:build`, the tracked fallback page says so.
	if refs == 0 && dashboardBuilt() {
		t.Fatal("page references no assets")
	}
	if !dashboardBuilt() && !strings.Contains(page.Body.String(), "not built") {
		t.Fatal("fallback page does not explain the missing build")
	}
}

// Styles may only come from the dashboard's own files or from elements that
// carry this response's nonce; scripts only from its own files.
func TestDashboardPolicyUsesFreshStyleNonce(t *testing.T) {
	nonces := map[string]bool{}
	for range 2 {
		page := getDashboard(t, "/dashboard/")
		policy := page.Header().Get("Content-Security-Policy")
		if !strings.Contains(policy, "script-src 'self';") || strings.Contains(policy, "unsafe") {
			t.Fatalf("policy = %q", policy)
		}
		match := regexp.MustCompile(`style-src 'self' 'nonce-([A-Za-z0-9+/=]{20,})';`).FindStringSubmatch(policy)
		if match == nil {
			t.Fatalf("policy has no style nonce: %q", policy)
		}
		body := page.Body.String()
		if strings.Contains(body, nonceMeta) {
			t.Fatal("nonce placeholder was not replaced")
		}
		if strings.Contains(body, `name="csp-nonce"`) && !strings.Contains(body, `content="`+match[1]+`"`) {
			t.Fatalf("page nonce does not match policy %q", match[1])
		}
		nonces[match[1]] = true
	}
	if len(nonces) != 2 {
		t.Fatal("nonce was reused across responses")
	}
	if asset := getDashboard(t, "/dashboard/missing.js"); asset.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("non-page responses lost their policy")
	}
}

// Release packaging sets MINDCTL_REQUIRE_DASHBOARD=1 so a binary cannot ship
// with the fallback page instead of the built dashboard.
func TestDashboardBuildIsEmbeddedForRelease(t *testing.T) {
	if os.Getenv("MINDCTL_REQUIRE_DASHBOARD") == "" {
		t.Skip("set MINDCTL_REQUIRE_DASHBOARD=1 to require the built dashboard")
	}
	// Vite's manifest lists every file the build produced. Go does not embed
	// the dot directory it lives in, so read it from disk and check that the
	// binary serves each file.
	raw, err := os.ReadFile("dashboard/dist/.vite/manifest.json")
	if err != nil {
		t.Fatalf("dashboard build is missing (%v); run nx run dashboard:build before packaging mindctl", err)
	}
	var manifest map[string]struct {
		File        string
		CSS, Assets []string
	}
	if err := json.Unmarshal(raw, &manifest); err != nil || len(manifest) == 0 {
		t.Fatalf("dashboard manifest is unreadable: %v", err)
	}
	for _, chunk := range manifest {
		for _, file := range append([]string{chunk.File}, append(chunk.CSS, chunk.Assets...)...) {
			if response := getDashboard(t, "/dashboard/"+file); response.Code != http.StatusOK {
				t.Errorf("built file %s is not embedded: %d", file, response.Code)
			}
		}
	}
	if body := getDashboard(t, "/dashboard/").Body.String(); !strings.Contains(body, `name="csp-nonce"`) {
		t.Fatal("embedded page is not the built dashboard")
	}
}

// A dashboard hosted apart from its router learns the router's URL from
// config.json and may only connect to that router.
func TestDashboardForRemoteRouter(t *testing.T) {
	dashboard := Dashboard(nil, "https://router.example.test:8443")
	recorder := httptest.NewRecorder()
	dashboard.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/dashboard/config.json", nil))
	if recorder.Code != http.StatusOK || recorder.Body.String() != `{"routerUrl":"https://router.example.test:8443"}` {
		t.Fatalf("config.json: %d %q", recorder.Code, recorder.Body)
	}
	page := httptest.NewRecorder()
	dashboard.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/dashboard/", nil))
	if policy := page.Header().Get("Content-Security-Policy"); !strings.Contains(policy, "connect-src 'self' https://router.example.test:8443;") {
		t.Fatalf("policy = %q", policy)
	}
	// The router's own dashboard stays same-origin.
	if local := getDashboard(t, "/dashboard/config.json"); local.Code != http.StatusNotFound {
		t.Fatalf("router config.json: %d", local.Code)
	}
}
