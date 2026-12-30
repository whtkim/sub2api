package service

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestKiroNewAccountDefaults(t *testing.T) {
	price := 0.025
	cfg := &config.Config{Kiro: config.KiroConfig{DefaultCreditPrice: &price, DefaultModelMapping: map[string]string{"alias": "upstream"}}}
	account := &Account{Platform: PlatformAnthropic, Type: AccountTypeKiro}
	applyKiroDefaults(account, cfg)
	require.Equal(t, 0.025, account.Extra[KiroCreditPriceKey])
	require.Equal(t, "upstream", account.GetMappedModel("alias"))
	price = 0.05
	require.Equal(t, 0.025, account.Extra[KiroCreditPriceKey])
	account.Extra[KiroCreditPriceKey] = 0.0
	account.Credentials["model_mapping"] = map[string]any{"custom": "other"}
	applyKiroDefaults(account, cfg)
	require.Equal(t, 0.0, account.Extra[KiroCreditPriceKey])
	require.Equal(t, map[string]any{"custom": "other"}, account.Credentials["model_mapping"])
	other := &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth}
	applyKiroDefaults(other, cfg)
	require.Nil(t, other.Extra)
	require.Nil(t, other.Credentials)
	require.Equal(t, 0.04, KiroNewAccountPrice(nil))
}
