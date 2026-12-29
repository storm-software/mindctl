package cursoragent_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/limits"
	"github.com/storm-software/mindctl/internal/provider/cursoragent"
)

func TestAccountUsage(t *testing.T) {
	end := time.Date(2027, 1, 9, 12, 0, 0, 0, time.UTC)
	exchanged, refuse := 0, false
	answer := fmt.Sprintf(`{"billingCycleEnd":"%d","planUsage":{"limit":2000,"includedSpend":500,"totalPercentUsed":12.5,"autoPercentUsed":3}}`, end.UnixMilli())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("Authorization")
		switch r.Method + " " + r.URL.Path {
		case "POST /auth/exchange_user_api_key":
			if token != "Bearer key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			exchanged++
			_, _ = fmt.Fprintf(w, `{"accessToken":"token-%d"}`, exchanged)
		case "POST /aiserver.v1.DashboardService/GetCurrentPeriodUsage":
			if refuse || token != fmt.Sprintf("Bearer token-%d", max(exchanged, 1)) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(answer))
		default:
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	account := cursoragent.NewAccount(server.URL, "key", server.Client())
	read := func(want ...limits.Window) {
		t.Helper()
		found, err := account.Usage(t.Context())
		if (err != nil) != (want == nil) || !slices.Equal(found, want) {
			t.Errorf("usage = %+v, %v", found, err)
		}
	}
	both := []limits.Window{{Name: "month", UsedPercent: 12.5, ResetsAt: end}, {Name: "month_auto", UsedPercent: 3, ResetsAt: end}}
	read(both...)
	read(both...)
	if exchanged != 1 {
		t.Errorf("exchanged the key %d times", exchanged)
	}
	exchanged++ // The kept token has expired, so the key is exchanged again.
	read(both...)
	refuse = true // A new token that is refused too must not loop.
	read()
	refuse = false

	answer = `{"planUsage":{"limit":2000,"includedSpend":500}}`
	read(limits.Window{Name: "month", UsedPercent: 25})
	for _, answer = range []string{`{}`, `{"planUsage":{}}`, `<html>`, `{"planUsage":{"totalPercentUsed":-1}}`} {
		read()
	}
	account = cursoragent.NewAccount(server.URL, "other", server.Client())
	read()
}
