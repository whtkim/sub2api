package service

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/migrations"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// Run against PostgreSQL because the hourly allocator relies on PostgreSQL
// transaction locks and triggers. All changes are isolated in a temporary schema.
func TestRechargeNumberPostgres(t *testing.T) {
	dsn := os.Getenv("RECHARGE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("RECHARGE_TEST_DATABASE_URL is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	base, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = base.Close() })
	schema := fmt.Sprintf("recharge_number_test_%d", time.Now().UnixNano())
	_, err = base.ExecContext(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := base.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		if err != nil {
			t.Error(err)
		}
	})
	scopedURL, err := url.Parse(dsn)
	require.NoError(t, err)
	params := scopedURL.Query()
	params.Set("search_path", schema)
	scopedURL.RawQuery = params.Encode()
	db, err := sql.Open("postgres", scopedURL.String())
	require.NoError(t, err)
	db.SetMaxOpenConns(16)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.ExecContext(ctx, `
 CREATE TABLE redeem_codes(id BIGINT PRIMARY KEY, code TEXT, type TEXT, value NUMERIC, status TEXT, used_by BIGINT, used_at TIMESTAMPTZ);
 CREATE TABLE payment_orders(id BIGINT PRIMARY KEY, user_id BIGINT, order_type TEXT, status TEXT, completed_at TIMESTAMPTZ, paid_at TIMESTAMPTZ, created_at TIMESTAMPTZ DEFAULT NOW(), recharge_code TEXT);
 INSERT INTO redeem_codes VALUES (1,'legacy','balance',10,'used',1,'2026-12-11 08:01:00+00');
 INSERT INTO payment_orders(id,user_id,order_type,status,completed_at,recharge_code) VALUES(1,1,'balance','COMPLETED','2026-12-11 08:02:00+00','PAY-INTERNAL');
 INSERT INTO redeem_codes VALUES (2,'PAY-INTERNAL','balance',10,'used',1,'2026-12-11 08:02:00+00');
 `)
	require.NoError(t, err)
	migration, err := migrations.FS.ReadFile("255_recharge_record_numbers.sql")
	require.NoError(t, err)
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, string(migration))
	if err != nil {
		_ = tx.Rollback()
		require.NoError(t, err)
	}
	require.NoError(t, tx.Commit())
	number := func(source string, id int64) string {
		var n string
		require.NoError(t, db.QueryRowContext(ctx, `SELECT number FROM recharge_record_numbers WHERE source=$1 AND source_id=$2`, source, id).Scan(&n))
		return n
	}
	suffix := func(n string) int {
		require.True(t, strings.HasPrefix(n, "SC26121116"))
		v, err := strconv.Atoi(n[10:])
		require.NoError(t, err)
		return v
	}
	first := number("redeem", 1)
	start := suffix(first)
	require.GreaterOrEqual(t, start, 1)
	require.LessOrEqual(t, start, 20)
	require.Equal(t, start+1, suffix(number("payment", 1)))
	var count int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recharge_record_numbers`).Scan(&count))
	require.Equal(t, 2, count) // payment's internal redeem code is excluded

	// Idempotent updates and retries keep the assigned number and consume no suffix.
	_, err = db.ExecContext(ctx, `UPDATE redeem_codes SET status='used' WHERE id=1; UPDATE payment_orders SET status='REFUNDED' WHERE id=1`)
	require.NoError(t, err)
	require.Equal(t, first, number("redeem", 1))
	var same string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT assign_recharge_record_number('redeem',1,'2026-12-12 01:00:00+00')`).Scan(&same))
	require.Equal(t, first, same)
	_, err = db.ExecContext(ctx, `
 INSERT INTO redeem_codes VALUES(3,'new','balance',10,'unused',NULL,NULL);
 UPDATE redeem_codes SET status='used',used_by=2,used_at='2026-12-11 08:03:00+00' WHERE id=3;
 INSERT INTO redeem_codes VALUES(4,'negative','balance',-1,'used',2,'2026-12-11 08:03:00+00');
 INSERT INTO redeem_codes VALUES(5,'subscription','subscription',10,'used',2,'2026-12-11 08:03:00+00');
 INSERT INTO payment_orders(id,user_id,order_type,status,recharge_code) VALUES(2,2,'balance','PAID','PAY-NEW');
 INSERT INTO redeem_codes VALUES(6,'PAY-NEW','balance',10,'used',2,'2026-12-11 08:04:00+00');
 UPDATE payment_orders SET status='COMPLETED',completed_at='2026-12-11 08:04:00+00' WHERE id=2;
 `)
	require.NoError(t, err)
	require.Equal(t, start+2, suffix(number("redeem", 3)))
	require.Equal(t, start+3, suffix(number("payment", 2)))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recharge_record_numbers`).Scan(&count))
	require.Equal(t, 4, count)

	// Independent hours restart randomly; overflow extends rather than truncates.
	_, err = db.ExecContext(ctx, `INSERT INTO recharge_number_counters VALUES('2026-12-11 17:00:00',999)`)
	require.NoError(t, err)
	var overflow, reset string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT assign_recharge_record_number('redeem',200,'2026-12-11 09:00:00+00')`).Scan(&overflow))
	require.Equal(t, "SC261211171000", overflow)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT assign_recharge_record_number('payment',200,'2026-12-11 10:00:00+00')`).Scan(&reset))
	require.True(t, strings.HasPrefix(reset, "SC26121118"))
	resetStart, err := strconv.Atoi(reset[10:])
	require.NoError(t, err)
	require.GreaterOrEqual(t, resetStart, 1)
	require.LessOrEqual(t, resetStart, 20)

	// Rollback rolls back both the sequence increment and assigned reference.
	tx, err = db.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `SELECT assign_recharge_record_number('redeem',300,'2026-12-11 08:30:00+00')`)
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recharge_record_numbers WHERE source='redeem' AND source_id=300`).Scan(&count))
	require.Zero(t, count)

	// Both sources and separate clients share one atomic hourly sequence.
	const workers = 24
	results := make(chan string, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			source := "redeem"
			if i%2 == 0 {
				source = "payment"
			}
			var n string
			err := db.QueryRowContext(ctx, `SELECT assign_recharge_record_number($1,$2,'2026-12-11 08:45:00+00')`, source, 1000+i).Scan(&n)
			if err != nil {
				errs <- err
				return
			}
			results <- n
		}(i)
	}
	wg.Wait()
	close(errs)
	close(results)
	for err := range errs {
		require.NoError(t, err)
	}
	values := make([]int, 0, workers)
	for n := range results {
		values = append(values, suffix(n))
	}
	require.Len(t, values, workers)
	sort.Ints(values)
	for i, v := range values {
		require.Equal(t, start+4+i, v)
	}
	// Concurrent retries for one source must return exactly one number.
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var n string
			err := db.QueryRowContext(ctx, `SELECT assign_recharge_record_number('redeem',9999,'2026-12-11 08:45:00+00')`).Scan(&n)
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, start+4+workers, suffix(number("redeem", 9999)))
	var last int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT last_value FROM recharge_number_counters WHERE hour_start='2026-12-11 16:00:00'`).Scan(&last))
	require.Equal(t, start+4+workers, last)
}
