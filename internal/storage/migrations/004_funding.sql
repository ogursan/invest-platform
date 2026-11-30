CREATE TABLE pools (
    id TEXT PRIMARY KEY,
    match_id TEXT NOT NULL UNIQUE REFERENCES matches(id),
    target_amount INTEGER NOT NULL CHECK (typeof(target_amount) = 'integer' AND target_amount > 0),
    funded_amount INTEGER NOT NULL DEFAULT 0 CHECK (typeof(funded_amount) = 'integer' AND funded_amount >= 0 AND funded_amount <= target_amount),
    status TEXT NOT NULL CHECK (status IN ('open', 'funded')),
    created_at TEXT NOT NULL,
    CHECK ((status = 'open' AND funded_amount < target_amount) OR (status = 'funded' AND funded_amount = target_amount))
);

CREATE TABLE investments (
    id TEXT PRIMARY KEY,
    pool_id TEXT NOT NULL REFERENCES pools(id),
    investor_id TEXT NOT NULL REFERENCES users(id),
    amount INTEGER NOT NULL CHECK (typeof(amount) = 'integer' AND amount > 0),
    status TEXT NOT NULL CHECK (status = 'accepted'),
    created_at TEXT NOT NULL
);
CREATE INDEX investments_pool ON investments(pool_id, created_at, id);
CREATE INDEX investments_owner ON investments(pool_id, investor_id);

CREATE TABLE investment_keys (
    pool_id TEXT NOT NULL REFERENCES pools(id),
    investor_id TEXT NOT NULL REFERENCES users(id),
    key TEXT NOT NULL,
    amount INTEGER NOT NULL CHECK (typeof(amount) = 'integer' AND amount > 0),
    investment_id TEXT NOT NULL UNIQUE REFERENCES investments(id),
    PRIMARY KEY (pool_id, investor_id, key)
);

ALTER TABLE audit_events ADD COLUMN pool_id TEXT REFERENCES pools(id);
CREATE INDEX audit_events_pool ON audit_events(pool_id, occurred_at, event_id);
