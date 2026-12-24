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
