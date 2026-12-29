package app

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/limits"
	"github.com/storm-software/mindctl/internal/provider/cursoragent"
)

// cursorUsageInterval is how often Cursor is asked. Most use of a plan is in
// Cursor itself, so no request through this gateway would tell.
const cursorUsageInterval = 5 * time.Minute

// cursorUsage records how much of the configured Cursor plan is used.
type cursorUsage struct {
	provider string
	read     func(context.Context) ([]limits.Window, error) // nil when off
	stop     context.CancelFunc
	done     chan struct{}
}

func newCursorUsage(cfg config.Config, client *http.Client, getenv func(string) (string, bool)) cursorUsage {
	if !slices.Contains(cfg.Management.Control.UsageSources, config.UsageSourceCursor) {
		return cursorUsage{}
	}
	for _, provider := range cfg.Providers {
		if key, _ := getenv(provider.APIKeyEnv); provider.Protocol == config.ProtocolCursorAgent && key != "" {
			account := cursoragent.NewAccount("", key, client)
			return cursorUsage{provider: provider.ID, read: account.Usage}
		}
	}
	return cursorUsage{}
}

// RunCursorUsage keeps the recorded use of the Cursor plan current until Close.
// It does nothing unless usage_sources names cursor.
func (a *App) RunCursorUsage(logf func(string, ...any)) {
	usage := &a.cursorUsage
	if usage.read == nil || usage.stop != nil {
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	usage.stop, usage.done = stop, make(chan struct{})
	go func() {
		defer close(usage.done)
		ticker := time.NewTicker(cursorUsageInterval)
		defer ticker.Stop()
		for last := ""; ; {
			problem := ""
			if err := a.recordCursorUsage(ctx); err != nil {
				problem = err.Error()
			}
			// Once, not each time: it can last for days.
			if problem != last && problem != "" && ctx.Err() == nil {
				logf("cannot read how much of the Cursor plan is used: %s", problem)
			}
			last = problem
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (a *App) recordCursorUsage(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// From before the request, because the answer may not include later usage.
	now := time.Now()
	windows, err := a.cursorUsage.read(ctx)
	if err != nil {
		return err
	}
	return a.store.RecordLimits(ctx, a.cursorUsage.provider, "config:"+a.cursorUsage.provider, windows, now)
}
