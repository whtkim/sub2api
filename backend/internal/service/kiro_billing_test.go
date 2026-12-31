package service

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestKiroCostPricing(t *testing.T) {
	s := &GatewayService{billingService: &BillingService{fallbackPrices: map[string]*ModelPricing{
		"claude-example-5-5": {InputPricePerToken: 0.000005, OutputPricePerToken: 0.00001},
	}}}
	account := &Account{Platform: PlatformAnthropic, Type: AccountTypeKiro, Extra: map[string]any{KiroCreditPriceKey: 0.02}}
	credits := 0.5
	result := &ForwardResult{Model: "mapped", Usage: ClaudeUsage{InputTokens: 10000, OutputTokens: 1000, KiroCredits: &credits}}
	channel := &Channel{ID: 7, FeaturesConfig: map[string]any{kiroCostMultiplierKey: 1.5}}
	fields := ChannelMappingResult{ChannelID: channel.ID, KiroCostMultiplier: channel.kiroCostMultiplier()}.ToUsageFields("claude-example-5-5", "mapped")
	channel.FeaturesConfig[kiroCostMultiplierKey] = 9.0
	key := &APIKey{Group: &Group{RateMultiplier: 9}}
	user := &User{}
	cost, ratio := s.kiroUsageCost(result, account, fields, time.Now())
	require.Equal(t, string(BillingModeUpstreamCost), cost.BillingMode)
	require.InDelta(t, 0.06, cost.TotalCost, 1e-12)
	require.InDelta(t, 0.015, cost.ActualCost, 1e-12)
	require.InDelta(t, 0.25, ratio, 1e-12)
	input := &RecordUsageInput{Result: result, Account: account, APIKey: key, User: user, ChannelUsageFields: fields}
	require.Equal(t, cost.ActualCost, s.QuoteUsageCost(context.Background(), input))
	log := s.buildRecordUsageLog(context.Background(), &recordUsageCoreInput{ChannelUsageFields: fields}, result, key, user, account, nil, fields.OriginalModel, ratio, 0, 1, BillingTypeBalance, false, cost)
	require.InDelta(t, 0.01, *log.AccountStatsCost, 1e-12)
	require.InDelta(t, 0.25, log.RateMultiplier, 1e-12)
	require.Nil(t, log.AccountRateMultiplier)
	params := &postUsageBillingParams{Cost: cost, Account: account, APIKey: key, User: user}
	require.InDelta(t, 0.015, buildUsageBillingCommand("cost", log, params).BalanceCost, 1e-12)
	fields.OriginalModel = "unpriced"
	cost, ratio = s.kiroUsageCost(result, account, fields, time.Now())
	require.Zero(t, ratio)
	require.Zero(t, cost.TotalCost)
	params.Cost = cost
	params.IsSubscriptionBill = true
	params.Subscription = &UserSubscription{ID: 8}
	cmd := buildUsageBillingCommand("subscription", nil, params)
	require.InDelta(t, 0.015, cmd.SubscriptionCost, 1e-12)
	require.Zero(t, cmd.BalanceCost)
	credits = 0
	cost, _ = s.kiroUsageCost(result, account, fields, time.Now())
	require.Equal(t, string(BillingModeUpstreamCost), cost.BillingMode)
	require.Zero(t, cost.ActualCost)
	result.Usage.KiroCredits = nil
	cost, _ = s.kiroUsageCost(result, account, fields, time.Now())
	require.Equal(t, string(BillingModeUnmetered), cost.BillingMode)
	require.Zero(t, cost.ActualCost)
	cost, _ = s.kiroUsageCost(result, account, ChannelUsageFields{}, time.Now())
	require.Nil(t, cost)
	cost, _ = s.kiroUsageCost(result, &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth}, fields, time.Now())
	require.Nil(t, cost)
}

func TestKiroCostConfiguration(t *testing.T) {
	for _, v := range []any{-1.0, 0.0, math.Inf(1), math.NaN(), "1.5", true} {
		require.Error(t, validateKiroCostMultiplier(map[string]any{kiroCostMultiplierKey: v}))
	}
	for _, v := range []any{nil, 0.5, 1.5} {
		require.NoError(t, validateKiroCostMultiplier(map[string]any{kiroCostMultiplierKey: v}))
	}
	for _, m := range []BillingMode{BillingModeUpstreamCost, BillingModeUnmetered} {
		require.True(t, m.IsValidUsageFilter())
		require.False(t, m.IsValid())
	}
}

func TestKiroAccountCost(t *testing.T) {
	account := &Account{Platform: PlatformAnthropic, Type: AccountTypeKiro, Extra: map[string]any{}}
	multiplier := 3.0
	log := &UsageLog{TotalCost: 1, ActualCost: 2, AccountRateMultiplier: &multiplier}
	credits := 0.030486995356550577
	applyKiroAccountCost(log, account, &credits)
	account.Extra[KiroCreditPriceKey] = 0.025
	if log.AccountRateMultiplier != nil || *log.KiroCreditPrice != 0.04 || *log.AccountStatsCost != credits*0.04 || log.TotalCost != 1 || log.ActualCost != 2 {
		t.Fatalf("invalid cost snapshot %+v", log)
	}
	applyKiroAccountCost(log, account, &credits)
	if *log.AccountStatsCost != credits*0.025 {
		t.Fatal("custom price not applied")
	}
	applyKiroAccountCost(log, account, nil)
	if log.KiroCredits != nil || *log.AccountStatsCost != 0 {
		t.Fatal("unexpected cost without metering")
	}
	zero := 0.0
	applyKiroAccountCost(log, account, &zero)
	if log.KiroCredits == nil || *log.AccountStatsCost != 0 {
		t.Fatal("missing explicit zero")
	}
	for _, value := range []any{-1.0, nil, "0.04", math.Inf(1), math.NaN()} {
		if _, err := kiroCreditPrice(map[string]any{KiroCreditPriceKey: value}); err == nil {
			t.Errorf("accepted invalid price %v", value)
		}
	}
}
