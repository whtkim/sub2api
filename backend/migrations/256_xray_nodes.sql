CREATE TABLE IF NOT EXISTS xray_subscriptions (
    id BIGSERIAL PRIMARY KEY,
    name VARCHAR(100) NOT NULL,
    source_hash TEXT NOT NULL UNIQUE,
    source_cipher TEXT NOT NULL,
    refreshed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    next_refresh TIMESTAMPTZ NOT NULL DEFAULT now() + interval '6 hours',
    failed BOOLEAN NOT NULL DEFAULT false
);

CREATE TABLE IF NOT EXISTS xray_nodes (
    proxy_id BIGINT PRIMARY KEY REFERENCES proxies(id) ON DELETE CASCADE,
    subscription_id BIGINT REFERENCES xray_subscriptions(id) ON DELETE SET NULL,
    node_key TEXT NOT NULL,
    link_cipher TEXT NOT NULL,
    revision BIGINT NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS idx_xray_nodes_source ON xray_nodes(subscription_id, node_key);
