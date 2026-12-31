package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/config"
	"gopkg.in/yaml.v3"
)

func TestSyncedSettingsApplyWithoutARestart(t *testing.T) {
	previous := settingsInterval
	settingsInterval = 5 * time.Millisecond
	t.Cleanup(func() { settingsInterval = previous })
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfg, env := fixture(t)
	env["TEST_MANAGEMENT_TOKEN"] = "management-secret"
	cfg.Management = config.ManagementConfig{Enabled: true, TokenEnv: "TEST_MANAGEMENT_TOKEN", Control: config.ControlConfig{Enabled: true}}
	body, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	app, err := newWithLookup(t.Context(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close() })
	changes := make(chan config.SyncedSettings, 10)
	app.WatchSettings(path, config.SyncedSettings{}, func(_ config.Config, synced config.SyncedSettings) { changes <- synced })

	send := func(token, body string) (int, string) {
		request := httptest.NewRequest("POST", "/v8/management/control/settings", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		app.Handler().ServeHTTP(response, request)
		return response.Code, response.Body.String()
	}
	heard := func() config.SyncedSettings {
		select {
		case synced := <-changes:
			return synced
		case <-time.After(5 * time.Second):
			t.Fatal("the change was not applied")
			return config.SyncedSettings{}
		}
	}

	if code, _ := send("wrong", `{"revision":"r0","settings":{}}`); code != http.StatusUnauthorized {
		t.Fatalf("without the token: %d", code)
	}
	if !app.contexts.Enabled("client") {
		t.Fatal("the context manager is off before anything was sent")
	}
	if code, answer := send("management-secret", `{"revision":"r1","settings":{"contextManager":false}}`); code != http.StatusOK || !strings.Contains(answer, `"revision":"r1"`) || !strings.Contains(answer, `"contextManager":false`) {
		t.Fatalf("answer: %d %s", code, answer)
	}
	if synced := heard(); synced.Revision != "r1" || app.contexts.Enabled("client") {
		t.Fatalf("synced = %+v", synced)
	}
	if code, answer := send("management-secret", `{"revision":"r2","settings":{"contextManager":true,"requestRetry":99}}`); code != http.StatusOK || !strings.Contains(answer, `"error":`) {
		t.Fatalf("answer: %d %s", code, answer)
	}
	if synced := heard(); synced.Error == "" || app.contexts.Enabled("client") {
		t.Fatalf("synced = %+v", synced)
	}
	if code, _ := send("management-secret", `{"revision":"r3","settings":{}}`); code != http.StatusOK {
		t.Fatal(code)
	}
	if synced := heard(); synced.Error != "" || !app.contexts.Enabled("client") {
		t.Fatalf("synced = %+v", synced)
	}
	select {
	case synced := <-changes:
		t.Fatalf("applied again without a change: %+v", synced)
	case <-time.After(50 * time.Millisecond):
	}
}
