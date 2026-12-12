package service

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRedeemChannelsIncludesBuiltinsAndSavedCustomValues(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, `CREATE TABLE redeem_code_channels (name VARCHAR(100) PRIMARY KEY, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP)`)
	require.NoError(t, err)
	svc := &RedeemService{entClient: client}
	channels, err := svc.ListChannels(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"网站", "淘宝", "闲鱼", "拼多多"}, channels)
	for i, channel := range []string{"淘宝", "自定义", "自定义", "  自定义  ", "", "   ", "线下"} {
		_, err := client.RedeemCode.Create().SetCode(string(rune('A' + i))).SetChannel(channel).SetType("balance").SetValue(10).SetStatus("unused").Save(ctx)
		require.NoError(t, err)
	}
	// Fetch from a new service instance to prove options survive page/service reloads.
	svc = &RedeemService{entClient: client}
	channels, err = svc.ListChannels(ctx)
	require.NoError(t, err)
	require.Len(t, channels, 6)
	require.Equal(t, []string{"网站", "淘宝", "闲鱼", "拼多多"}, channels[:4])
	require.ElementsMatch(t, []string{"自定义", "线下"}, channels[4:])
}

func TestCreateRedeemChannelPersistsWithoutCodes(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, `CREATE TABLE redeem_code_channels (name VARCHAR(100) PRIMARY KEY, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP)`)
	require.NoError(t, err)
	svc := &RedeemService{entClient: client}
	for i := 0; i < 2; i++ {
		channel, err := svc.CreateChannel(ctx, "  新渠道  ")
		require.NoError(t, err)
		require.Equal(t, "新渠道", channel)
	}
	_, err = svc.CreateChannel(ctx, "   ")
	require.Error(t, err)
	_, err = svc.CreateChannel(ctx, strings.Repeat("中", 101))
	require.Error(t, err)
	fresh := &RedeemService{entClient: client}
	channels, err := fresh.ListChannels(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"网站", "淘宝", "闲鱼", "拼多多", "新渠道"}, channels)
	require.Zero(t, client.RedeemCode.Query().CountX(ctx))
}
