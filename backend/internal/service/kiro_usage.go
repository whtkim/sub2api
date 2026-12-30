// Adapted from xiangking/sub2api-kiro (9541e0e9fb), LGPL-3.0-or-later.
package service

import (
	"context"
	"fmt"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"strings"
	"time"
)

// kiroUsageCache 缓存 Kiro getUsageLimits 返回的真实额度数据
type kiroUsageCache struct {
	usageInfo *UsageInfo
	timestamp time.Time
}

// KiroUsageInfo 表示 Kiro getUsageLimits 返回的账号额度信息。
type KiroUsageInfo struct {
	DaysUntilReset int                       `json:"days_until_reset"`
	NextDateReset  *time.Time                `json:"next_date_reset,omitempty"`
	Subscription   *kiro.UsageSubscription   `json:"subscription,omitempty"`
	User           *kiro.UsageUser           `json:"user,omitempty"`
	Breakdown      []kiro.UsageBreakdownItem `json:"usage_breakdown,omitempty"`
}

func (s *AccountUsageService) getKiroUsage(ctx context.Context, account *Account, force bool) (*UsageInfo, error) {
	if force {
		s.cache.kiroCache.Delete(account.ID)
	}
	if cached, ok := s.cache.kiroCache.Load(account.ID); ok {
		if cache, ok := cached.(*kiroUsageCache); ok {
			if time.Since(cache.timestamp) < kiroCacheTTL(cache.usageInfo) {
				return cache.usageInfo, nil
			}
		}
	}

	flightKey := fmt.Sprintf("kiro-usage:%d", account.ID)
	result, flightErr, _ := s.cache.kiroFlight.Do(flightKey, func() (any, error) {
		if cached, ok := s.cache.kiroCache.Load(account.ID); ok {
			if cache, ok := cached.(*kiroUsageCache); ok {
				if time.Since(cache.timestamp) < kiroCacheTTL(cache.usageInfo) {
					return cache.usageInfo, nil
				}
			}
		}

		fetchCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		client, err := readyKiroClient(fetchCtx, s.accountRepo, account, false)
		if err != nil {
			return nil, err
		}
		limits, refresh, err := client.GetUsageLimits(fetchCtx)
		if refresh.Refreshed {
			if saveErr := persistKiroCredentials(fetchCtx, s.accountRepo, account, refresh.Credentials); saveErr != nil {
				return nil, saveErr
			}
		}
		if err != nil {
			degraded := buildKiroDegradedUsage(err)
			s.cache.kiroCache.Store(account.ID, &kiroUsageCache{usageInfo: degraded, timestamp: time.Now()})
			return degraded, nil
		}

		now := time.Now()
		usage := &UsageInfo{
			Source:    "active",
			UpdatedAt: &now,
			KiroUsage: &KiroUsageInfo{
				DaysUntilReset: limits.DaysUntilReset,
				NextDateReset:  limits.NextDateReset,
				Subscription:   limits.Subscription,
				User:           limits.User,
				Breakdown:      limits.Breakdown,
			},
		}
		s.cache.kiroCache.Store(account.ID, &kiroUsageCache{usageInfo: usage, timestamp: time.Now()})
		return usage, nil
	})
	if flightErr != nil {
		return nil, flightErr
	}
	usage, ok := result.(*UsageInfo)
	if !ok || usage == nil {
		now := time.Now()
		return &UsageInfo{UpdatedAt: &now}, nil
	}
	return usage, nil
}

func kiroCacheTTL(info *UsageInfo) time.Duration {
	if info == nil || info.ErrorCode != "" || info.Error != "" {
		return apiErrorCacheTTL
	}
	return apiCacheTTL
}

func buildKiroDegradedUsage(err error) *UsageInfo {
	now := time.Now()
	info := &UsageInfo{
		UpdatedAt: &now,
		Error:     "Kiro usage unavailable",
	}
	errStr := err.Error()
	switch {
	case strings.Contains(errStr, "status=401"):
		info.ErrorCode = errorCodeUnauthenticated
		info.NeedsReauth = true
	case strings.Contains(errStr, "status=403"):
		info.ErrorCode = errorCodeForbidden
		info.IsForbidden = true
		info.ForbiddenReason = info.Error
	case strings.Contains(errStr, "status=429"):
		info.ErrorCode = errorCodeRateLimited
	default:
		info.ErrorCode = errorCodeNetworkError
	}
	return info
}
