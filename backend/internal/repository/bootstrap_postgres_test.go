//go:build bootstraptest

package repository

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

// Run against an isolated local cluster, never an existing application database.
func TestBootstrapPostgresLifecycle(t *testing.T) {
	socket := os.Getenv("BOOTSTRAP_TEST_PG_SOCKET")
	if socket == "" {
		t.Skip("set BOOTSTRAP_TEST_PG_SOCKET to an isolated PostgreSQL socket directory")
	}
	require.True(t, filepath.IsAbs(socket))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	server := config.DatabaseConfig{Host: socket, Port: 5432, User: "postgres", DBName: "postgres", SSLMode: "disable"}
	root, err := sql.Open("postgres", server.DSN())
	require.NoError(t, err)
	defer root.Close()
	newDatabase := func() (string, *sql.DB) {
		name := fmt.Sprintf("bootstrap_%d", time.Now().UnixNano())
		_, err := root.ExecContext(ctx, "CREATE DATABASE "+name)
		require.NoError(t, err)
		cfg := server
		cfg.DBName = name
		db, err := sql.Open("postgres", cfg.DSN())
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = db.Close()
			cleanup, err := sql.Open("postgres", server.DSN())
			require.NoError(t, err)
			defer cleanup.Close()
			_, err = cleanup.Exec("DROP DATABASE " + name)
			require.NoError(t, err)
		})
		return name, db
	}
	clientFor := func(db *sql.DB) *ent.Client {
		client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
		t.Cleanup(func() { _ = client.Close() })
		return client
	}
	freshName, fresh := newDatabase()
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("CONFIG_FILE", "")
	t.Setenv("TOTP_ENCRYPTION_KEY", "")
	t.Setenv("KIRO_BOOTSTRAP_GROUP", "kiro")
	t.Setenv("KIRO_BOOTSTRAP_MODELS", "claude-*,auto")
	t.Setenv("KIRO_DEFAULT_CREDIT_PRICE", "0.025")
	t.Setenv("KIRO_DEFAULT_MODEL_MAPPING", `{"test":"upstream"}`)
	start := func() string {
		cfg, err := config.LoadForBootstrap()
		require.NoError(t, err)
		cfg.Database.Host, cfg.Database.Port = server.Host, server.Port
		cfg.Database.User, cfg.Database.Password = server.User, ""
		cfg.Database.SSLMode = server.SSLMode
		cfg.Database.DBName = freshName
		client, _, err := InitEnt(cfg)
		require.NoError(t, err)
		defer client.Close()
		require.True(t, cfg.Totp.EncryptionKeyConfigured)
		require.Equal(t, 0.025, service.KiroNewAccountPrice(cfg))
		require.Equal(t, "upstream", cfg.Kiro.DefaultModelMapping["test"])
		return cfg.Totp.EncryptionKey
	}
	original := start()
	_, err = fresh.Exec("UPDATE groups SET rate_multiplier=1.5 WHERE name='kiro'")
	require.NoError(t, err)
	require.True(t, original == start(), "startup must reuse the key")
	var count int
	require.NoError(t, fresh.QueryRow(`SELECT count(*) FROM groups WHERE name='kiro'
		AND platform='anthropic' AND rate_multiplier=1.5
		AND model_allowlist='{"enabled":true,"models":["claude-*","auto"]}'::jsonb`).Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, fresh.QueryRow("SELECT count(*) FROM schema_migrations").Scan(&count))
	files, err := fs.Glob(migrations.FS, "*.sql")
	require.NoError(t, err)
	require.Len(t, files, count)
	t.Logf("fresh database: %d migrations, second startup clean", count)

	name, db := newDatabase()
	subset := fstest.MapFS{}
	applyThrough := func(limit string) {
		for _, file := range files {
			if file < limit {
				data, err := migrations.FS.ReadFile(file)
				require.NoError(t, err)
				subset[file] = &fstest.MapFile{Data: data}
			}
		}
		require.NoError(t, applyMigrationsFS(ctx, db, subset))
	}
	applyThrough("256_")
	_, err = db.Exec(`
		INSERT INTO groups(id,name,platform) VALUES (901,'kiro','kiro');
		INSERT INTO accounts(id,name,platform,type) VALUES (902,'test','kiro','oauth');
		INSERT INTO account_groups(account_id,group_id) VALUES (902,901);
		INSERT INTO users(id,email,password_hash) VALUES (903,'fixture@example.test','unused');
		INSERT INTO api_keys(id,user_id,key,name,group_id) VALUES (904,903,'test-only','test',901);
		INSERT INTO usage_logs(id,user_id,api_key_id,account_id,request_id,model,account_rate_multiplier,actual_cost)
		VALUES (905,903,904,902,'metered','test',2,1),(906,903,904,902,'legacy','test',2,1),(907,903,904,902,'zero','test',2,1);
	`)
	require.NoError(t, err)
	applyThrough("259_")
	_, err = db.Exec("UPDATE usage_logs SET kiro_credits=CASE WHEN id=905 THEN 0.25 ELSE 0 END WHERE id IN (905,907)")
	require.NoError(t, err)
	require.NoError(t, ApplyMigrations(ctx, db))
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM accounts a JOIN account_groups ag ON ag.account_id=a.id
		JOIN groups g ON g.id=ag.group_id JOIN api_keys k ON k.group_id=g.id
		WHERE a.id=902 AND g.id=901 AND k.id=904 AND a.type='kiro' AND a.platform='anthropic' AND g.platform='anthropic'`).Scan(&count))
	require.Equal(t, 1, count)
	client := clientFor(db)
	for _, id := range []int64{905, 906, 907} {
		row, err := client.UsageLog.Get(ctx, id)
		require.NoError(t, err)
		require.Equal(t, 1.0, row.ActualCost)
		if id == 906 {
			require.Nil(t, row.KiroCredits)
			require.Nil(t, row.KiroCreditPrice)
			require.Equal(t, 2.0, *row.AccountRateMultiplier)
			continue
		}
		want := 0.0
		if id == 905 {
			want = 0.25
		}
		require.Equal(t, want, *row.KiroCredits)
		require.Equal(t, 0.04, *row.KiroCreditPrice)
		require.Equal(t, want*0.04, *row.AccountStatsCost)
		require.Nil(t, row.AccountRateMultiplier)
	}
	t.Log("upgrade through 255, 258 and current: bindings, NULL/zero, cost and user debit verified")

	t.Setenv("DATA_DIR", t.TempDir())
	cfg := &config.Config{}
	require.NoError(t, ensureEncryptionKey(ctx, client, db, cfg))
	importNode := func(db *sql.DB, cfg *config.Config, want service.XrayResult) {
		enc, err := NewAESEncryptor(cfg)
		require.NoError(t, err)
		xray := service.NewXrayService(db, enc, cfg)
		defer xray.Stop()
		result, err := xray.Import(ctx, "trojan://sample@1.1.1.1:443#fixture", "", "", 0)
		require.NoError(t, err)
		require.Equal(t, want, result)
	}
	importNode(db, cfg, service.XrayResult{Created: 1})
	restarted := &config.Config{}
	require.NoError(t, ensureEncryptionKey(ctx, client, db, restarted))
	importNode(db, restarted, service.XrayResult{Unchanged: 1})

	dump, err := exec.CommandContext(ctx, "pg_dump", "-h", socket, "-p", "5432", "-U", "postgres", "--no-owner", "--no-acl", name).Output()
	require.NoError(t, err)
	require.False(t, bytes.Contains(dump, []byte(cfg.Totp.EncryptionKey)))
	restoreName, restored := newDatabase()
	restore := exec.CommandContext(ctx, "psql", "-Xq", "-h", socket, "-p", "5432", "-U", "postgres", "-v", "ON_ERROR_STOP=1", restoreName)
	restore.Stdin = bytes.NewReader(dump)
	out, err := restore.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.NoError(t, ApplyMigrations(ctx, restored))
	restoredClient := clientFor(restored)
	t.Setenv("DATA_DIR", t.TempDir())
	require.ErrorIs(t, ensureEncryptionKey(ctx, restoredClient, restored, &config.Config{}), errRestoreEncryptionKey)
	require.NoFileExists(t, encryptionKeyPath())
	require.NoError(t, os.WriteFile(encryptionKeyPath(), []byte(cfg.Totp.EncryptionKey), 0600))
	recovered := &config.Config{}
	require.NoError(t, ensureEncryptionKey(ctx, restoredClient, restored, recovered))
	importNode(restored, recovered, service.XrayResult{Unchanged: 1})
	t.Log("pg_dump/psql restore: missing key rejected, original key decrypted Xray node")
}
