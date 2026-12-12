package service

import (
	"context"
	"strings"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/stretchr/testify/require"
)

func TestRechargeHistoryMergeAndIsolation(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, `CREATE TABLE recharge_record_numbers (source TEXT NOT NULL, source_id BIGINT NOT NULL, number TEXT NOT NULL UNIQUE, PRIMARY KEY(source, source_id))`)
	require.NoError(t, err)
	user := client.User.Create().SetEmail("recharge@example.test").SetPasswordHash("test").SaveX(ctx)
	other := client.User.Create().SetEmail("other@example.test").SetPasswordHash("test").SaveX(ctx)
	now := time.Now().UTC().Truncate(time.Second)
	createCode := func(code, kind, status string, value float64, uid int64, at time.Time) *dbent.RedeemCode {
		builder := client.RedeemCode.Create().SetCode(code).SetType(kind).SetStatus(status).SetValue(value).SetChannel("淘宝")
		if status == "used" {
			builder.SetUsedBy(uid).SetUsedAt(at)
		}
		return builder.SaveX(ctx)
	}
	createOrder := func(code, status, kind string, uid int64, at time.Time) *dbent.PaymentOrder {
		b := client.PaymentOrder.Create().SetUserID(uid).SetUserEmail("recharge@example.test").SetUserName("test").
			SetAmount(12).SetPayAmount(75).SetRechargeCode(code).SetOutTradeNo("ORDER-" + code).
			SetPaymentType("alipay").SetPaymentTradeNo("").SetStatus(status).SetOrderType(kind).
			SetClientIP("127.0.0.1").SetSrcHost("localhost").
			SetExpiresAt(now.Add(time.Hour)).SetProviderSnapshot(map[string]any{"currency": "CNY"})
		if status == "COMPLETED" || status == "REFUNDED" {
			b.SetCompletedAt(at).SetPaidAt(at.Add(-time.Second))
		}
		return b.SaveX(ctx)
	}
	code := createCode("EXTERNAL", "balance", "used", 10.12345678, user.ID, now)
	order := createOrder("PAY-INTERNAL", "COMPLETED", "balance", user.ID, now.Add(-time.Minute))
	createCode("PAY-INTERNAL", "balance", "used", 12, user.ID, now.Add(-time.Minute))
	refunded := createOrder("REFUNDED", "REFUNDED", "balance", user.ID, now.Add(-2*time.Minute))
	createOrder("PENDING", "PENDING", "balance", user.ID, now)
	createOrder("SUBSCRIPTION", "COMPLETED", "subscription", user.ID, now)
	createOrder("OTHER", "COMPLETED", "balance", other.ID, now)
	createCode("OTHER", "balance", "used", 5, other.ID, now)
	createCode("UNUSED", "balance", "unused", 5, user.ID, now)
	createCode("NEGATIVE", "balance", "used", -1, user.ID, now)
	createCode("CONCURRENCY", "concurrency", "used", 5, user.ID, now)
	createCode("SUB", "subscription", "used", 5, user.ID, now)
	for _, entry := range []struct {
		source string
		id     int64
		number string
	}{
		{"redeem", code.ID, "SC26121216003"}, {"payment", order.ID, "SC26121216002"}, {"payment", refunded.ID, "SC26121216001"},
	} {
		_, err := client.ExecContext(ctx, `INSERT INTO recharge_record_numbers(source,source_id,number) VALUES($1,$2,$3)`, entry.source, entry.id, entry.number)
		require.NoError(t, err)
	}
	s := &PaymentService{entClient: client}
	items, total, err := s.GetRechargeHistory(ctx, user.ID, 1, 2)
	require.NoError(t, err)
	require.EqualValues(t, 3, total)
	require.Len(t, items, 2)
	require.Equal(t, "SC26121216003", items[0].Number)
	require.Equal(t, "淘宝", items[0].Channel)
	require.NotNil(t, items[0].PayAmount)
	require.Equal(t, 10.12345678, *items[0].PayAmount)
	require.Equal(t, "CNY", items[0].Currency)
	require.Equal(t, 10.12345678, items[0].CreditedAmount)
	require.Equal(t, now, items[0].RechargedAt)
	require.Equal(t, "SC26121216002", items[1].Number)
	require.Equal(t, "CNY", items[1].Currency)
	require.Equal(t, 75.0, *items[1].PayAmount)
	require.Equal(t, 12.0, items[1].CreditedAmount)
	items, total, err = s.GetRechargeHistory(ctx, user.ID, 2, 2)
	require.NoError(t, err)
	require.EqualValues(t, 3, total)
	require.Len(t, items, 1)
	require.Equal(t, "SC26121216001", items[0].Number)
	items, total, err = s.GetRechargeHistory(ctx, 999999, 1, 20)
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, items)
	require.NotNil(t, items)
}

func TestNormalizeRedeemChannel(t *testing.T) {
	channel, err := normalizeRedeemChannel("  淘宝  ")
	require.NoError(t, err)
	require.Equal(t, "淘宝", channel)
	_, err = normalizeRedeemChannel(strings.Repeat("中", 100))
	require.NoError(t, err)
	_, err = normalizeRedeemChannel(strings.Repeat("中", 101))
	require.Error(t, err)
}

func TestRechargeHistoryLegacyRedeemPaidAmountUsesFaceValue(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, `CREATE TABLE recharge_record_numbers (source TEXT NOT NULL, source_id BIGINT NOT NULL, number TEXT NOT NULL UNIQUE, PRIMARY KEY(source, source_id))`)
	require.NoError(t, err)
	user := client.User.Create().SetEmail("legacy-recharge@example.test").SetPasswordHash("test").SaveX(ctx)
	usedAt := time.Now().UTC().AddDate(-2, 0, 0).Truncate(time.Second)
	code := client.RedeemCode.Create().SetCode("LEGACY-REDEEM").SetType("balance").SetValue(17.5).
		SetStatus("used").SetUsedBy(user.ID).SetUsedAt(usedAt).SetCreatedAt(usedAt.Add(-time.Hour)).SaveX(ctx)
	_, err = client.ExecContext(ctx, `INSERT INTO recharge_record_numbers(source,source_id,number) VALUES('redeem',$1,'SC24121216001')`, code.ID)
	require.NoError(t, err)
	s := &PaymentService{entClient: client}
	records, total, err := s.GetRechargeHistory(ctx, user.ID, 1, 20)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, records, 1)
	require.Empty(t, records[0].Channel)
	require.NotNil(t, records[0].PayAmount)
	require.Equal(t, 17.5, *records[0].PayAmount)
	require.Equal(t, 17.5, records[0].CreditedAmount)
	require.Equal(t, "CNY", records[0].Currency)
	require.Equal(t, usedAt, records[0].RechargedAt)
}
