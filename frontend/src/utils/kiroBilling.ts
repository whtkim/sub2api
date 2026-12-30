import type { AdminUsageLog } from '@/types'

export const defaultKiroCreditPrice = 0.04

export function isKiroUsage(row: Partial<AdminUsageLog>) {
  return row.kiro_credit_price != null || row.kiro_credits != null
}

export function accountBilled(row: Partial<AdminUsageLog>): number | null {
  if (isKiroUsage(row)) {
    return row.kiro_credits == null ? null : (row.account_stats_cost ?? null)
  }
  const cost = (row.account_stats_cost ?? row.total_cost ?? 0) * (row.account_rate_multiplier ?? 1)
  return Number.isFinite(cost) ? cost : 0
}
