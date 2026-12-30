package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	gocache "github.com/patrickmn/go-cache"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

func fetchKiroModelIDs(ctx context.Context, repo AccountRepository, account *Account) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client, err := readyKiroClient(ctx, repo, account, false)
	if err != nil {
		return nil, errors.New("Kiro authentication failed")
	}
	ids, err := client.ListAvailableModels(ctx)
	if errors.Is(err, kiro.ErrModelsUnauthorized) && client.Credentials().RefreshToken != "" {
		client, err = readyKiroClient(ctx, repo, account, true)
		if err != nil {
			return nil, errors.New("Kiro token refresh failed")
		}
		return client.ListAvailableModels(ctx)
	}
	return ids, err
}

type kiroModelCatalog struct {
	ids       []string
	mapping   map[string]string
	refreshAt time.Time
	identity  string
}

var kiroCatalogs = gocache.New(time.Hour, 10*time.Minute)
var kiroCatalogFlight singleflight.Group

// Scheduler projections omit credentials and proxy metadata. Only the stable ID
// is shared with the full account. Validate the identity on full account reads.
func kiroCatalogKey(a *Account) string { return fmt.Sprint(a.ID) }

func kiroCatalogIdentity(a *Account) string {
	var proxy int64
	if a.ProxyID != nil {
		proxy = *a.ProxyID
	}
	c := kiroCredentialsFromAccount(a)
	if c.AccessToken == "" && c.RefreshToken == "" {
		return ""
	}
	return fmt.Sprintf("%d:%d:%q:%q:%q", a.ID, proxy, c.Region, c.UUID, c.ProfileARN)
}

func cachedKiroCatalog(a *Account) *kiroModelCatalog {
	v, _ := kiroCatalogs.Get(kiroCatalogKey(a))
	entry, _ := v.(*kiroModelCatalog)
	if identity := kiroCatalogIdentity(a); entry != nil && identity != "" && identity != entry.identity {
		return nil
	}
	return entry
}

func kiroCatalogCurrent(a *Account) bool {
	entry := cachedKiroCatalog(a)
	return entry != nil && time.Now().Before(entry.refreshAt)
}

func newKiroCatalog(ids []string) *kiroModelCatalog {
	mapping := make(map[string]string, len(ids))
	for _, id := range ids {
		mapping[id] = id
		if strings.HasPrefix(id, "claude-") {
			mapping[strings.ReplaceAll(id, ".", "-")] = id
		}
	}
	// Keep historical request aliases only when their target is still offered.
	for alias, target := range kiro.ModelMapping {
		if id, ok := mapping[target]; ok {
			mapping[alias] = id
		}
	}
	if id, ok := mapping["claude-sonnet-4.5"]; ok {
		mapping["claude-sonnet-4-5-20250929"] = id
	}
	return &kiroModelCatalog{ids: ids, mapping: mapping, refreshAt: time.Now().Add(5 * time.Minute)}
}

func loadKiroCatalog(ctx context.Context, repo AccountRepository, a *Account, force bool) (*kiroModelCatalog, error) {
	if !a.IsKiro() {
		return nil, errors.New("expected a Kiro account")
	}
	key := kiroCatalogKey(a)
	previous := cachedKiroCatalog(a)
	if !force && previous != nil && time.Now().Before(previous.refreshAt) {
		return previous, nil
	}
	result, err, _ := kiroCatalogFlight.Do(key, func() (result any, err error) {
		defer func() {
			if err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "Kiro model catalog unavailable", "account_id", a.ID, "error", err)
			}
		}()
		full := a
		if kiroCatalogIdentity(a) == "" || (a.ProxyID != nil && a.Proxy == nil) {
			if repo == nil {
				return nil, errors.New("missing Kiro account repository")
			}
			current, err := repo.GetByID(ctx, a.ID)
			if err != nil || !current.IsKiro() {
				return nil, errors.New("Kiro account unavailable")
			}
			full = current
		}
		ids, err := fetchKiroModelIDs(ctx, repo, full)
		if err != nil {
			return nil, err
		}
		catalog := newKiroCatalog(ids)
		catalog.identity = kiroCatalogIdentity(full)
		kiroCatalogs.SetDefault(key, catalog)
		return catalog, nil
	})
	if err != nil {
		if previous != nil && !force {
			return previous, nil
		}
		return nil, err
	}
	return result.(*kiroModelCatalog), nil
}

func (s *AccountTestService) FetchKiroAccountModels(ctx context.Context, a *Account, force bool) ([]string, error) {
	catalog, err := loadKiroCatalog(ctx, s.accountRepo, a, force)
	if err != nil {
		return nil, err
	}
	return append([]string{}, catalog.ids...), nil
}

func (s *GatewayService) kiroGroupModelIDs(ctx context.Context, accounts []Account) map[int64][]string {
	var group errgroup.Group
	group.SetLimit(4)
	var results map[int64][]string
	var entries []*kiroModelCatalog
	for i := range accounts {
		a := &accounts[i]
		if !a.IsKiro() {
			continue
		}
		if results == nil {
			results = make(map[int64][]string)
			entries = make([]*kiroModelCatalog, len(accounts))
		}
		group.Go(func() error {
			entries[i], _ = loadKiroCatalog(ctx, s.accountRepo, a, false)
			return nil
		})
	}
	_ = group.Wait()
	for i, entry := range entries {
		if entry != nil {
			results[accounts[i].ID] = entry.ids
		} else if accounts[i].IsKiro() {
			results[accounts[i].ID] = nil
		}
	}
	return results
}

// Prefer upstream IDs for broad wildcards. A narrower rule such as
// claude-opus-5-* can admit only the hyphenated alias of claude-opus-5.6.
func FilterKiroModelListing(ids []string, allow GroupModelAllowlist) []string {
	if !allow.Enabled {
		return ids
	}
	source := append([]string{}, ids...)
	catalog := newKiroCatalog(ids)
	for _, id := range ids {
		if !strings.HasPrefix(id, "claude-") || !strings.Contains(id, ".") || allow.Allows(id) {
			continue
		}
		source = append(source, strings.ReplaceAll(id, ".", "-"))
	}
	for _, id := range allow.Models {
		if target, ok := catalog.mapping[id]; ok && target != id {
			source = append(source, id)
		}
	}
	return allow.FilterForListing(source)
}
