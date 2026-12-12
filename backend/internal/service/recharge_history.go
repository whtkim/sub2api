package service

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/ent/paymentorder"
	"github.com/Wei-Shaw/sub2api/ent/redeemcode"
)

// RechargeRecord describes credited balance, without creating synthetic payment orders.
type RechargeRecord struct {
	ID             string    `json:"id"`
	Number         string    `json:"number"`
	Source         string    `json:"source"`
	PaymentType    string    `json:"payment_type"`
	Channel        string    `json:"channel"`
	PayAmount      *float64  `json:"pay_amount"`
	Currency       string    `json:"currency"`
	CreditedAmount float64   `json:"credited_amount"`
	RechargedAt    time.Time `json:"recharged_at"`
}

// Payment fulfillment consumes its own redeem code. Exclude that code so each
// credited payment appears once. Pending/failed payments and non-balance codes
// have not credited a recharge and are excluded. Completed refunds retain the
// original recharge event (this is not a current-balance statement).
const rechargeHistoryUnion = `
 SELECT 'payment' AS source, p.id, COALESCE(p.completed_at, p.paid_at, p.created_at) AS recharged_at
 FROM payment_orders p
 WHERE p.user_id = $1 AND p.order_type = 'balance'
 AND (p.completed_at IS NOT NULL OR p.status = 'COMPLETED')
 UNION ALL
 SELECT 'redeem' AS source, r.id, r.used_at AS recharged_at
 FROM redeem_codes r
 WHERE r.used_by = $1 AND r.type = 'balance' AND r.value > 0
 AND r.status = 'used' AND r.used_at IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM payment_orders p WHERE p.user_id = $1 AND p.recharge_code = r.code)
`

func (s *PaymentService) GetRechargeHistory(ctx context.Context, userID int64, page, pageSize int) ([]RechargeRecord, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	rows, err := s.entClient.QueryContext(ctx, "SELECT COUNT(*) FROM ("+rechargeHistoryUnion+") history", userID)
	if err != nil {
		return nil, 0, fmt.Errorf("count recharge history: %w", err)
	}
	var total int64
	if rows.Next() {
		err = rows.Scan(&total)
	}
	scanErr := rows.Err()
	rows.Close()
	if err != nil {
		return nil, 0, err
	}
	if scanErr != nil {
		return nil, 0, scanErr
	}
	records := make([]RechargeRecord, 0)
	if total == 0 {
		return records, 0, nil
	}
	rows, err = s.entClient.QueryContext(ctx, "SELECT history.source, history.id, numbers.number FROM ("+rechargeHistoryUnion+") history JOIN recharge_record_numbers numbers ON numbers.source = history.source AND numbers.source_id = history.id ORDER BY recharged_at DESC, history.source ASC, history.id DESC LIMIT $2 OFFSET $3", userID, pageSize, int64(page-1)*int64(pageSize))
	if err != nil {
		return nil, 0, fmt.Errorf("list recharge history: %w", err)
	}
	type ref struct {
		source string
		id     int64
		number string
	}
	refs := make([]ref, 0, pageSize)
	var orderIDs, codeIDs []int64
	for rows.Next() {
		var item ref
		if err = rows.Scan(&item.source, &item.id, &item.number); err != nil {
			rows.Close()
			return nil, 0, err
		}
		refs = append(refs, item)
		if item.source == "payment" {
			orderIDs = append(orderIDs, item.id)
		} else {
			codeIDs = append(codeIDs, item.id)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, 0, err
	}
	// Hydrate only the requested page with at most two bounded queries. Ent keeps
	// timestamp/decimal decoding consistent across supported database drivers.
	byID := make(map[string]RechargeRecord, len(refs))
	if len(orderIDs) > 0 {
		orders, err := s.entClient.PaymentOrder.Query().Where(paymentorder.IDIn(orderIDs...), paymentorder.UserIDEQ(userID)).All(ctx)
		if err != nil {
			return nil, 0, err
		}
		for _, o := range orders {
			id := "payment-" + strconv.FormatInt(o.ID, 10)
			at := o.CreatedAt
			if o.PaidAt != nil {
				at = *o.PaidAt
			}
			if o.CompletedAt != nil {
				at = *o.CompletedAt
			}
			amount := o.PayAmount
			byID[id] = RechargeRecord{
				ID:     id,
				Source: "payment", PaymentType: o.PaymentType,
				PayAmount: &amount, Currency: PaymentOrderCurrency(o),
				CreditedAmount: o.Amount, RechargedAt: at,
			}
		}
	}
	if len(codeIDs) > 0 {
		codes, err := s.entClient.RedeemCode.Query().Where(redeemcode.IDIn(codeIDs...), redeemcode.UsedByEQ(userID)).All(ctx)
		if err != nil {
			return nil, 0, err
		}
		for _, code := range codes {
			id := "redeem-" + strconv.FormatInt(code.ID, 10)
			// Redeem face value is shown as CNY paid and USD credited at 1:1,
			// including legacy codes. No market exchange rate applies.
			amount := code.Value
			byID[id] = RechargeRecord{
				ID:     id,
				Source: "redeem", PaymentType: "redeem_code", Channel: code.Channel,
				PayAmount: &amount, Currency: "CNY",
				CreditedAmount: code.Value, RechargedAt: *code.UsedAt,
			}
		}
	}
	for _, item := range refs {
		if record, ok := byID[item.source+"-"+strconv.FormatInt(item.id, 10)]; ok {
			record.Number = item.number
			records = append(records, record)
		}
	}
	return records, total, nil
}
