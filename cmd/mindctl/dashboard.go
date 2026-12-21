package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	"github.com/storm-software/mindctl/internal/api"
	"github.com/storm-software/mindctl/internal/config"
)

func newDashboardCommand(ctx context.Context, stderr io.Writer) *cobra.Command {
	dashboard := &cobra.Command{
		Use:   "dashboard",
		Short: "Host the management dashboard apart from the router",
	}

	var routerURL, listen, certFile, keyFile string
	var allowHTTP bool
	serve := &cobra.Command{
		Use:   "serve",
		Short: "Serve the dashboard for a router on another host",
		Long: `Serve the management dashboard from this machine for a router elsewhere.

The browser calls the router directly, so the router must be reachable from
it over HTTPS and list this dashboard's origin, as the browser sees it, in
management.allowed_origins. People sign in with the router's management token
or its management.oidc issuer, which must accept this dashboard's
/dashboard/ URL as a redirect URI.`,
		Example: `  mindctl dashboard serve --router-url https://router.example.com
  mindctl dashboard serve --router-url https://router.example.com --listen :8443 --tls-cert cert.pem --tls-key key.pem`,
		Args: noArgs("unexpected arguments for dashboard serve"),
		RunE: func(_ *cobra.Command, _ []string) error {
			if routerURL == "" {
				return errors.New("--router-url is required")
			}
			router, err := config.ParseOrigin(routerURL)
			if err != nil {
				return fmt.Errorf("--router-url: %w", err)
			}
			if (certFile == "") != (keyFile == "") {
				return errors.New("--tls-cert and --tls-key must be set together")
			}
			host, _, err := net.SplitHostPort(listen)
			if err != nil {
				return fmt.Errorf("--listen: %w", err)
			}
			// The page receives the management token, so anything able to
			// alter it in transit could take the token.
			if certFile == "" && !allowHTTP && !loopback(host) {
				return errors.New("serving beyond loopback needs --tls-cert and --tls-key, or --allow-http behind an HTTPS reverse proxy")
			}

			listener, err := net.Listen("tcp", listen)
			if err != nil {
				return err
			}
			scheme := "http"
			if certFile != "" {
				certificate, err := tls.LoadX509KeyPair(certFile, keyFile)
				if err != nil {
					_ = listener.Close()
					return fmt.Errorf("load TLS certificate: %w", err)
				}
				listener = tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12})
				scheme = "https"
			}

			logger := log.New(stderr, "mindctl: ", 0)
			logger.Printf("dashboard on %s://%s/dashboard/ for router %s", scheme, listener.Addr(), router)
			logger.Printf("the router must list this dashboard's origin in management.allowed_origins")
			server := &http.Server{
				Handler: dashboardHost(router), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute,
				ErrorLog: log.New(io.Discard, "", 0),
			}
			return serve(ctx, server, listener, 5*time.Second)
		},
	}
	serve.Flags().StringVar(&routerURL, "router-url", "", "origin of the router to manage, such as https://router.example.com")
	serve.Flags().StringVar(&listen, "listen", "127.0.0.1:8090", "address to serve the dashboard on")
	serve.Flags().StringVar(&certFile, "tls-cert", "", "TLS certificate file (PEM)")
	serve.Flags().StringVar(&keyFile, "tls-key", "", "TLS private key file (PEM)")
	serve.Flags().BoolVar(&allowHTTP, "allow-http", false, "serve plain HTTP beyond loopback, for use behind an HTTPS reverse proxy")
	dashboard.AddCommand(serve)

	return dashboard
}

// dashboardHost serves only the dashboard: no management API, no sign-in
// endpoints and no proxying. The page reaches router through CORS.
func dashboardHost(router string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/dashboard/", api.Dashboard(nil, router))
	mux.Handle("/{$}", http.RedirectHandler("/dashboard/", http.StatusFound))
	return mux
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
