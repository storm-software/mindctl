package cursoragent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/storm-software/mindctl/internal/limits"
)

// Account reads how much of a Cursor plan is used, the way Cursor's own CLI
// does with an API key: it exchanges the key for an access token and asks the
// service behind its /usage command. Neither is a documented API. Reading
// uses nothing of the plan. It is not safe for concurrent use.
type Account struct {
	base, key, token string
	http             *http.Client
}

// NewAccount returns a reader for the plan of the key's owner. An empty base
// is Cursor's own service.
func NewAccount(base, key string, client *http.Client) *Account {
	if base == "" {
		base = "https://api2.cursor.sh"
	}
	return &Account{base: base, key: key, http: client}
}

// Usage returns the shares used in the current billing period: "month" for the
// whole plan, "month_auto" for Cursor's own models and "month_api" for others.
func (a *Account) Usage(ctx context.Context) ([]limits.Window, error) {
	fresh := a.token == ""
	if fresh {
		if err := a.exchange(ctx); err != nil {
			return nil, err
		}
	}
	status, body, err := a.post(ctx, "/aiserver.v1.DashboardService/GetCurrentPeriodUsage", a.token)
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnauthorized {
		a.token = ""
		if !fresh { // The kept token has expired.
			return a.Usage(ctx)
		}
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("cursor's usage service answered %d", status)
	}
	return windows(body)
}

func (a *Account) exchange(ctx context.Context) error {
	status, body, err := a.post(ctx, "/auth/exchange_user_api_key", a.key)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("cursor refused the API key with %d", status)
	}
	var login struct{ AccessToken string }
	if json.Unmarshal(body, &login) != nil || login.AccessToken == "" {
		return errors.New("cursor's answer to the API key has an unknown format")
	}
	a.token = login.AccessToken
	return nil
}

func (a *Account) post(ctx context.Context, path, token string) (int, []byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+path, bytes.NewReader([]byte("{}")))
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Connect-Protocol-Version", "1")
	response, err := a.http.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return response.StatusCode, body, err
}

func windows(body []byte) ([]limits.Window, error) {
	var usage struct {
		BillingCycleEnd int64 `json:"billingCycleEnd,string"` // in milliseconds
		PlanUsage       struct {
			IncludedSpend, Limit                              float64
			TotalPercentUsed, AutoPercentUsed, APIPercentUsed *float64
		}
	}
	if json.Unmarshal(body, &usage) != nil {
		return nil, errors.New("cursor's usage answer has an unknown format")
	}
	plan := usage.PlanUsage
	if plan.TotalPercentUsed == nil && plan.Limit > 0 {
		used := plan.IncludedSpend / plan.Limit * 100
		plan.TotalPercentUsed = &used
	}
	var resets time.Time
	if usage.BillingCycleEnd > 0 {
		resets = time.UnixMilli(usage.BillingCycleEnd).UTC()
	}
	var found []limits.Window
	for _, share := range []struct {
		name string
		used *float64
	}{{"month", plan.TotalPercentUsed}, {"month_auto", plan.AutoPercentUsed}, {"month_api", plan.APIPercentUsed}} {
		if share.used != nil && *share.used >= 0 && *share.used < 1e12 {
			found = append(found, limits.Window{Name: share.name, UsedPercent: *share.used, ResetsAt: resets})
		}
	}
	if len(found) == 0 {
		return nil, errors.New("cursor's usage answer names no allowance")
	}
	return found, nil
}
