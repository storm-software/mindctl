package accounts

import (
	"encoding/base64"
	"encoding/json"
	"testing"
)

func TestAccountFromFileDerivesChatGPTAccountID(t *testing.T) {
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_account_id":"acct-123"}}`))
	_, secret, err := accountFromFile(authFile{ID: "openai-x", Provider: "openai", AccessToken: "h." + claims + ".s"}, "")
	if err != nil || secret.AccountID != "acct-123" {
		t.Fatalf("account id = %q, err = %v", secret.AccountID, err)
	}
	_, secret, _ = accountFromFile(authFile{ID: "openai-y", Provider: "openai", AccessToken: "opaque"}, "")
	if secret.AccountID != "" {
		t.Fatalf("opaque token yielded account id %q", secret.AccountID)
	}
}

func TestStoreDocumentKeepsFilesInsideTheAuthDirectory(t *testing.T) {
	for id, valid := range map[string]bool{"openai-x": true, "../x": false, `..\x`: false, `a\b`: false, "..": false} {
		body, _ := json.Marshal(authFile{ID: id, Provider: "openai", APIKey: "key"})
		_, err := StoreDocument(t.TempDir(), body)
		if valid != (err == nil) || (!valid && err.Error() != "accounts: invalid account id") {
			t.Errorf("id %q: err = %v", id, err)
		}
	}
}

func TestConfigureKeepsCooldownAndChangesTheStrategy(t *testing.T) {
	static := []StaticAccount{{Account: Account{ID: "a", Provider: "openai"}}, {Account: Account{ID: "b", Provider: "openai"}}, {Account: Account{ID: "c", Provider: "openai"}}}
	pool, err := NewPool(Settings{}, t.TempDir(), static)
	if err != nil {
		t.Fatal(err)
	}
	pool.ReportFailure(t.Context(), "", "a", FailureQuota)
	pool.Configure(Settings{Strategy: StrategyFillFirst})
	for range 3 {
		selected, err := pool.Select(t.Context(), SelectRequest{ModelID: "gpt", Provider: "openai"})
		if err != nil || selected.Account.ID != "b" {
			t.Fatalf("selected %q, %v; want b each time", selected.Account.ID, err)
		}
	}
}
