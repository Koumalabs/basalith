CREATE TABLE IF NOT EXISTS admins (
    id            bigserial PRIMARY KEY,
    email         text NOT NULL UNIQUE,
    password_hash text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS sessions (
    token_sha256 bytea PRIMARY KEY,
    admin_id     bigint NOT NULL REFERENCES admins ON DELETE CASCADE,
    csrf         text NOT NULL,
    created_at   timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS sessions_admin_id_idx ON sessions (admin_id);

CREATE EXTENSION IF NOT EXISTS pg_stat_statements;

CREATE TABLE IF NOT EXISTS metrics (
    at                   timestamptz PRIMARY KEY,
    cpu_percent          double precision,
    mem_percent          double precision,
    disk_percent         double precision,
    connections          integer NOT NULL DEFAULT 0,
    max_connections      integer NOT NULL DEFAULT 0,
    queries_per_sec      double precision,
    transactions_per_sec double precision,
    pg_errors            integer NOT NULL DEFAULT 0,
    pooler_errors        integer NOT NULL DEFAULT 0,
    pooler_waiting       integer NOT NULL DEFAULT 0,
    log_bytes            bigint NOT NULL DEFAULT 0,
    -- What reading the logs could not capture during this sample:
    -- bytes flushed or lost without being read, skipped lines, age of the oldest
    -- unread line (s), queries evicted from pg_stat_statements.
    lost_bytes           bigint NOT NULL DEFAULT 0,
    skipped_lines        integer NOT NULL DEFAULT 0,
    lag_seconds          integer NOT NULL DEFAULT 0,
    statements_evicted   bigint NOT NULL DEFAULT 0
);

-- An ALTER TABLE takes an ACCESS EXCLUSIVE lock even when it changes
-- nothing: migrations only run if the column is missing.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns
            WHERE table_schema = current_schema() AND table_name = 'metrics' AND column_name = 'lost_bytes') THEN
        ALTER TABLE metrics
            ADD COLUMN IF NOT EXISTS lost_bytes bigint NOT NULL DEFAULT 0,
            ADD COLUMN IF NOT EXISTS skipped_lines integer NOT NULL DEFAULT 0,
            ADD COLUMN IF NOT EXISTS lag_seconds integer NOT NULL DEFAULT 0,
            ADD COLUMN IF NOT EXISTS statements_evicted bigint NOT NULL DEFAULT 0;
    END IF;
END $$;

-- queries_per_sec: calls/s of non-superuser roles (pg_stat_statements).
-- It replaces transactions_per_sec: pg_stat_database cannot be filtered by
-- role and counted the console's transactions in it.
CREATE TABLE IF NOT EXISTS metrics_project (
    at              timestamptz NOT NULL,
    project         text NOT NULL,
    connections     integer NOT NULL DEFAULT 0,
    queries_per_sec double precision,
    size_bytes      bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (project, at)
);
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM information_schema.columns
            WHERE table_schema = current_schema() AND table_name = 'metrics_project' AND column_name = 'transactions_per_sec') THEN
        ALTER TABLE metrics_project ADD COLUMN IF NOT EXISTS queries_per_sec double precision;
        ALTER TABLE metrics_project DROP COLUMN IF EXISTS transactions_per_sec;
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS metrics_project_at_idx ON metrics_project (at);

CREATE TABLE IF NOT EXISTS log_errors (
    id       bigserial PRIMARY KEY,
    at       timestamptz NOT NULL,
    source   text NOT NULL,
    severity text NOT NULL DEFAULT '',
    sqlstate text NOT NULL DEFAULT '',
    database text NOT NULL DEFAULT '',
    username text NOT NULL DEFAULT '',
    message  text NOT NULL DEFAULT ''
);

DROP INDEX IF EXISTS log_errors_at_idx;
CREATE INDEX IF NOT EXISTS log_errors_at_id_idx ON log_errors (at DESC, id DESC);

CREATE TABLE IF NOT EXISTS log_cursors (
    name     text PRIMARY KEY,
    "offset" bigint NOT NULL
);

