package service

import (
	"math"
	"testing"
)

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
