// Package debugtrace creates the opt-in, content-safe router trace sink.
package debugtrace

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Trace owns one JSONL log file for a gateway process.
type Trace struct {
	file   *os.File
	logger *slog.Logger
	path   string
	bodies atomic.Int64
}

// LogDirectory is the user-cache folder that holds request traces.
func LogDirectory() (string, error) {
	cacheHome, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("resolve user cache directory: %w", err)
	}
	return filepath.Join(cacheHome, "mindctl", "logs"), nil
}

// Open creates a private per-process trace file in the user cache directory.
// A non-empty computerID is added to every event as computer_id.
func Open(computerID string) (*Trace, error) {
	directory, err := LogDirectory()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, fmt.Errorf("create debug log directory: %w", err)
	}
	if err := os.Chmod(directory, 0700); err != nil {
		return nil, fmt.Errorf("secure debug log directory: %w", err)
	}
	name := fmt.Sprintf("mindctl-%s-%d.jsonl", time.Now().UTC().Format("20060102T150405.000000000Z"), os.Getpid())
	path := filepath.Join(directory, name)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, fmt.Errorf("create debug log: %w", err)
	}
	logger := slog.New(slog.NewJSONHandler(file, &slog.HandlerOptions{Level: slog.LevelDebug}))
	if computerID != "" {
		logger = logger.With("computer_id", computerID)
	}
	return &Trace{file: file, logger: logger, path: path}, nil
}

// Logger returns the structured debug logger backed by the trace file.
func (t *Trace) Logger() *slog.Logger { return t.logger }

// Path returns the trace file path.
func (t *Trace) Path() string { return t.path }

// Close flushes and closes the trace file.
func (t *Trace) Close() error { return t.file.Close() }

// SaveBody writes one caller request body to a private file beside the trace
// and returns its path. Bodies hold prompt content, so callers opt in.
func (t *Trace) SaveBody(body []byte) (string, error) {
	directory := strings.TrimSuffix(t.path, ".jsonl") + "-bodies"
	if err := os.MkdirAll(directory, 0700); err != nil {
		return "", fmt.Errorf("create debug body directory: %w", err)
	}
	path := filepath.Join(directory, fmt.Sprintf("%06d.json", t.bodies.Add(1)))
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", fmt.Errorf("create debug body: %w", err)
	}
	_, err = file.Write(body)
	return path, errors.Join(err, file.Close())
}
