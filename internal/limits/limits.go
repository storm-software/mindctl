// Package limits reads how much of a subscription's allowance is used from the
// headers Claude and ChatGPT send with every response.
package limits

import (
	"encoding/json"
	"errors"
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

// FromUsage returns the windows in an answer of the usage endpoints that Codex
// and Claude Code read. A null or missing window is skipped.
func FromUsage(body []byte) ([]Window, error) {
	type codex struct {
		Used    *float64 `json:"used_percent"`
		Seconds int64    `json:"limit_window_seconds"`
		Resets  int64    `json:"reset_at"`
	}
	type claude struct {
		Used   *float64  `json:"utilization"` // in percent, unlike in the headers
		Resets time.Time `json:"resets_at"`
	}
	var usage struct {
		RateLimit struct {
			Primary   codex `json:"primary_window"`
			Secondary codex `json:"secondary_window"`
		} `json:"rate_limit"`
		FiveHour       claude `json:"five_hour"`
		SevenDay       claude `json:"seven_day"`
		SevenDayOpus   claude `json:"seven_day_opus"`
		SevenDaySonnet claude `json:"seven_day_sonnet"`
	}
	if err := json.Unmarshal(body, &usage); err != nil {
		return nil, errors.New("the usage answer has an unknown format")
	}
	var windows []Window
	add := func(name string, used *float64, resets time.Time) {
		if used != nil && *used >= 0 && *used < 1e12 {
			windows = append(windows, Window{Name: name, UsedPercent: *used, ResetsAt: resets})
		}
	}
	for _, window := range []codex{usage.RateLimit.Primary, usage.RateLimit.Secondary} {
		if window.Seconds >= 60 && window.Resets > 0 {
			add(length(window.Seconds/60), window.Used, time.Unix(window.Resets, 0).UTC())
		}
	}
	add("5h", usage.FiveHour.Used, usage.FiveHour.Resets.UTC())
	add("7d", usage.SevenDay.Used, usage.SevenDay.Resets.UTC())
	add("7d_opus", usage.SevenDayOpus.Used, usage.SevenDayOpus.Resets.UTC())
	add("7d_sonnet", usage.SevenDaySonnet.Used, usage.SevenDaySonnet.Resets.UTC())
	if len(windows) == 0 {
		return nil, errors.New("the usage answer names no allowance")
	}
	return windows, nil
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

// Length returns how long the window with a name such as "5h" or "7d_opus" is.
func Length(name string) (time.Duration, bool) {
	name, _, _ = strings.Cut(name, "_")
	if name == "" {
		return 0, false
	}
	unit := map[byte]time.Duration{'d': 24 * time.Hour, 'h': time.Hour, 'm': time.Minute}[name[len(name)-1]]
	count, err := strconv.ParseUint(name[:len(name)-1], 10, 16)
	return time.Duration(count) * unit, err == nil && count > 0 && unit > 0
}
