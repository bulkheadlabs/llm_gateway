-- One row per /v1/chat/completions request. No prompt or completion text.
CREATE TABLE request_logs (
    id                INTEGER PRIMARY KEY,
    ts                INTEGER NOT NULL,          -- unix ms, UTC, request start
    request_id        TEXT    NOT NULL,
    key_name          TEXT    NOT NULL DEFAULT '', -- '' when the key was not recognised
    alias             TEXT    NOT NULL DEFAULT '',
    provider          TEXT    NOT NULL DEFAULT '',
    upstream_model    TEXT    NOT NULL DEFAULT '',
    status_code       INTEGER NOT NULL,
    stream            INTEGER NOT NULL DEFAULT 0,
    prompt_tokens     INTEGER NOT NULL DEFAULT 0,
    completion_tokens INTEGER NOT NULL DEFAULT 0,
    estimated         INTEGER NOT NULL DEFAULT 0,
    cost_usd          REAL    NOT NULL DEFAULT 0,
    cache_status      TEXT    NOT NULL DEFAULT 'BYPASS', -- HIT, MISS or BYPASS
    saved_usd         REAL    NOT NULL DEFAULT 0,
    latency_ms        INTEGER NOT NULL DEFAULT 0,
    redactions        INTEGER NOT NULL DEFAULT 0,
    attempts          INTEGER NOT NULL DEFAULT 0,
    failover_from     TEXT    NOT NULL DEFAULT '',
    error_code        TEXT    NOT NULL DEFAULT ''
);

CREATE INDEX idx_request_logs_key_ts ON request_logs (key_name, ts);
CREATE INDEX idx_request_logs_ts ON request_logs (ts);
