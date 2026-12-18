-- +goose Up
-- settings holds the options changed from the dashboard.
CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

-- jobs is the queue. A job is one pass: find watched large files and search a
-- compact release for each, or only list them when dry_run is set.
CREATE TABLE jobs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    dry_run     INTEGER NOT NULL,           -- 0 or 1
    trigger     TEXT    NOT NULL,           -- manual | schedule
    state       TEXT    NOT NULL DEFAULT 'queued', -- queued | running | done | failed
    error       TEXT    NOT NULL DEFAULT '',
    found       INTEGER NOT NULL DEFAULT 0, -- files over the size limit
    searched    INTEGER NOT NULL DEFAULT 0, -- searches started (0 in a dry run)
    created_at  INTEGER NOT NULL,
    started_at  INTEGER NOT NULL DEFAULT 0,
    finished_at INTEGER NOT NULL DEFAULT 0
);

-- At most one job runs at a time.
CREATE UNIQUE INDEX jobs_one_running ON jobs (state) WHERE state = 'running';

-- job_items records what each job found, so a job page stays the same when a
-- later job acts on the same file.
CREATE TABLE job_items (
    job_id      INTEGER NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    jellyfin_id TEXT    NOT NULL,
    kind        TEXT    NOT NULL,
    title       TEXT    NOT NULL,
    old_size    INTEGER NOT NULL,
    action      TEXT    NOT NULL, -- candidate | searching
    PRIMARY KEY (job_id, jellyfin_id)
);

-- locks serialises the work that changes Sonarr and Radarr: a job and the
-- follow-up check never run together.
CREATE TABLE locks (
    name        TEXT PRIMARY KEY,
    holder      TEXT    NOT NULL,
    acquired_at INTEGER NOT NULL
);

-- Dry runs no longer store candidates in items.
DELETE FROM items WHERE state = 'candidate';

-- +goose Down
DROP TABLE locks;
DROP TABLE job_items;
DROP TABLE jobs;
DROP TABLE settings;
