package app

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/storm-software/mindctl/internal/accounts"
	"github.com/storm-software/mindctl/internal/api"
	"github.com/storm-software/mindctl/internal/control"
	"github.com/storm-software/mindctl/internal/forward"
	"github.com/storm-software/mindctl/internal/storage"
	"github.com/storm-software/mindctl/internal/storage/sqlite"
	"github.com/storm-software/mindctl/internal/upstreamauth"
)

// accountUsage tells scheduled tasks what the pool's accounts have used, from
// what this gateway recorded.
type accountUsage struct {
	store  *sqlite.DB
	pool   *accounts.Pool
	models *forward.Forwarder
	maxAge time.Duration
	// sources are the providers to ask for an allowance that a task checks.
	// Without one it is only known from the headers of responses.
	sources []string
	// codexAuthFile holds the login of a configured ChatGPT provider.
	codexAuthFile string
	logger        *slog.Logger // may be nil

	mu    sync.Mutex
	asked map[control.AccountRef]time.Time
}

// askAgain is how soon a provider is asked about an account again that has not
// been used since.
const askAgain = time.Minute

// refresh asks the provider for the allowance of an account. Failing that, the
// latest one known stays, and becomes too old. It reports whether only a run
// of the account's own agent can tell, as for a Claude login that is not
// mindctl's: the usage endpoint refuses the tokens of `claude setup-token`.
func (u *accountUsage) refresh(ctx context.Context, account accounts.BillingAccount) (ask bool) {
	if account.Billing != accounts.BillingSubscription || !slices.Contains(u.sources, account.Provider) {
		return false
	}
	used, err := u.store.LatestAttempt(ctx, storage.AccountQuery{Provider: account.Provider, IDs: account.IDs()})
	if err != nil {
		return false
	}
	// From before the request, because the answer may not include later usage.
	now, key := time.Now(), control.AccountRef{Provider: account.Provider, ID: account.ID}
	u.mu.Lock()
	last := u.asked[key]
	if now.Sub(last) < askAgain && !used.After(last) {
		u.mu.Unlock()
		return false
	}
	if u.asked == nil {
		u.asked = map[control.AccountRef]time.Time{}
	}
	u.asked[key] = now
	u.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for _, credential := range account.Credentials {
		_, secret, _ := u.pool.Lookup(credential.ID)
		if credential.Kind == accounts.KindPassthrough && credential.Provider == "openai" && u.codexAuthFile != "" {
			if login, err := upstreamauth.ReadCodexAuthFile(u.codexAuthFile); err == nil {
				secret = accounts.Secret{AccessToken: login.AccessToken, AccountID: login.AccountID}
			}
		}
		if credential.Enabled && credential.Kind == accounts.KindPassthrough && credential.Provider == "anthropic" {
			ask = !u.recent(ctx, account, now)
		}
		if !credential.Enabled || secret.AccessToken == "" {
			continue
		}
		windows, err := u.models.Usage(ctx, accounts.Selection{Account: credential, Secret: secret})
		if err == nil {
			err = u.store.RecordLimits(ctx, credential.Provider, credential.ID, windows, now)
		}
		if err == nil {
			return false
		}
		if u.logger != nil {
			u.logger.Debug("usage.read.failed", "provider", credential.Provider, "error", err.Error())
		}
	}
	return ask
}

// recent reports whether an allowance of an account is known well enough for a
// task. Any of them counts, because responses may never report some.
func (u *accountUsage) recent(ctx context.Context, account accounts.BillingAccount, now time.Time) bool {
	reported, err := u.store.Limits(ctx, now.Add(-cmp.Or(u.maxAge, control.MaxObservation)))
	return err != nil || slices.ContainsFunc(reported, func(limit storage.SubscriptionLimit) bool {
		return limit.Provider == account.Provider && slices.Contains(account.IDs(), limit.AccountID) &&
			(limit.ResetsAt == nil || limit.ResetsAt.After(now))
	})
}

func (u *accountUsage) account(ref control.AccountRef) (accounts.BillingAccount, bool) {
	for _, account := range u.pool.BillingAccounts() {
		if account.Provider == ref.Provider && slices.Contains(account.IDs(), ref.ID) {
			return account, true
		}
	}
	return accounts.BillingAccount{}, false
}

