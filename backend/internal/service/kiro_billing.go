package service

import (
	"errors"
	"math"
)

const KiroCreditPriceKey = "kiro_credit_price"
const defaultKiroCreditPrice = 0.04

func kiroCreditPrice(extra map[string]any) (float64, error) {
	raw, exists := extra[KiroCreditPriceKey]
	if !exists {
		return defaultKiroCreditPrice, nil
	}
	price, ok := raw.(float64)
	if !ok || price < 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return defaultKiroCreditPrice, errors.New("kiro_credit_price must be a non-negative number")
	}
	return price, nil
}

// Snapshot the final upstream cost. A missing meter contributes nothing to
// aggregates and remains distinguishable from an explicit zero in the log.
func applyKiroAccountCost(log *UsageLog, account *Account, credits *float64) {
	price, _ := kiroCreditPrice(account.Extra)
	log.KiroCreditPrice = &price
	log.KiroCredits = credits
	log.AccountRateMultiplier = nil
	cost := 0.0
	if credits != nil {
		cost = *credits * price
	}
	log.AccountStatsCost = &cost
}
