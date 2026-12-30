package service

import (
	"errors"
	"math"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

const KiroCreditPriceKey = "kiro_credit_price"
const defaultKiroCreditPrice = 0.04

// KiroNewAccountPrice is a creation-time default, never a historical fallback.
func KiroNewAccountPrice(cfg *config.Config) float64 {
	if cfg != nil && cfg.Kiro.DefaultCreditPrice != nil {
		return *cfg.Kiro.DefaultCreditPrice
	}
	return defaultKiroCreditPrice
}

func applyKiroDefaults(account *Account, cfg *config.Config) {
	if cfg == nil || !account.IsKiro() {
		return
	}
	if _, set := account.Extra[KiroCreditPriceKey]; !set && cfg.Kiro.DefaultCreditPrice != nil {
		if account.Extra == nil {
			account.Extra = make(map[string]any)
		}
		account.Extra[KiroCreditPriceKey] = KiroNewAccountPrice(cfg)
	}
	if _, set := account.Credentials["model_mapping"]; !set && len(cfg.Kiro.DefaultModelMapping) > 0 {
		mapping := make(map[string]any, len(cfg.Kiro.DefaultModelMapping))
		for alias, target := range cfg.Kiro.DefaultModelMapping {
			mapping[strings.TrimSpace(alias)] = strings.TrimSpace(target)
		}
		if account.Credentials == nil {
			account.Credentials = make(map[string]any)
		}
		account.Credentials["model_mapping"] = mapping
	}
}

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
