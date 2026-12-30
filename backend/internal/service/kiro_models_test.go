package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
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

func TestKiroGroupWildcardAliases(t *testing.T) {
	allow := GroupModelAllowlist{Enabled: true, Models: []string{
		"claude-fable-5-2", "claude-opus-5-*", "claude-sonnet-5-*", "claude-haiku-5-*",
	}}
	ids := []string{"auto", "claude-fable-5.2", "claude-haiku-5.5", "claude-opus-4.6", "claude-opus-5.5", "claude-opus-5.6", "claude-sonnet-5.6"}
	require.True(t, allow.Allows("claude-opus-5-6"))
	require.Equal(t, []string{"claude-fable-5-2", "claude-opus-5-5", "claude-opus-5-6", "claude-sonnet-5-6", "claude-haiku-5-5"}, FilterKiroModelListing(ids, allow))
	require.Equal(t, []string{"claude-opus-5-5"}, FilterKiroModelListing([]string{"claude-opus-5.5"}, allow))
	allow.Models = []string{"claude-*", "claude-opus-5-*"}
	require.Equal(t, ids[1:], FilterKiroModelListing(ids, allow))
}

type kiroProjectionRepo struct {
	*modelsListAccountRepoStub
	lookups int
}

func (r *kiroProjectionRepo) ListSchedulableByGroupIDAndPlatforms(ctx context.Context, groupID int64, _ []string) ([]Account, error) {
	return r.ListSchedulableByGroupID(ctx, groupID)
}

func (r *kiroProjectionRepo) GetByID(context.Context, int64) (*Account, error) {
	r.lookups++
	return nil, errors.New("account lookup failed")
}

func TestKiroColdCatalogSelectionAndDiagnosis(t *testing.T) {
	const model = "claude-opus-5-6"
	ctx := context.Background()
	groupID := int64(42)
	account := Account{ID: 73074, Platform: PlatformAnthropic, Type: AccountTypeKiro, Status: StatusActive, Schedulable: true}
	key := kiroCatalogKey(&account)
	defer kiroCatalogs.Delete(key)
	repo := &kiroProjectionRepo{modelsListAccountRepoStub: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {account}}}}
	svc := &GatewayService{accountRepo: repo}
	ctx = svc.withGroupContext(ctx, &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true})
	_, err := svc.selectAccountWithMixedScheduling(ctx, &groupID, "", model, nil, PlatformAnthropic)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Equal(t, 1, repo.lookups, "mixed scheduling must attempt to load the Kiro catalog")
	diag := svc.DiagnoseModelAvailabilityForPlatform(ctx, &groupID, model, PlatformAnthropic)
	require.True(t, diag.HasAccountsInPool)
	require.True(t, diag.HasModelSupport, "a failed lookup must keep the transient 503 fallback")
	require.Equal(t, 1, repo.lookups, "diagnosis must not repeat the failed lookup")

	kiroCatalogs.SetDefault(key, newKiroCatalog([]string{"claude-opus-5.5"}))
	diag = svc.DiagnoseModelAvailabilityForPlatform(ctx, &groupID, model, PlatformAnthropic)
	require.False(t, diag.HasModelSupport, "a successful catalog missing 5.6 must allow a real 404")
	kiroCatalogs.SetDefault(key, newKiroCatalog([]string{"claude-opus-5.6"}))
	selected, err := svc.selectAccountWithMixedScheduling(ctx, &groupID, "", model, nil, PlatformAnthropic)
	require.NoError(t, err)
	require.Equal(t, "claude-opus-5.6", selected.GetMappedModel(model))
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
