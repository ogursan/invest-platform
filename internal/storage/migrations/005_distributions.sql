CREATE TABLE distributions (
    id TEXT PRIMARY KEY,
    pool_id TEXT NOT NULL REFERENCES pools(id),
    profit_amount INTEGER NOT NULL CHECK (typeof(profit_amount) = 'integer' AND profit_amount > 0),
    total_invested INTEGER NOT NULL CHECK (typeof(total_invested) = 'integer' AND total_invested > 0),
    status TEXT NOT NULL CHECK (status = 'completed'),
    created_at TEXT NOT NULL
);
CREATE INDEX distributions_pool ON distributions(pool_id, created_at, id);

CREATE TABLE payouts (
    distribution_id TEXT NOT NULL REFERENCES distributions(id),
    investor_id TEXT NOT NULL REFERENCES users(id),
    invested_amount INTEGER NOT NULL CHECK (typeof(invested_amount) = 'integer' AND invested_amount > 0),
    amount INTEGER NOT NULL CHECK (typeof(amount) = 'integer' AND amount >= 0),
    PRIMARY KEY (distribution_id, investor_id)
);

CREATE TABLE profit_keys (
    pool_id TEXT NOT NULL REFERENCES pools(id),
    key TEXT NOT NULL,
    amount INTEGER NOT NULL CHECK (typeof(amount) = 'integer' AND amount > 0),
    distribution_id TEXT NOT NULL UNIQUE REFERENCES distributions(id),
    PRIMARY KEY (pool_id, key)
);
