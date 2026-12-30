-- Keep account/group IDs, proxy links, API keys, soft deletes and usage history intact.
UPDATE accounts SET platform = 'anthropic', type = 'kiro', updated_at = NOW()
WHERE platform = 'kiro' AND type IN ('oauth', 'kiro');

UPDATE groups SET platform = 'anthropic', updated_at = NOW()
WHERE platform = 'kiro';