-- Query time per database, one row per minute (difference in pg_stat_statements
-- between two samples). partial: the sample covers only part of the minute
-- (first sample after a stop, statistics reset).
CREATE TABLE IF NOT EXISTS base_time (
    project text NOT NULL,
    at      timestamptz NOT NULL,
    calls   bigint NOT NULL DEFAULT 0,
    exec_ms double precision NOT NULL DEFAULT 0,
    partial boolean NOT NULL DEFAULT false,
    PRIMARY KEY (project, at)
);
CREATE INDEX IF NOT EXISTS base_time_at_idx ON base_time (at);

-- The most expensive queries of each database, per 5-minute slice.
CREATE TABLE IF NOT EXISTS base_queries (
    project text NOT NULL,
    start   timestamptz NOT NULL,
    queryid bigint NOT NULL,
    query   text NOT NULL DEFAULT '',
    calls   bigint NOT NULL DEFAULT 0,
    exec_ms double precision NOT NULL DEFAULT 0,
    rows    bigint NOT NULL DEFAULT 0,
    -- Blocks read from the Postgres cache (hit) and outside the cache (read).
    blks_hit  bigint NOT NULL DEFAULT 0,
    blks_read bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (project, start, queryid)
);
-- Same precaution as above: no ALTER (ACCESS EXCLUSIVE lock) if
-- the columns already exist.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns
            WHERE table_schema = current_schema() AND table_name = 'base_queries' AND column_name = 'blks_hit') THEN
        ALTER TABLE base_queries
            ADD COLUMN IF NOT EXISTS blks_hit bigint NOT NULL DEFAULT 0,
            ADD COLUMN IF NOT EXISTS blks_read bigint NOT NULL DEFAULT 0;
    END IF;
END $$;
CREATE INDEX IF NOT EXISTS base_queries_start_idx ON base_queries (start);

-- Log errors grouped by hour: they survive the row limit of
-- log_errors, for the charts and causes of the Health page.
CREATE TABLE IF NOT EXISTS log_errors_hourly (
    hour     timestamptz NOT NULL,
    database text NOT NULL DEFAULT '',
    source   text NOT NULL,
    sqlstate text NOT NULL DEFAULT '',
    message  text NOT NULL DEFAULT '',
    count    integer NOT NULL DEFAULT 0,
    first_at timestamptz NOT NULL,
    last_at  timestamptz NOT NULL,
    PRIMARY KEY (hour, database, source, sqlstate, message)
);
CREATE INDEX IF NOT EXISTS log_errors_hourly_database_hour_idx ON log_errors_hourly (database, hour);

-- The shared Valkey cache (cache module), one row per collector pass:
-- memory used and its limit (bytes), keys evicted, failed logins and clients
-- as Valkey counts them since it started. event: what the collector did to
-- unblock it during that pass ('' nothing, 'script-killed', 'restarted'); a
-- 'restarted' row carries the last known limit and zeros elsewhere, the
-- cache starting over empty.
CREATE TABLE IF NOT EXISTS metrics_cache (
    at            timestamptz PRIMARY KEY,
    used_bytes    bigint NOT NULL DEFAULT 0,
    max_bytes     bigint NOT NULL DEFAULT 0,
    evicted_keys  bigint NOT NULL DEFAULT 0,
    auth_failures bigint NOT NULL DEFAULT 0,
    clients       integer NOT NULL DEFAULT 0,
    event         text NOT NULL DEFAULT ''
);

-- Creation date of each Valkey cache access. Valkey's ACL is the source of
-- truth for which accesses exist; only the date lives here.
CREATE TABLE IF NOT EXISTS cache_accesses (
    name       text PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Names of the Valkey cache accesses seen lately, and when last. A login
-- refused on one of them is an app left with an old URL: it never gets its
-- address banned. Apart from cache_accesses, which forgets a deleted access
-- at once.
CREATE TABLE IF NOT EXISTS cache_names (
    name    text PRIMARY KEY,
    seen_at timestamptz NOT NULL
);

-- Since when cache_names is kept, one row: the update that brought the table,
-- or the beginning of time on a new server (no sample yet), where no access
-- can have been deleted before.
CREATE TABLE IF NOT EXISTS cache_names_since (
    since timestamptz NOT NULL
);
INSERT INTO cache_names_since (since)
SELECT CASE WHEN EXISTS (SELECT 1 FROM metrics) THEN now() ELSE '-infinity' END
WHERE NOT EXISTS (SELECT 1 FROM cache_names_since);
