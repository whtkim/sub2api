package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/group"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Only seed a missing group. Administrators own later edits and bindings.
func ensureKiroGroup(ctx context.Context, client *ent.Client, cfg config.KiroConfig) error {
	name := strings.TrimSpace(cfg.BootstrapGroup)
	if name == "" {
		if len(cfg.BootstrapModels) != 0 {
			return errors.New("KIRO_BOOTSTRAP_MODELS requires KIRO_BOOTSTRAP_GROUP")
		}
		return nil
	}
	allow, err := (service.GroupModelAllowlist{
		Enabled: len(cfg.BootstrapModels) != 0,
		Models:  cfg.BootstrapModels,
	}).Normalize()
	if err != nil {
		return err
	}
	lookup := func() (*ent.Group, error) {
		return client.Group.Query().Where(group.NameEQ(name), group.DeletedAtIsNil()).
			Select(group.FieldPlatform).Only(ctx)
	}
	g, err := lookup()
	if ent.IsNotFound(err) {
		g, err = client.Group.Create().
			SetName(name).
			SetDescription("Kiro").
			SetPlatform(service.PlatformAnthropic).
			SetStatus(service.StatusActive).
			SetSubscriptionType(service.SubscriptionTypeStandard).
			SetRateMultiplier(1).
			SetIsExclusive(false).
			SetAllowImageGeneration(false).
			SetModelAllowlist(service.DomainGroupModelAllowlist(allow)).
			Save(ctx)
		if ent.IsConstraintError(err) {
			// A concurrent instance may have created the group.
			if existing, lookupErr := lookup(); lookupErr == nil {
				g, err = existing, nil
			}
		}
	}
	if err != nil {
		return err
	}
	if g.Platform != service.PlatformAnthropic {
		return fmt.Errorf("group %q already belongs to %s, expected anthropic", name, g.Platform)
	}
	return nil
}
