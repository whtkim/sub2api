package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xray"
)

type XrayService struct {
	db         *sql.DB
	cipher     SecretEncryptor
	configured bool
	fetch      func(context.Context, string) (string, error)
	running    sync.Map
	cancel     context.CancelFunc
	done       chan struct{}
}

type XraySubscription struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	RefreshedAt time.Time `json:"refreshed_at"`
	Failed      bool      `json:"failed"`
}

type XrayResult struct {
	Created   int `json:"created"`
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
}

var currentXray atomic.Pointer[XrayService]

func NewXrayService(db *sql.DB, cipher SecretEncryptor, cfg *config.Config) *XrayService {
	ctx, cancel := context.WithCancel(context.Background())
	s := &XrayService{db: db, cipher: cipher, configured: cfg.Totp.EncryptionKeyConfigured, fetch: xray.Fetch, cancel: cancel, done: make(chan struct{})}
	currentXray.Store(s)
	go s.run(ctx)
	return s
}

func (s *XrayService) Stop() {
	if s == nil {
		return
	}
	currentXray.CompareAndSwap(s, nil)
	s.cancel()
	<-s.done
	s.running.Range(func(k, v any) bool { s.invalidate(k.(int64)); return true })
}

func (s *XrayService) Subscriptions(ctx context.Context) ([]XraySubscription, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,name,refreshed_at,failed FROM xray_subscriptions ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []XraySubscription{}
	for rows.Next() {
		var sub XraySubscription
		if err = rows.Scan(&sub.ID, &sub.Name, &sub.RefreshedAt, &sub.Failed); err != nil {
			return nil, err
		}
		result = append(result, sub)
	}
	return result, rows.Err()
}

// Detach the nodes so deleting a feed never breaks account bindings.
func (s *XrayService) Unsubscribe(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM xray_subscriptions WHERE id=$1", id)
	return err
}

func (s *XrayService) Refresh(ctx context.Context, id int64) (result XrayResult, err error) {
	var encrypted string
	if err = s.db.QueryRowContext(ctx, "SELECT source_cipher FROM xray_subscriptions WHERE id=$1", id).Scan(&encrypted); err != nil {
		return
	}
	defer func() {
		if err != nil {
			_, _ = s.db.ExecContext(ctx, "UPDATE xray_subscriptions SET failed=true,next_refresh=now()+interval '30 minutes' WHERE id=$1", id)
		}
	}()
	source, err := s.cipher.Decrypt(encrypted)
	if err != nil {
		return
	}
	return s.Import(ctx, "", source, "", id)
}

var ErrXrayKey = errors.New("configure a fixed TOTP_ENCRYPTION_KEY before importing Xray nodes")
var ErrXraySource = errors.New("invalid Xray subscription or node list")

type xrayInput struct {
	node      xray.Node
	key, link string
}

func parseXrayInputs(raw string, subscription bool) ([]xrayInput, error) {
	return parseXrayInputsWithOptions(raw, subscription, false)
}

func parseXrayInputsWithOptions(raw string, subscription, allowUnverified bool) ([]xrayInput, error) {
	lines, err := xray.Lines(raw)
	if err != nil {
		return nil, ErrXraySource
	}
	seen := make(map[string]bool)
	inputs := make([]xrayInput, 0, len(lines))
	for i, line := range lines {
		node, err := xray.ParseWithOptions(line, allowUnverified && !subscription)
		if errors.Is(err, xray.ErrUnverifiedTLS) {
			return nil, fmt.Errorf("%w (unverified AnyTLS on line %d)", ErrXraySource, i+1)
		}
		if errors.Is(err, xray.ErrUnsupported) {
			return nil, fmt.Errorf("%w (unsupported protocol on line %d)", ErrXraySource, i+1)
		}
		if err != nil {
			return nil, fmt.Errorf("%w (line %d)", ErrXraySource, i+1)
		}
		key := fmt.Sprintf("%x", sha256.Sum256([]byte(line)))
		if subscription {
			key = node.Key()
		}
		if seen[key] {
			if subscription {
				return nil, fmt.Errorf("%w (duplicate node name on line %d)", ErrXraySource, i+1)
			}
			continue
		}
		seen[key] = true
		inputs = append(inputs, xrayInput{node, key, line})
	}
	return inputs, nil
}

