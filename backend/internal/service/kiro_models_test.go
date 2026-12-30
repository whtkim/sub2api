package service

import (
	"context"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestKiroDynamicCatalog(t *testing.T) {
	a := &Account{ID: 73071, Platform: PlatformAnthropic, Type: AccountTypeKiro}
	other := &Account{ID: 73072, Platform: PlatformAnthropic, Type: AccountTypeKiro}
	key := kiroCatalogKey(a)
	defer kiroCatalogs.Delete(key)
	require.True(t, a.IsModelSupported("claude-opus-4-6"))
	ids := []string{"claude-haiku-5.5", "gpt-5.6-luna"}
	kiroCatalogs.SetDefault(key, newKiroCatalog(ids))
	require.Nil(t, cachedKiroCatalog(other))
	require.False(t, a.IsModelSupported("claude-opus-4-6"))
	require.Equal(t, "claude-haiku-5.5", a.GetMappedModel("claude-haiku-5-5"))
	require.True(t, a.IsModelSupported("gpt-5.6-luna"))
	svc := &GatewayService{}
	require.Equal(t, ids, svc.kiroGroupModelIDs(context.Background(), []Account{*a})[a.ID])
	require.True(t, svc.isModelSupportedByAccount(a, "claude-haiku-5.5"))
	kiroCatalogs.SetDefault(key, newKiroCatalog(nil))
	require.False(t, a.IsModelSupported("gpt-5.6-luna"))
}

func TestKiroModelAllowlist(t *testing.T) {
	ids := []string{"claude-haiku-5.5", "claude-sonnet-5.6", "auto"}
	allow := GroupModelAllowlist{Enabled: true, Models: []string{"claude-fable-5-2", "claude-haiku-5-5", "claude-sonnet-5-6"}}
	require.Equal(t, []string{"claude-haiku-5-5", "claude-sonnet-5-6"}, FilterKiroModelListing(ids, allow))
	allow.Models = []string{"claude-*"}
	require.Equal(t, ids[:2], FilterKiroModelListing(ids, allow))
}

func TestKiroSchedulerProjectionUsesFullAccountCatalog(t *testing.T) {
	proxy := int64(12)
	full := &Account{ID: 73073, Platform: PlatformAnthropic, Type: AccountTypeKiro, ProxyID: &proxy, Credentials: map[string]any{"access_token": "test", "profile_arn": "example"}}
	projected := &Account{ID: full.ID, Platform: full.Platform, Type: full.Type}
	entry := newKiroCatalog([]string{"claude-haiku-5.5"})
	entry.identity = kiroCatalogIdentity(full)
	key := kiroCatalogKey(full)
	defer kiroCatalogs.Delete(key)
	kiroCatalogs.SetDefault(key, entry)
	require.True(t, (&GatewayService{}).gatewaySchedulingModelSupported(context.Background(), projected, "claude-haiku-5-5"))
	require.Equal(t, "claude-haiku-5.5", full.GetMappedModel("claude-haiku-5-5"))
	full.ProxyID = nil
	require.Nil(t, cachedKiroCatalog(full))
}
