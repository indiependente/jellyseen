-- +goose Up
-- An apply job searches the files that an earlier scan (a dry-run job) found.
-- source_job_id is that scan; 0 for scans and scheduled jobs.
ALTER TABLE jobs ADD COLUMN source_job_id INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE jobs DROP COLUMN source_job_id;