func (u *accountUsage) Accounts(ctx context.Context) ([]control.UsageAccount, error) {
	reported, err := u.store.Limits(ctx, time.Time{})
	if err != nil {
		return nil, err
	}
	found := []control.UsageAccount{}
	for _, account := range u.pool.BillingAccounts() {
		entry := control.UsageAccount{
			AccountRef: control.AccountRef{Provider: account.Provider, ID: account.ID}, Billing: account.Billing,
			Credentials: account.IDs(), Allowances: []string{},
			Enabled: slices.ContainsFunc(account.Credentials, func(a accounts.Account) bool { return a.Enabled }),
		}
		for _, limit := range reported {
			if limit.Provider == account.Provider && slices.Contains(entry.Credentials, limit.AccountID) && !slices.Contains(entry.Allowances, limit.Name) {
				entry.Allowances = append(entry.Allowances, limit.Name)
			}
		}
		found = append(found, entry)
	}
	return found, nil
}

func (u *accountUsage) Serves(ref control.AccountRef, model string) bool {
	modelID, provider, err := u.models.Resolve(model)
	account, ok := u.account(ref)
	return err == nil && ok && provider == ref.Provider && account.Serves(modelID)
}

func (u *accountUsage) Read(ctx context.Context, targets []control.Target, month time.Time) (control.UsageSnapshot, error) {
	usage := control.UsageSnapshot{MaxAge: u.maxAge, Allowances: map[control.Target]control.Allowance{}, Spend: map[control.AccountRef]control.Spend{}}
	var asking sync.WaitGroup
	var asks sync.Mutex
	for _, target := range targets {
		if account, ok := u.account(target.AccountRef); ok && target.Allowance != "" {
			asking.Go(func() {
				if u.refresh(ctx, account) {
					asks.Lock()
					defer asks.Unlock()
					usage.Ask = append(usage.Ask, target.AccountRef)
				}
			})
		}
	}
	asking.Wait()
	reported, err := u.store.Limits(ctx, time.Time{})
	if err != nil {
		return usage, err
	}
	usage.At = time.Now()
	for _, target := range targets {
		// The history of a removed credential still counts.
		query := storage.AccountQuery{Provider: target.Provider, IDs: []string{target.ID}}
		if account, ok := u.account(target.AccountRef); ok {
			query.IDs = account.IDs()
		}
		if target.Allowance == "" {
			spend, err := u.store.AccountSpend(ctx, query, month)
			if err != nil {
				return usage, err
			}
			usage.Spend[target.AccountRef] = control.Spend{Since: month, MicroUSD: spend.MicroUSD, CutOffMicroUSD: spend.CutOffMicroUSD, Uncovered: spend.Uncovered}
			continue
		}
		var latest storage.SubscriptionLimit
		for _, limit := range reported {
			if limit.Provider == target.Provider && limit.Name == target.Allowance && slices.Contains(query.IDs, limit.AccountID) && limit.ObservedAt.After(latest.ObservedAt) {
				latest = limit
			}
		}
		if latest.ResetsAt == nil {
			continue
		}
		allowance := control.Allowance{
			Period: time.Unix(0, latest.Period).UTC().Format(time.RFC3339), End: *latest.ResetsAt, UsedPercent: latest.UsedPercent, ObservedAt: latest.ObservedAt,
		}
		// ponytail: a response's headers do not include what that response
		// itself uses. Only the providers in sources are asked after it.
		request, err := u.store.LatestAttempt(ctx, query)
		if err != nil {
			return usage, err
		}
		if request.After(latest.ObservedAt) {
			allowance.Uncovered = "its latest request has not reported its usage."
		}
		usage.Allowances[target] = allowance
	}
	return usage, nil
}

// pinned serves the requests of threads that are bound to an account, whose
// agents use an address of their own. next still authenticates them.
func (u *accountUsage) pinned(manager *control.Manager, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.PathValue("token")
		ref, ok := manager.Pinned(token)
		account, known := u.account(ref)
		if !ok || !known || strings.HasPrefix(r.URL.Path, control.PinPath+token+"/v8/") {
			api.WriteError(w, &control.Error{NotFound: true, Message: "this thread's account is not available on this router"})
			return
		}
		http.StripPrefix(control.PinPath+token, next).ServeHTTP(w, r.WithContext(accounts.WithOnly(r.Context(), account.IDs())))
	})
}

// unmeteredRecorder notes requests without a recorded cost, at most once per
// account in each quarter of an hour. Every time zone's month starts at one.
func unmeteredRecorder(record func(ctx context.Context, provider, accountID string, at time.Time) error) func(providerID, accountID string) {
	var mu sync.Mutex
	noted := map[[2]string]time.Time{}
	return func(providerID, accountID string) {
		mu.Lock()
		defer mu.Unlock()
		now, key := time.Now(), [2]string{providerID, accountID}
		if quarter := now.UTC().Truncate(15 * time.Minute); !noted[key].Equal(quarter) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if record(ctx, providerID, accountID, now) == nil {
				noted[key] = quarter // Otherwise the next request tries again.
			}
		}
	}
}
