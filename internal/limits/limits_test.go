package limits

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFromHeaders(t *testing.T) {
	reset := time.Unix(1798100000, 0).UTC()
	for name, test := range map[string]struct {
		headers map[string]string
		want    []Window
	}{
		"claude": {map[string]string{
			"anthropic-ratelimit-unified-status":               "allowed",
			"anthropic-ratelimit-unified-reset":                "1798100000",
			"anthropic-ratelimit-unified-5h-utilization":       "0.25",
			"anthropic-ratelimit-unified-5h-reset":             "1798100000",
			"anthropic-ratelimit-unified-7d_opus-utilization":  "1.5",
			"anthropic-ratelimit-unified-overage-utilization":  "0.5",
			"anthropic-ratelimit-unified-grace-5h-utilization": "0.5",
		}, []Window{{"5h", 25, reset}, {"7d_opus", 150, time.Time{}}}},
		"codex": {map[string]string{
			"x-codex-primary-used-percent":     "12.5",
			"x-codex-primary-window-minutes":   "300",
			"x-codex-primary-reset-at":         "1798100000",
			"x-codex-secondary-used-percent":   "40",
			"x-codex-secondary-window-minutes": "10080",
		}, []Window{{"5h", 12.5, reset}, {"7d", 40, time.Time{}}}},
		"api key":   {map[string]string{"anthropic-ratelimit-requests-remaining": "10"}, nil},
		"malformed": {map[string]string{"anthropic-ratelimit-unified-5h-utilization": "NaN", "x-codex-primary-used-percent": "1"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			header := http.Header{}
			for key, value := range test.headers {
				header.Set(key, value)
			}
			got := FromHeaders(header)
			slices.SortFunc(got, func(a, b Window) int { return strings.Compare(a.Name, b.Name) })
			if !slices.Equal(got, test.want) {
				t.Fatalf("got %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestLength(t *testing.T) {
	for name, want := range map[string]time.Duration{
		"5h": 5 * time.Hour, "7d": 7 * 24 * time.Hour, "7d_opus": 7 * 24 * time.Hour, "90m": 90 * time.Minute,
		"": 0, "d": 0, "0d": 0, "7": 0, "7w": 0, "-7d": 0, "billing": 0, "99999999d": 0,
	} {
		if got, ok := Length(name); ok != (want > 0) || ok && got != want {
			t.Errorf("%q: %v, %v", name, got, ok)
		}
	}
}

func TestFromUsage(t *testing.T) {
	reset := time.Unix(1798100000, 0).UTC()
	for name, test := range map[string]struct {
		body string
		want []Window
	}{
		// The shape of Codex's RateLimitStatusPayload.
		"codex": {`{"plan_type":"pro","rate_limit":{"allowed":true,"limit_reached":false,
			"primary_window":{"used_percent":12,"limit_window_seconds":18000,"reset_after_seconds":60,"reset_at":1798100000},
			"secondary_window":{"used_percent":0,"limit_window_seconds":604800,"reset_after_seconds":60,"reset_at":1798100000}},
			"credits":null,"additional_rate_limits":[{"limit_name":"other"}]}`, []Window{{"5h", 12, reset}, {"7d", 0, reset}}},
		// Percentages, where the headers have fractions. An unused window has no end.
		"claude": {`{"five_hour":{"utilization":0,"resets_at":null},"seven_day":{"utilization":0.5,"resets_at":"` + reset.Format(time.RFC3339) + `"},
			"seven_day_opus":null,"extra_usage":{"utilization":90}}`, []Window{{"5h", 0, time.Time{}}, {"7d", 0.5, reset}}},
		"no share":  {`{"seven_day":{"resets_at":null},"rate_limit":null}`, nil},
		"error":     {`{"error":{"type":"authentication_error"}}`, nil},
		"not json":  {`<html>`, nil},
		"new shape": {`{"seven_day":{"utilization":"5%"}}`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := FromUsage([]byte(test.body))
			if !slices.Equal(got, test.want) || (err == nil) != (test.want != nil) {
				t.Fatalf("got %v, %v; want %v", got, err, test.want)
			}
		})
	}
}
