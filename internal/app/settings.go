package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/storm-software/mindctl/internal/compression"
	"github.com/storm-software/mindctl/internal/config"
)

// settingsInterval is how often a running router looks for synced settings,
// which another process may write.
var settingsInterval = 5 * time.Second

type settingsWatch struct {
	configPath string
	stop       context.CancelFunc
	done       chan struct{}
}

type compressionState struct {
	required bool
	err      error
}

// WatchSettings applies the settings that config.SyncSettings keeps when they
// change, without a restart: running requests and agents carry on. applied is
// what was in force when the router started; changed hears of each change.
// Call it at most once, before the router serves requests.
func (a *App) WatchSettings(configPath string, applied config.SyncedSettings, changed func(config.Config, config.SyncedSettings)) {
	ctx, stop := context.WithCancel(context.Background())
	a.settings = settingsWatch{configPath: configPath, stop: stop, done: make(chan struct{})}
	go func() {
		defer close(a.settings.done)
		ticker := time.NewTicker(settingsInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			latest, err := config.ReadSettings()
			if err != nil || reflect.DeepEqual(latest, applied) {
				continue
			}
			cfg, synced, err := config.ReadSynced(configPath)
			if err != nil {
				continue // The configuration file is being replaced, or broken.
			}
			applied = latest
			a.contexts.Configure(cfg.ContextManager)
			a.pool.Configure(accountSettings(cfg.Routing.Accounts))
			a.configureCompression(ctx, cfg.Compression)
			changed(cfg, synced)
		}
	}()
}

func (a *App) syncSettings(input io.Reader) (config.SettingsStatus, error) {
	path := a.settings.configPath
	if path == "" {
		return config.SettingsStatus{}, errors.New("this router has no configuration file to sync settings with")
	}
	if _, err := config.SyncSettings(path, input); err != nil {
		return config.SettingsStatus{}, err
	}
	cfg, synced, err := config.ReadSynced(path)
	return synced.Status(cfg), err
}

// configureCompression starts compression the first time that it is wanted,
// which can take a minute. ctx is the life of what it starts. Turned off later,
// the runtime stays, idle, for the next time.
func (a *App) configureCompression(ctx context.Context, cfg config.CompressionConfig) {
	state := &compressionState{required: cfg.Required()}
	if cfg.EnabledValue() {
		if a.compressionManager == nil {
			cacheDir, err := os.UserCacheDir()
			if err != nil {
				cacheDir = os.TempDir()
			}
			provisioner := compression.NewProvisioner(filepath.Join(cacheDir, "mindctl"), a.httpClient, nil)
			a.compressionManager = compression.NewManager(cfg, provisioner, a.httpClient, compression.NewExecRunner())
		}
		// A failed start is sticky. Requests are then sent uncompressed, or fail
		// with compression_unavailable when compression is required.
		state.err = a.compressionManager.Start(ctx)
		if state.err != nil && a.debugTrace != nil {
			a.debugTrace.Logger().Debug("compression.start.failed", "error", state.err.Error())
		}
		a.executor.SetCompressionOptional(!state.required)
		a.executor.SetCompressor(a.compressionManager)
	} else {
		a.executor.SetCompressor(nil)
	}
	a.compression.Store(state)
}
