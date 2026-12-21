package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDashboardServeRejectsUnsafeSettings(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"dashboard", "serve"}, "--router-url"},
		{[]string{"dashboard", "serve", "--router-url", "http://router.example.test"}, "https"},
		{[]string{"dashboard", "serve", "--router-url", "https://router.example.test/api"}, "origin"},
		{[]string{"dashboard", "serve", "--router-url", "https://router.example.test", "--listen", ":8090"}, "--tls-cert"},
		{[]string{"dashboard", "serve", "--router-url", "https://router.example.test", "--listen", "0.0.0.0:8090", "--tls-cert", "cert.pem"}, "together"},
	} {
		if _, err := runSetupCommand(t, "", test.args...); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%v: err = %v, want %q", test.args, err, test.want)
		}
	}
}

func TestDashboardHostServesRemoteDashboard(t *testing.T) {
	handler := dashboardHost("https://router.example.test")
	for path, want := range map[string]int{
		"/":                      http.StatusFound,
		"/dashboard/":            http.StatusOK,
		"/dashboard/config.json": http.StatusOK,
		"/v8/management/models":  http.StatusNotFound,
		"/dashboard/oidc":        http.StatusNotFound,
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != want {
			t.Errorf("%s: status = %d, want %d", path, recorder.Code, want)
		}
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/dashboard/config.json", nil))
	if !strings.Contains(recorder.Body.String(), `"routerUrl":"https://router.example.test"`) {
		t.Fatalf("config.json = %s", recorder.Body)
	}
}
