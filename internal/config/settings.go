package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Settings are what a service that manages several routers may change on this
// one. An omitted setting keeps the value of the configuration file.
//
// Whoever controls that service controls these, so nothing belongs here that
// runs a command, names an address, a file or a credential, or shows or deletes
// what this router stores.
type Settings struct {
	Compression              *bool   `json:"compression,omitempty"`
	ContextManager           *bool   `json:"contextManager,omitempty"`
	ContextManagerCodex      *bool   `json:"contextManagerCodex,omitempty"`
	ContextThresholdTokens   *int64  `json:"contextThresholdTokens,omitempty"`
	ContextReplacementTokens *int64  `json:"contextReplacementTokens,omitempty"`
	ContextSearchTokens      *int64  `json:"contextSearchTokens,omitempty"`
	ContextRetentionHours    *int64  `json:"contextRetentionHours,omitempty"`
	AccountStrategy          *string `json:"accountStrategy,omitempty"`
	SessionAffinity          *bool   `json:"sessionAffinity,omitempty"`
	RequestRetry             *int    `json:"requestRetry,omitempty"`
}

// SyncedSettings is the latest that the managing service sent, as kept in the
// state directory. The configuration file itself is never changed.
type SyncedSettings struct {
	// Revision is the service's name for what it sent. Empty is nothing yet.
	Revision string `json:"revision"`
	// Settings are the ones in force: the previous ones when Error is set.
	Settings Settings `json:"settings"`
	// Error is why this router refused Revision.
	Error string `json:"error,omitempty"`
}

// SettingsStatus is what the managing service is told: which revision is in
// force or was refused, and the value that every setting has on this router.
type SettingsStatus struct {
	Revision string   `json:"revision"`
	Error    string   `json:"error,omitempty"`
	Values   Settings `json:"values"`
}

// Status describes the outcome of ReadSynced.
func (s SyncedSettings) Status(cfg Config) SettingsStatus {
	return SettingsStatus{Revision: s.Revision, Error: s.Error, Values: SettingsOf(cfg)}
}

const (
	maxSettingsBytes = 64 << 10
	maxRetention     = 365 * 24
	maxRetry         = 10
)

// SettingsPath is the file that keeps the synced settings.
func SettingsPath() (string, error) {
	providers, err := ProvidersPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(providers), "settings.json"), nil
}

// ReadSynced reads the configuration file with the synced settings over it. An
// error is about the configuration file alone: synced settings that cannot be
// used never keep a router from starting, so they are left out, and the
// returned SyncedSettings says why.
func ReadSynced(path string) (Config, SyncedSettings, error) {
	cfg, err := Read(path)
	if err != nil {
		return Config{}, SyncedSettings{}, err
	}
	synced, err := ReadSettings()
	if err != nil {
		return cfg, SyncedSettings{Error: err.Error()}, nil
	}
	merged, err := synced.Settings.over(cfg)
	if err != nil {
		synced.Error = err.Error()
		return cfg, synced, nil
	}
	return merged, synced, nil
}

// ReadSettings returns what the managing service sent last, if anything.
func ReadSettings() (SyncedSettings, error) {
	path, err := SettingsPath()
	if err != nil {
		return SyncedSettings{}, err
	}
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return SyncedSettings{}, nil
	}
	if err != nil {
		return SyncedSettings{}, fmt.Errorf("read synced settings: %w", err)
	}
	var synced SyncedSettings
	if err := decodeStrict(body, &synced); err != nil {
		return SyncedSettings{}, fmt.Errorf("decode synced settings: %w", err)
	}
	return synced, nil
}

// SyncSettings keeps what the managing service sent: an object with revision
// and settings. Settings that this router cannot use are refused as a whole,
// and the previous ones stay in force; the result says why. An error means that
// nothing could be kept. A running router picks the change up by itself.
func SyncSettings(configPath string, input io.Reader) (SyncedSettings, error) {
	body, err := io.ReadAll(io.LimitReader(input, maxSettingsBytes+1))
	if err != nil {
		return SyncedSettings{}, fmt.Errorf("read settings: %w", err)
	}
	if len(body) > maxSettingsBytes {
		return SyncedSettings{}, errors.New("the settings are too large")
	}
	var sent struct {
		Revision string          `json:"revision"`
		Settings json.RawMessage `json:"settings"`
	}
	if err := json.Unmarshal(body, &sent); err != nil {
		return SyncedSettings{}, fmt.Errorf("decode settings: %w", err)
	}
	// An unreadable file is replaced: it holds nothing that would be missed.
	current, readErr := ReadSettings()
	if sent.Revision == "" && current.Revision == "" && readErr == nil {
		return current, nil
	}
	cfg, err := Read(configPath)
	if err != nil {
		return SyncedSettings{}, err
	}
	next := SyncedSettings{Revision: sent.Revision}
	refusal := error(nil)
	if len(sent.Settings) > 0 {
		refusal = decodeStrict(sent.Settings, &next.Settings)
		if refusal != nil && strings.Contains(refusal.Error(), "unknown field") {
			refusal = fmt.Errorf("this version of mindctl does not know a setting: %w", refusal)
		}
	}
	if refusal == nil {
		_, refusal = next.Settings.over(cfg)
	}
	if refusal != nil {
		next.Settings, next.Error = current.Settings, refusal.Error()
	}
	encoded, err := json.Marshal(next)
	if err != nil {
		return SyncedSettings{}, fmt.Errorf("encode settings: %w", err)
	}
	if before, err := json.Marshal(current); err == nil && readErr == nil && bytes.Equal(before, encoded) {
		return next, nil
	}
	return next, writeSettings(encoded)
}

