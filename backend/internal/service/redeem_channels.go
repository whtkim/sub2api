package service

import (
	"context"
	"fmt"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// ListChannels combines the shared dictionary with channels saved on existing
// codes, including custom values supplied by older/API clients.
func (s *RedeemService) ListChannels(ctx context.Context) ([]string, error) {
	channels := []string{"网站", "淘宝", "闲鱼", "拼多多"}
	rows, err := s.entClient.QueryContext(ctx, `
 SELECT name FROM redeem_code_channels
 UNION SELECT channel AS name FROM redeem_codes WHERE channel <> ''
 ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list redeem channels: %w", err)
	}
	defer rows.Close()
	seen := make(map[string]bool, len(channels))
	for _, channel := range channels {
		seen[channel] = true
	}
	for rows.Next() {
		var channel string
		if err := rows.Scan(&channel); err != nil {
			return nil, err
		}
		channel = strings.TrimSpace(channel)
		if channel != "" && !seen[channel] {
			channels = append(channels, channel)
			seen[channel] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return channels, nil
}

// CreateChannel is idempotent: concurrent additions of the same name return
// the existing value. The channel survives deletion of generated redeem codes.
func (s *RedeemService) CreateChannel(ctx context.Context, name string) (string, error) {
	name, err := normalizeRedeemChannel(name)
	if err != nil {
		return "", err
	}
	if name == "" {
		return "", infraerrors.BadRequest("REDEEM_CODE_CHANNEL_REQUIRED", "channel is required")
	}
	_, err = s.entClient.ExecContext(ctx, `INSERT INTO redeem_code_channels (name) VALUES ($1) ON CONFLICT (name) DO NOTHING`, name)
	if err != nil {
		return "", fmt.Errorf("create redeem channel: %w", err)
	}
	return name, nil
}
