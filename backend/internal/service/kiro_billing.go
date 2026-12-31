package service

import (
	"errors"
	"math"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const KiroCreditPriceKey = "kiro_credit_price"
const defaultKiroCreditPrice = 0.04
const kiroCostMultiplierKey = "kiro_cost_multiplier"

func validateKiroCostMultiplier(features map[string]any) error {
	raw := features[kiroCostMultiplierKey]
	if raw == nil {
		return nil
	}
	value, ok := raw.(float64)
	if !ok || value <= 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return infraerrors.BadRequest("INVALID_KIRO_COST_MULTIPLIER", "kiro_cost_multiplier must be a positive number")
	}
	return nil
}

func (c *Channel) kiroCostMultiplier() float64 {
	value, _ := c.FeaturesConfig[kiroCostMultiplierKey].(float64)
	return value
}

// The reference is the requested model's base API tariff. Never compare
// against a channel override, a different model or a family fallback.
func (s *BillingService) kiroReferenceCost(model string, tokens UsageTokens, at time.Time) *CostBreakdown {
	if s == nil {
		return &CostBreakdown{}
	}
	model = strings.ToLower(strings.TrimSpace(model))
	if model == "" {
		return &CostBreakdown{}
	}
	pricing, err := s.getModelPricingAtOnce(model, at, true)
	if err != nil && strings.HasPrefix(model, "claude-") && strings.Contains(model, ".") {
		pricing, err = s.getModelPricingAtOnce(strings.ReplaceAll(model, ".", "-"), at, true)
	}
	if err != nil || pricing == nil || (tokens.InputTokens > 0 && pricing.InputPricePerToken <= 0) ||
		(tokens.OutputTokens > 0 && pricing.OutputPricePerToken <= 0) {
		return &CostBreakdown{}
	}
	return s.computeTokenBreakdown(pricing, tokens, 1, "", true)
}

func (s *GatewayService) kiroUsageCost(result *ForwardResult, account *Account, fields ChannelUsageFields, at time.Time) (*CostBreakdown, float64) {
	if account == nil || !account.IsKiro() || fields.KiroCostMultiplier <= 0 {
		return nil, 0
	}
	model := fields.OriginalModel
	if model == "" {
		model = result.Model
	}
	cost := s.billingService.kiroReferenceCost(model, result.Usage.billingUsageTokens(), at)
	// Missing metering must never charge an estimated token price.
	cost.ActualCost = 0
	cost.BillingMode = string(BillingModeUnmetered)
	price, err := kiroCreditPrice(account.Extra)
	credits := result.Usage.KiroCredits
	if err != nil || credits == nil || *credits < 0 {
		return cost, 0
	}
	charge := *credits * price * fields.KiroCostMultiplier
	if math.IsInf(charge, 0) || math.IsNaN(charge) {
		return cost, 0
	}
	cost.BillingMode = string(BillingModeUpstreamCost)
	cost.ActualCost = charge
	if cost.TotalCost <= 0 {
		return cost, 0
	}
	return cost, charge / cost.TotalCost
}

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
