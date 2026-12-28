package accounts

import (
	"context"
	"slices"
)

type onlyKey struct{}

// WithOnly limits every selection made with ctx to these accounts, whatever
// session, retry or fallback asks for one.
func WithOnly(ctx context.Context, ids []string) context.Context {
	return context.WithValue(ctx, onlyKey{}, append([]string{}, ids...)) // never nil
}

// Only returns the accounts that ctx is limited to, if it is.
func Only(ctx context.Context) ([]string, bool) {
	ids, ok := ctx.Value(onlyKey{}).([]string)
	return ids, ok
}

// Serves reports whether one of a billing account's credentials is on and may
// be used for a model. It ignores cooldowns, which pass.
func (b BillingAccount) Serves(modelID string) bool {
	return slices.ContainsFunc(b.Credentials, func(account Account) bool {
		return account.Enabled && modelAllowed(account, modelID, false)
	})
}

// IDs lists the billing account's credentials.
func (b BillingAccount) IDs() []string {
	ids := make([]string, len(b.Credentials))
	for index, account := range b.Credentials {
		ids[index] = account.ID
	}
	return ids
}
