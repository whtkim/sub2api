package service

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/migrations"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

type xrayTestCipher struct{}

func (xrayTestCipher) Encrypt(v string) (string, error) {
	return base64.StdEncoding.EncodeToString([]byte(v)), nil
}
func (xrayTestCipher) Decrypt(v string) (string, error) {
	b, e := base64.StdEncoding.DecodeString(v)
	return string(b), e
}

func TestXrayImportInputs(t *testing.T) {
	const link = "trojan://secret@1.1.1.1:443#first"
	inputs, err := parseXrayInputs(base64.StdEncoding.EncodeToString([]byte(link+"\n"+link)), false)
	require.NoError(t, err)
	require.Len(t, inputs, 1)
	_, err = parseXrayInputs(link+"\n"+link, true)
	require.ErrorIs(t, err, ErrXraySource)
	_, err = parseXrayInputs(link+"\ninvalid", true)
	require.ErrorIs(t, err, ErrXraySource)
	require.NotContains(t, err.Error(), "secret")
}

func TestXrayPostgres(t *testing.T) {
	dsn := os.Getenv("XRAY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("XRAY_TEST_DATABASE_URL is not configured")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	// Keep the migration and proxy fixture in the connection's temporary schema.
	_, err = db.Exec("CREATE TEMP TABLE proxies(id BIGSERIAL PRIMARY KEY,name VARCHAR(100),protocol VARCHAR(20),host VARCHAR(255),port int,status text default 'active',deleted_at timestamptz,updated_at timestamptz)")
	require.NoError(t, err)
	migration, err := migrations.FS.ReadFile("256_xray_nodes.sql")
	require.NoError(t, err)
	_, err = db.Exec(strings.ReplaceAll(string(migration), "CREATE TABLE", "CREATE TEMP TABLE"))
	require.NoError(t, err)
	cfg := &config.Config{}
	cfg.Totp.EncryptionKeyConfigured = true
	s := NewXrayService(db, xrayTestCipher{}, cfg)
	defer s.Stop()
	ctx := context.Background()
	raw := "trojan://secret@1.1.1.1:443#A\ntrojan://second@8.8.8.8:443#B"
	s.fetch = func(context.Context, string) (string, error) { return raw, nil }
	result, err := s.Import(ctx, "", "https://example.org/feed", "sample", 0)
	require.NoError(t, err)
	require.Equal(t, 2, result.Created)
	subs, err := s.Subscriptions(ctx)
	require.NoError(t, err)
	require.Len(t, subs, 1)
	var a, b Account
	for i, account := range []*Account{&a, &b} {
		p := &Proxy{Protocol: "xray"}
		require.NoError(t, db.QueryRow("SELECT id FROM proxies WHERE name=$1", fmt.Sprintf("%c", 'A'+i)).Scan(&p.ID))
		account.Proxy, account.ProxyID = p, &p.ID
	}
	ua, ub := a.Proxy.URL(), b.Proxy.URL()
	require.NotEqual(t, unavailableXray, ua)
	require.NotEqual(t, unavailableXray, ub)
	require.NotEqual(t, ua, ub)
	raw = strings.Replace(raw, "secret", "new", 1)
	result, err = s.Refresh(ctx, subs[0].ID)
	require.NoError(t, err)
	require.Equal(t, XrayResult{Updated: 1, Unchanged: 1}, result)
	next := a.Proxy.URL()
	require.NotEqual(t, ua, next)
	require.NotEqual(t, unavailableXray, next)
	require.Equal(t, ub, b.Proxy.URL())
	raw = "bad feed"
	_, err = s.Refresh(ctx, subs[0].ID)
	require.ErrorIs(t, err, ErrXraySource)
	require.Equal(t, next, a.Proxy.URL())
	require.NoError(t, s.Unsubscribe(ctx, subs[0].ID))
	s.invalidate(a.Proxy.ID)
	require.NotEqual(t, unavailableXray, a.Proxy.URL())
}