// SettingsOf returns the value that each setting has in cfg.
func SettingsOf(cfg Config) Settings {
	limits, accounts := cfg.ContextManager.Limits(), cfg.Routing.Accounts
	strategy := accounts.Strategy
	if strategy == "" {
		strategy = "round-robin"
	}
	return Settings{
		Compression:              new(cfg.Compression.EnabledValue()),
		ContextManager:           new(cfg.ContextManager.EnabledByDefault()),
		ContextManagerCodex:      new(cfg.ContextManager.Codex),
		ContextThresholdTokens:   new(limits.ThresholdTokens),
		ContextReplacementTokens: new(limits.ReplacementTokens),
		ContextSearchTokens:      new(limits.SearchTokens),
		ContextRetentionHours:    new(int64(limits.Retention / time.Hour)),
		AccountStrategy:          new(strategy),
		SessionAffinity:          new(accounts.SessionAffinity),
		RequestRetry:             new(valueOr(accounts.RequestRetry, 3)),
	}
}

// over returns cfg with the settings in place of its own values.
func (s Settings) over(cfg Config) (Config, error) {
	if s.Compression != nil && *s.Compression != cfg.Compression.EnabledValue() {
		// Turning it on from elsewhere never makes it required, which would fail
		// every request of a router that cannot compress.
		cfg.Compression.Enabled = nil
		if !*s.Compression {
			cfg.Compression.Enabled = new(false)
		}
	}
	manager := &cfg.ContextManager
	if s.ContextManager != nil {
		manager.Enabled = s.ContextManager
	}
	if s.ContextManagerCodex != nil {
		manager.Codex = *s.ContextManagerCodex
	}
	if s.ContextThresholdTokens != nil {
		manager.ThresholdTokens = s.ContextThresholdTokens
	}
	if s.ContextReplacementTokens != nil {
		manager.ReplacementTokens = s.ContextReplacementTokens
	}
	if s.ContextSearchTokens != nil {
		manager.SearchTokens = s.ContextSearchTokens
	}
	if hours := s.ContextRetentionHours; hours != nil {
		if *hours < 1 || *hours > maxRetention {
			return cfg, fmt.Errorf("context retention must be from 1 to %d hours", maxRetention)
		}
		manager.Retention = new(time.Duration(*hours) * time.Hour)
	}
	accounts := &cfg.Routing.Accounts
	if s.AccountStrategy != nil {
		accounts.Strategy = *s.AccountStrategy
	}
	if s.SessionAffinity != nil {
		accounts.SessionAffinity = *s.SessionAffinity
	}
	if s.RequestRetry != nil {
		if *s.RequestRetry > maxRetry {
			return cfg, fmt.Errorf("account request retry must be at most %d", maxRetry)
		}
		accounts.RequestRetry = s.RequestRetry
	}
	// Only what the settings touch: the environment that the rest of Validate
	// needs is the router's, and not that of whoever reads this file.
	return cfg, errors.Join(manager.validate(), accounts.validate())
}

func decodeStrict(body []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	return decoder.Decode(value)
}

func writeSettings(body []byte) error {
	path, err := SettingsPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create settings directory: %w", err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".settings-*.json")
	if err != nil {
		return fmt.Errorf("create temporary settings file: %w", err)
	}
	defer os.Remove(temporary.Name())
	_, err = temporary.Write(body)
	if err = errors.Join(err, temporary.Sync(), temporary.Close()); err != nil {
		return fmt.Errorf("write settings file: %w", err)
	}
	if err := os.Rename(temporary.Name(), path); err != nil {
		return fmt.Errorf("replace settings file: %w", err)
	}
	return nil
}
