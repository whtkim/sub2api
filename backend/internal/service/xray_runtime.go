package service

import (
	"context"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/xray"
)

// Proxy.URL is also used on deserialized scheduler snapshots. Resolve by stable
// database ID here so no secrets or process-local addresses enter the snapshot.
type xrayEntry struct {
	sync.Mutex
	instance         *xray.Instance
	revision         int64
	checked, lastUse time.Time
}

// A non-empty, unusable proxy prevents clients interpreting a failure as direct.
const unavailableXray = "socks5h://127.0.0.1:0"

func xrayURL(id int64) string {
	s := currentXray.Load()
	if s == nil || !s.configured || id <= 0 {
		return unavailableXray
	}
	value, _ := s.running.LoadOrStore(id, &xrayEntry{})
	entry := value.(*xrayEntry)
	entry.Lock()
	defer entry.Unlock()
	if actual, _ := s.running.Load(id); actual != entry || s != currentXray.Load() {
		return unavailableXray
	}
	entry.lastUse = time.Now()
	if entry.instance != nil && time.Since(entry.checked) < 30*time.Second {
		return entry.instance.URL
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var encrypted string
	var revision int64
	var subscription bool
	err := s.db.QueryRowContext(ctx, `SELECT n.link_cipher,n.revision,n.subscription_id IS NOT NULL
 FROM xray_nodes n JOIN proxies p ON p.id=n.proxy_id
 WHERE p.id=$1 AND p.protocol='xray' AND p.deleted_at IS NULL AND p.status='active'`, id).Scan(&encrypted, &revision, &subscription)
	if err != nil {
		return unavailableXray
	}
	if entry.instance != nil && entry.revision == revision {
		entry.checked = time.Now()
		return entry.instance.URL
	}
	link, err := s.cipher.Decrypt(encrypted)
	if err != nil {
		return unavailableXray
	}
	// Only manually approved links can have an unverified flag in encrypted storage.
	node, err := xray.ParseWithOptions(link, !subscription)
	if err != nil || (subscription && node.Pin(ctx) != nil) {
		return unavailableXray
	}
	instance, err := node.Start()
	if err != nil {
		return unavailableXray
	}
	if entry.instance != nil {
		entry.instance.Close()
	}
	entry.instance, entry.revision, entry.checked = instance, revision, time.Now()
	return instance.URL
}

func (s *XrayService) invalidate(id int64) {
	if v, ok := s.running.LoadAndDelete(id); ok {
		entry := v.(*xrayEntry)
		entry.Lock()
		defer entry.Unlock()
		if entry.instance != nil {
			entry.instance.Close()
		}
	}
}

func (s *XrayService) run(ctx context.Context) {
	defer close(s.done)
	timer := time.NewTicker(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.running.Range(func(k, v any) bool {
				entry := v.(*xrayEntry)
				entry.Lock()
				if time.Since(entry.lastUse) > 15*time.Minute && s.running.CompareAndDelete(k, entry) && entry.instance != nil {
					entry.instance.Close()
				}
				entry.Unlock()
				return true
			})
			if !s.configured {
				continue
			}
			for range 10 {
				// Claim due feeds atomically so replicas do not all download the same URL.
				var id int64
				err := s.db.QueryRowContext(ctx, `UPDATE xray_subscriptions SET next_refresh=now()+interval '5 minutes'
 WHERE id=(SELECT id FROM xray_subscriptions WHERE next_refresh<=now() ORDER BY next_refresh LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING id`).Scan(&id)
				if err != nil {
					break
				}
				_, _ = s.Refresh(ctx, id)
			}
		}
	}
}