func (s *XrayService) Import(ctx context.Context, raw, source, name string, id int64) (result XrayResult, err error) {
	return s.ImportWithOptions(ctx, raw, source, name, id, false)
}

func (s *XrayService) ImportWithOptions(ctx context.Context, raw, source, name string, id int64, allowUnverified bool) (result XrayResult, err error) {
	if !s.configured {
		return result, ErrXrayKey
	}
	source = strings.TrimSpace(source)
	name = strings.TrimSpace(name)
	if (source == "") == (strings.TrimSpace(raw) == "") || (source != "" && id == 0 && (name == "" || len(name) > 100)) {
		return result, ErrXraySource
	}
	if source != "" {
		raw, err = s.fetch(ctx, source)
		if err != nil {
			return result, fmt.Errorf("%w (public HTTPS required)", ErrXraySource)
		}
	}
	inputs, err := parseXrayInputsWithOptions(raw, source != "", allowUnverified)
	if err != nil {
		return result, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	// Serialize imports across replicas, including initial subscription creation.
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(78143256)"); err != nil {
		return result, err
	}
	var subID *int64
	if source != "" {
		if id == 0 {
			enc, e := s.cipher.Encrypt(source)
			if e != nil {
				return result, e
			}
			err = tx.QueryRowContext(ctx, `INSERT INTO xray_subscriptions(name,source_hash,source_cipher)
 VALUES($1,$2,$3) ON CONFLICT(source_hash) DO UPDATE SET name=excluded.name RETURNING id`, name, fmt.Sprintf("%x", sha256.Sum256([]byte(source))), enc).Scan(&id)
			if err != nil {
				return result, err
			}
		}
		subID = &id
		err = tx.QueryRowContext(ctx, `UPDATE xray_subscriptions SET failed=false,refreshed_at=now(),next_refresh=now()+interval '6 hours' WHERE id=$1 RETURNING id`, id).Scan(&id)
		if err != nil {
			return result, err
		}
	}
	var changed []int64
	for _, input := range inputs {
		pid, e := s.upsert(ctx, tx, subID, input, &result)
		if e != nil {
			return XrayResult{}, e
		}
		if pid != 0 {
			changed = append(changed, pid)
		}
	}
	if err = tx.Commit(); err != nil {
		return XrayResult{}, err
	}
	for _, pid := range changed {
		s.invalidate(pid)
	}
	return result, nil
}

func (s *XrayService) upsert(ctx context.Context, tx *sql.Tx, subID *int64, in xrayInput, result *XrayResult) (int64, error) {
	var pid int64
	var encrypted string
	err := tx.QueryRowContext(ctx, `SELECT n.proxy_id,n.link_cipher FROM xray_nodes n JOIN proxies p ON p.id=n.proxy_id
 WHERE n.subscription_id IS NOT DISTINCT FROM $1::bigint AND n.node_key=$2 AND p.deleted_at IS NULL FOR UPDATE`, subID, in.key).Scan(&pid, &encrypted)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if pid != 0 {
		old, e := s.cipher.Decrypt(encrypted)
		if e != nil {
			return 0, e
		}
		if old == in.link {
			result.Unchanged++
			return 0, nil
		}
	}
	enc, err := s.cipher.Encrypt(in.link)
	if err != nil {
		return 0, err
	}
	if pid == 0 {
		err = tx.QueryRowContext(ctx, `INSERT INTO proxies(name,protocol,host,port) VALUES($1,'xray',$2,$3) RETURNING id`, in.node.Name, in.node.Host, in.node.Port).Scan(&pid)
		if err != nil {
			return 0, err
		}
		result.Created++
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE proxies SET host=$2,port=$3,updated_at=now() WHERE id=$1`, pid, in.node.Host, in.node.Port)
		if err != nil {
			return 0, err
		}
		result.Updated++
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO xray_nodes(proxy_id,subscription_id,node_key,link_cipher) VALUES($1,$2,$3,$4)
 ON CONFLICT(proxy_id) DO UPDATE SET link_cipher=excluded.link_cipher,revision=xray_nodes.revision+1`, pid, subID, in.key, enc)
	return pid, err
}
