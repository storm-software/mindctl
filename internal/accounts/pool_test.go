package accounts

import (
	"encoding/base64"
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
