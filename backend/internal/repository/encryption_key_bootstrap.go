package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/securitysecret"
	"github.com/Wei-Shaw/sub2api/internal/config"
)

const (
	encryptionKeyFile        = ".totp-encryption.key"
	encryptionKeyFingerprint = "totp_encryption_key_sha256"
)

var errRestoreEncryptionKey = errors.New("restore the original TOTP_ENCRYPTION_KEY or .totp-encryption.key from the matching backup")

func encryptionKeyPath() string {
	dir := strings.TrimSpace(os.Getenv("DATA_DIR"))
	if dir == "" {
		if info, err := os.Stat("/app/data"); err == nil && info.IsDir() {
			dir = "/app/data"
		} else {
			dir = "."
		}
	}
	return filepath.Join(dir, encryptionKeyFile)
}

func readEncryptionKey(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 128 {
		return "", fmt.Errorf("expected a private regular file (0600) at %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// Publish only a complete, synced key. A competing initializer must read
// the winner's file, never replace it with a different key.
func createEncryptionKey(path string) (string, error) {
	key, err := generateHexSecret(32)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, encryptionKeyFile+".*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(key + "\n")
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	if err := os.Link(f.Name(), path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return readEncryptionKey(path)
		}
		return "", err
	}
	slog.Warn("Generated a persistent encryption key. Back it up separately from PostgreSQL", "path", path)
	return key, nil
}

// The key stays outside the database. Store only a verifier so a restored
// database or a second replica cannot silently start using a different key.
func ensureEncryptionKey(ctx context.Context, client *ent.Client, db *sql.DB, cfg *config.Config) error {
	stored, err := client.SecuritySecret.Query().Where(securitysecret.KeyEQ(encryptionKeyFingerprint)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	var samples [3]sql.NullString
	if stored == nil {
		// Pre-verifier installations may already have encrypted data.
		err := db.QueryRowContext(ctx, `SELECT
			(SELECT link_cipher FROM xray_nodes LIMIT 1),
			(SELECT source_cipher FROM xray_subscriptions LIMIT 1),
			(SELECT totp_secret_encrypted FROM users WHERE totp_secret_encrypted <> '' LIMIT 1)`).
			Scan(&samples[0], &samples[1], &samples[2])
		if err != nil {
			return fmt.Errorf("check existing encrypted data: %w", err)
		}
	}
	key := strings.TrimSpace(cfg.Totp.EncryptionKey)
	if key == "" {
		path := encryptionKeyPath()
		key, err = readEncryptionKey(path)
		if errors.Is(err, os.ErrNotExist) {
			if stored != nil || samples[0].Valid || samples[1].Valid || samples[2].Valid {
				return errRestoreEncryptionKey
			}
			key, err = createEncryptionKey(path)
		}
		if err != nil {
			return fmt.Errorf("load persistent key (or set TOTP_ENCRYPTION_KEY): %w", err)
		}
	}
	raw, err := hex.DecodeString(key)
	if err != nil || len(raw) != 32 {
		return errors.New("TOTP_ENCRYPTION_KEY or .totp-encryption.key must contain 64 hexadecimal characters")
	}
	digest := sha256.Sum256(raw)
	fingerprint := hex.EncodeToString(digest[:])
	if stored == nil {
		cipher := &AESEncryptor{key: raw}
		for _, sample := range samples {
			if sample.Valid {
				if _, err := cipher.Decrypt(sample.String); err != nil {
					return fmt.Errorf("cannot decrypt existing data: %w", errRestoreEncryptionKey)
				}
			}
		}
		saved, err := createSecuritySecretIfAbsent(ctx, client, encryptionKeyFingerprint, fingerprint)
		if err != nil {
			return fmt.Errorf("pin encryption key fingerprint: %w", err)
		}
		if saved != fingerprint {
			return errRestoreEncryptionKey
		}
	} else if stored.Value != fingerprint {
		return errRestoreEncryptionKey
	}
	cfg.Totp.EncryptionKey = key
	cfg.Totp.EncryptionKeyConfigured = true
	return nil
}
