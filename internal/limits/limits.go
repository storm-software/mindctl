// Package limits reads how much of a subscription's allowance is used from the
// headers Claude and ChatGPT send with every response.
package limits

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Window is one allowance: the share used and when it starts over.
type Window struct {
	// Name is the window's length, such as "5h" or "7d", with a suffix when it
	// covers only some models ("7d_opus").
	Name        string
	UsedPercent float64
	// ResetsAt is zero when the provider didn't say.
	ResetsAt time.Time
}

const claudePrefix = "anthropic-ratelimit-unified-"

// FromHeaders returns the windows a response reports. API-key accounts send
// none, and a header that doesn't parse is skipped.
func FromHeaders(header http.Header) []Window {
	var windows []Window
	for name := range header {
		window, ok := strings.CutPrefix(strings.ToLower(name), claudePrefix)
		if !ok {
			continue
		}
		// Only lengths ("5h", "7d…"): "overage" and "grace-…" aren't allowances.
		if window, ok = strings.CutSuffix(window, "-utilization"); !ok || window == "" || window[0] < '0' || window[0] > '9' {
			continue
		}
		if used, ok := number(header, name); ok {
			windows = append(windows, Window{Name: window, UsedPercent: used * 100, ResetsAt: unix(header, claudePrefix+window+"-reset")})
		}
	}
	for _, slot := range []string{"x-codex-primary-", "x-codex-secondary-"} {
		used, ok := number(header, slot+"used-percent")
		minutes, known := number(header, slot+"window-minutes")
		if ok && known && minutes >= 1 {
			windows = append(windows, Window{Name: length(int64(minutes)), UsedPercent: used, ResetsAt: unix(header, slot+"reset-at")})
		}
	}
	return windows
}

func number(header http.Header, name string) (float64, bool) {
	value, err := strconv.ParseFloat(header.Get(name), 64)
	// Rejects NaN too, which SQLite and JSON can't hold.
	return value, err == nil && value >= 0 && value < 1e12
}

func unix(header http.Header, name string) time.Time {
	seconds, ok := number(header, name)
	if !ok || seconds == 0 {
		return time.Time{}
	}
	return time.Unix(int64(seconds), 0).UTC()
}

func length(minutes int64) string {
	switch {
	case minutes%(24*60) == 0:
		return strconv.FormatInt(minutes/(24*60), 10) + "d"
	case minutes%60 == 0:
		return strconv.FormatInt(minutes/60, 10) + "h"
	default:
		return strconv.FormatInt(minutes, 10) + "m"
	}
}
