package repository

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/ent/group"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestKiroBootstrapGroup(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	require.NoError(t, ensureKiroGroup(ctx, client, config.KiroConfig{}))
	require.Zero(t, client.Group.Query().CountX(ctx))
	cfg := config.KiroConfig{BootstrapModels: []string{"haiku"}}
	require.ErrorContains(t, ensureKiroGroup(ctx, client, cfg), "KIRO_BOOTSTRAP_GROUP")
	cfg.BootstrapGroup = " kiro "
	cfg.BootstrapModels = []string{"  "}
	require.Error(t, ensureKiroGroup(ctx, client, cfg))
	cfg.BootstrapModels = []string{" claude-* ", "CLAUDE-*", "auto"}
	require.NoError(t, ensureKiroGroup(ctx, client, cfg))
	g := client.Group.Query().Where(group.NameEQ("kiro")).OnlyX(ctx)
	require.Equal(t, "anthropic", g.Platform)
	require.Equal(t, domain.GroupModelAllowlist{Enabled: true, Models: []string{"claude-*", "auto"}}, g.ModelAllowlist)
	updated := domain.GroupModelAllowlist{Enabled: true, Models: []string{"admin-choice"}}
	g.Update().SetModelAllowlist(updated).SetRateMultiplier(1.5).ExecX(ctx)
	require.NoError(t, ensureKiroGroup(ctx, client, cfg))
	g = client.Group.Query().OnlyX(ctx)
	require.Equal(t, updated, g.ModelAllowlist)
	require.Equal(t, 1.5, g.RateMultiplier)
	g.Update().SetPlatform("openai").ExecX(ctx)
	require.ErrorContains(t, ensureKiroGroup(ctx, client, cfg), "expected anthropic")
	require.Equal(t, "openai", client.Group.Query().OnlyX(ctx).Platform)
}
