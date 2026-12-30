ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS kiro_credit_price DOUBLE PRECISION;

-- Only rows with upstream metering can be repriced at the initial default.
UPDATE usage_logs
SET kiro_credit_price = 0.04,
    account_stats_cost = kiro_credits * 0.04,
    account_rate_multiplier = NULL
WHERE kiro_credits IS NOT NULL AND kiro_credit_price IS NULL;
