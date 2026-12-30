//go:build bootstraptest

package repository

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// Run only inside deploy/test-bootstrap.mjs's isolated test container.
// Use the normal service and cipher without changing admin compliance state.
func TestBootstrapXrayRoundTrip(t *testing.T) {
	expected := os.Getenv("BOOTSTRAP_TEST_EXPECT")
	if expected == "" {
		t.Skip("requires deploy/test-bootstrap.mjs")
	}
	require.Contains(t, []string{"created", "unchanged"}, expected)
	require.True(t, strings.HasPrefix(os.Getenv("DATABASE_HOST"), "sub2api-test-"))
	cfg, err := config.LoadForBootstrap()
	require.NoError(t, err)
	if cfg.Totp.EncryptionKey == "" {
		cfg.Totp.EncryptionKey, err = readEncryptionKey(encryptionKeyPath())
		require.NoError(t, err)
		cfg.Totp.EncryptionKeyConfigured = true
	}
	db, err := sql.Open("postgres", cfg.Database.DSNWithTimezone(cfg.Timezone))
	require.NoError(t, err)
	defer db.Close()
	cipher, err := NewAESEncryptor(cfg)
	require.NoError(t, err)
	xray := service.NewXrayService(db, cipher, cfg)
	defer xray.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const link = "vless://12345678-1234-4234-8234-123456789abc@node.example.test:443?security=tls&type=tcp#fixture"
	result, err := xray.Import(ctx, link, "", "", 0)
	require.NoError(t, err)
	want := service.XrayResult{Created: 1}
	if expected == "unchanged" {
		want = service.XrayResult{Unchanged: 1}
	}
	require.Equal(t, want, result)
	var ciphertext string
	require.NoError(t, db.QueryRowContext(ctx, "SELECT link_cipher FROM xray_nodes").Scan(&ciphertext))
	require.NotContains(t, ciphertext, link)
	plain, err := cipher.Decrypt(ciphertext)
	require.NoError(t, err)
	require.Equal(t, link, plain)
}
