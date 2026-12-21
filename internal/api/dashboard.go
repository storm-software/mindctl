package api

import (
	"bytes"
	"crypto/rand"
	"embed"
	"encoding/base64"
	"io/fs"
	"net/http"
	"time"
)

// dashboard holds a fallback page and, once `nx run dashboard:build` has
// run, the built client in dashboard/dist. Dot-directories such as the Vite
// manifest are not embedded.
//
//go:embed dashboard
var dashboardFiles embed.FS

// nonceMeta is replaced in the page with a per-response nonce. The built
// client hands it to Tamagui, whose runtime style element needs it under the
// policy below.
const nonceMeta = "__CSP_NONCE__"

func dashboardBuilt() bool {
	_, err := fs.Stat(dashboardFiles, "dashboard/dist/index.html")
	return err == nil
}

func dashboardAssets() fs.FS {
	dir := "dashboard"
	if dashboardBuilt() {
		dir = "dashboard/dist"
	}
	files, _ := fs.Sub(dashboardFiles, dir)
	return files
}

// Dashboard serves the management web client under /dashboard/. The page is
// static; it calls the management API with the token the viewer enters or,
// when signIn is set, with an access token from that issuer.
//
// router is empty when the router serves its own dashboard. Otherwise it is
// the origin of the router the page manages from another host: the page reads
// it from config.json and may connect only to it. That router must list this
// dashboard's origin in management.allowed_origins.
func Dashboard(signIn *OIDC, router string) http.Handler {
	files := dashboardAssets()
	page, _ := fs.ReadFile(files, "index.html")
	static := http.StripPrefix("/dashboard/", http.FileServerFS(files))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		nonce := ""
		if r.URL.Path == "/dashboard/" {
			nonce = newNonce()
		}
		header.Set("Content-Security-Policy", dashboardPolicy(nonce, router))
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Cache-Control", "no-cache")
		switch {
		case signIn != nil && r.URL.Path == "/dashboard/oidc" && r.Method == http.MethodGet:
			signIn.serveSignIn(w, r)
		case signIn != nil && r.URL.Path == "/dashboard/oidc/token" && r.Method == http.MethodPost:
			signIn.exchange(w, r)
		case router != "" && r.URL.Path == "/dashboard/config.json":
			header.Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, map[string]string{"routerUrl": router})
		case nonce != "":
			header.Set("Content-Type", "text/html; charset=utf-8")
			http.ServeContent(w, r, "index.html", time.Time{},
				bytes.NewReader(bytes.ReplaceAll(page, []byte(nonceMeta), []byte(nonce))))
		default:
			static.ServeHTTP(w, r)
		}
	})
}

func dashboardPolicy(nonce, router string) string {
	style := "style-src 'self'"
	if nonce != "" {
		style += " 'nonce-" + nonce + "'"
	}
	connect := "connect-src 'self'"
	if router != "" {
		connect += " " + router
	}
	return "default-src 'none'; script-src 'self'; " + style + "; " + connect + "; " +
		"img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
}

func newNonce() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}
