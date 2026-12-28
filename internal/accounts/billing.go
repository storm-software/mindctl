package accounts

import (
	"cmp"
	"slices"
)

// How an account is charged.
const (
	BillingAPI          = "api"          // per token
	BillingSubscription = "subscription" // by an allowance
)

// Billing returns how a credential is charged. An auth file may hold an API key
// without saying so, so the credential decides and not only the kind.
func Billing(account Account, secret Secret) string {
	if account.Kind == KindAPIKey || account.Kind == KindServiceAccount || secret.APIKey != "" && secret.AccessToken == "" {
		return BillingAPI
	}
	return BillingSubscription
}

// BillingAccount is what one or more credentials are charged to.
type BillingAccount struct {
	// ID is that of the first credential by name.
	Provider, ID, Billing string
	// Credentials are the accounts that reach it, also disabled ones.
	Credentials []Account
}

// BillingAccounts groups the credentials that are known to share a bill or an
// allowance: the same key or token, or the same ChatGPT user and workspace.
func (p *Pool) BillingAccounts() []BillingAccount {
	if p == nil {
		return nil
	}
	type identity struct{ provider, billing, key string }
	index, found := map[identity]int{}, []BillingAccount{}
	credentials := p.Accounts()
	slices.SortFunc(credentials, func(a, b Account) int {
		return cmp.Or(cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.ID, b.ID))
	})
	for _, account := range credentials {
		p.mu.Lock()
		secret := p.secrets[account.ID]
		p.mu.Unlock()
		billing := Billing(account, secret)
		key := cmp.Or(chatGPTClaims(secret.AccessToken).user(), secret.AccessToken, secret.APIKey, secret.PrivateKey, "id:"+account.ID)
		id := identity{account.Provider, billing, key}
		at, ok := index[id]
		if !ok {
			at = len(found)
			index[id] = at
			found = append(found, BillingAccount{Provider: account.Provider, ID: account.ID, Billing: billing})
		}
		found[at].Credentials = append(found[at].Credentials, account)
	}
	return found
}
