-- Keep selectable channels independently of the lifetime of individual codes.
CREATE TABLE IF NOT EXISTS redeem_code_channels (
    name VARCHAR(100) PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO redeem_code_channels (name)
VALUES ('网站'), ('淘宝'), ('闲鱼'), ('拼多多')
ON CONFLICT (name) DO NOTHING;

INSERT INTO redeem_code_channels (name)
SELECT DISTINCT BTRIM(channel) FROM redeem_codes WHERE BTRIM(channel) <> ''
ON CONFLICT (name) DO NOTHING;
