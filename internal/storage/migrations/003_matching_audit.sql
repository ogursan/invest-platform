CREATE TABLE problems (
    id TEXT PRIMARY KEY,
    region_id TEXT NOT NULL REFERENCES users(id),
    title TEXT NOT NULL,
    description TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('published', 'matched')),
    match_id TEXT UNIQUE REFERENCES matches(id),
    created_at TEXT NOT NULL,
    CHECK ((status = 'published' AND match_id IS NULL) OR (status = 'matched' AND match_id IS NOT NULL))
);

CREATE TABLE solutions (
    id TEXT PRIMARY KEY,
    problem_id TEXT NOT NULL REFERENCES problems(id),
    technologist_id TEXT NOT NULL REFERENCES users(id),
    title TEXT NOT NULL,
    description TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('proposed', 'matched')),
    created_at TEXT NOT NULL,
    UNIQUE (problem_id, id)
);

CREATE TABLE matches (
    id TEXT PRIMARY KEY,
    problem_id TEXT NOT NULL UNIQUE REFERENCES problems(id),
    solution_id TEXT NOT NULL UNIQUE,
    expert_id TEXT NOT NULL REFERENCES users(id),
    status TEXT NOT NULL CHECK (status = 'confirmed'),
    created_at TEXT NOT NULL,
    FOREIGN KEY (problem_id, solution_id) REFERENCES solutions(problem_id, id)
);

CREATE TABLE outbox (
    event_id TEXT PRIMARY KEY,
    occurred_at TEXT NOT NULL,
    envelope TEXT NOT NULL,
    delivered INTEGER NOT NULL DEFAULT 0 CHECK (delivered IN (0, 1))
);
CREATE INDEX outbox_pending ON outbox(delivered, occurred_at, event_id);

CREATE TABLE audit_events (
    event_id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    occurred_at TEXT NOT NULL,
    problem_id TEXT NOT NULL REFERENCES problems(id),
    envelope TEXT NOT NULL
);
CREATE INDEX audit_events_problem ON audit_events(problem_id, occurred_at, event_id);
CREATE INDEX solutions_problem ON solutions(problem_id, created_at, id);
CREATE INDEX problems_region ON problems(region_id, created_at, id);
