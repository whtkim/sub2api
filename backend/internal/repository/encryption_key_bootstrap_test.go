package repository

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/ent/securitysecret"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestEncryptionKeyRestartRestoreAndMismatch(t *testing.T) {
	ctx := context.Background()
	t.Setenv("DATA_DIR", t.TempDir())
	client, db := newBootstrapTestDB(t)
	first := &config.Config{}
	require.NoError(t, ensureEncryptionKey(ctx, client, db, first))
	require.True(t, first.Totp.EncryptionKeyConfigured)
	info, err := os.Stat(encryptionKeyPath())
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0600), info.Mode().Perm())
	stored, err := client.SecuritySecret.Query().Where(securitysecret.KeyEQ(encryptionKeyFingerprint)).Only(ctx)
	require.NoError(t, err)
	require.NotEqual(t, first.Totp.EncryptionKey, stored.Value)
	enc, err := NewAESEncryptor(first)
	require.NoError(t, err)
	link, err := enc.Encrypt("test-node")
	require.NoError(t, err)
	restart := &config.Config{}
	require.NoError(t, ensureEncryptionKey(ctx, client, db, restart))
	require.Equal(t, first.Totp, restart.Totp)

	t.Setenv("DATA_DIR", t.TempDir())
	require.ErrorIs(t, ensureEncryptionKey(ctx, client, db, &config.Config{}), errRestoreEncryptionKey)
	require.NoFileExists(t, encryptionKeyPath())
	wrong := &config.Config{}
	wrong.Totp.EncryptionKey = strings.Repeat("ab", 32)
	require.ErrorIs(t, ensureEncryptionKey(ctx, client, db, wrong), errRestoreEncryptionKey)
	restore := &config.Config{}
	restore.Totp.EncryptionKey = strings.ToUpper(first.Totp.EncryptionKey)
	require.NoError(t, ensureEncryptionKey(ctx, client, db, restore))
	require.NoFileExists(t, encryptionKeyPath())
	dec, err := NewAESEncryptor(restore)
	require.NoError(t, err)
	got, err := dec.Decrypt(link)
	require.NoError(t, err)
	require.Equal(t, "test-node", got)
}

func TestEncryptionKeyLegacyXray(t *testing.T) {
	ctx := context.Background()
	t.Setenv("DATA_DIR", t.TempDir())
	client, db := newBootstrapTestDB(t)
	cfg := &config.Config{}
	cfg.Totp.EncryptionKey = strings.Repeat("ac", 32)
	enc, err := NewAESEncryptor(cfg)
	require.NoError(t, err)
	cipher, err := enc.Encrypt("test-subscription")
	require.NoError(t, err)
	sub, err := client.XraySubscription.Create().SetName("test").SetSourceHash("hash").SetSourceCipher(cipher).Save(ctx)
	require.NoError(t, err)
	require.NotContains(t, sub.String(), cipher)
	require.ErrorIs(t, ensureEncryptionKey(ctx, client, db, &config.Config{}), errRestoreEncryptionKey)
	require.NoFileExists(t, encryptionKeyPath())
	wrong := &config.Config{}
	wrong.Totp.EncryptionKey = strings.Repeat("bc", 32)
	require.ErrorIs(t, ensureEncryptionKey(ctx, client, db, wrong), errRestoreEncryptionKey)
	require.NoError(t, ensureEncryptionKey(ctx, client, db, cfg))
	require.True(t, cfg.Totp.EncryptionKeyConfigured)
	require.NoFileExists(t, encryptionKeyPath())

	proxy, err := client.Proxy.Create().SetName("node").SetProtocol("xray").SetHost("localhost").SetPort(443).Save(ctx)
	require.NoError(t, err)
	node, err := client.XrayNode.Create().SetID(proxy.ID).SetNodeKey("node").SetLinkCipher(cipher).SetSubscription(sub).Save(ctx)
	require.NoError(t, err)
	require.NotContains(t, node.String(), cipher)
	require.Equal(t, proxy.ID, node.ID)
	require.NoError(t, client.XraySubscription.DeleteOne(sub).Exec(ctx))
	node, err = client.XrayNode.Get(ctx, proxy.ID)
	require.NoError(t, err)
	require.Nil(t, node.SubscriptionID)
	require.EqualValues(t, 1, node.Revision)
}

func TestEncryptionKeyCorruptOrInsecureFile(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	client, db := newBootstrapTestDB(t)
	path := encryptionKeyPath()
	for _, value := range []string{"", "short", strings.Repeat("z", 64)} {
		require.NoError(t, os.WriteFile(path, []byte(value), 0600))
		require.Error(t, ensureEncryptionKey(context.Background(), client, db, &config.Config{}))
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, value, string(data))
	}
	require.NoError(t, os.Chmod(path, 0644))
	_, err := readEncryptionKey(path)
	require.ErrorContains(t, err, "0600")
}

func TestEncryptionKeyConcurrentPublish(t *testing.T) {
	const n = 12
	path := filepath.Join(t.TempDir(), "data", encryptionKeyFile)
	var wg sync.WaitGroup
	keys := make([]string, n)
	errs := make([]error, n)
	for i := range keys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			keys[i], errs[i] = createEncryptionKey(path)
		}()
	}
	wg.Wait()
	for i := range keys {
		require.NoError(t, errs[i])
		require.Len(t, keys[i], 64)
		require.Equal(t, keys[0], keys[i])
	}
	files, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	require.Len(t, files, 1)
}
