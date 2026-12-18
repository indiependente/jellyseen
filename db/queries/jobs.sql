-- name: EnqueueJob :one
INSERT INTO jobs (dry_run, trigger, source_job_id, created_at) VALUES (?, ?, ?, ?) RETURNING id;

-- name: ApplyJobFor :one
SELECT id FROM jobs WHERE source_job_id = ? ORDER BY id LIMIT 1;

-- name: ListJobItemIDs :many
SELECT jellyfin_id FROM job_items WHERE job_id = ?;

-- name: ClaimNextJob :one
UPDATE jobs SET state = 'running', started_at = ?
WHERE id = (SELECT id FROM jobs WHERE state = 'queued' ORDER BY id LIMIT 1)
RETURNING *;

-- name: FinishJob :exec
UPDATE jobs SET state = ?, error = ?, found = ?, searched = ?, finished_at = ? WHERE id = ?;

-- name: FailRunningJobs :exec
UPDATE jobs SET state = 'failed', error = 'interrupted by a restart', finished_at = ? WHERE state = 'running';

-- name: GetJob :one
SELECT * FROM jobs WHERE id = ?;

-- name: ListJobs :many
SELECT * FROM jobs ORDER BY id DESC LIMIT ?;

-- name: LastScheduledJobAt :one
SELECT CAST(coalesce(max(created_at), 0) AS INTEGER) FROM jobs WHERE trigger = 'schedule';

-- name: CountPendingScheduledJobs :one
SELECT count(*) FROM jobs WHERE trigger = 'schedule' AND state IN ('queued', 'running');

-- name: AddJobItem :exec
INSERT INTO job_items (job_id, jellyfin_id, kind, title, old_size, action) VALUES (?, ?, ?, ?, ?, ?);

-- name: ListJobItems :many
SELECT
    ji.jellyfin_id, ji.kind, ji.title, ji.old_size, ji.action,
    CAST(coalesce(i.state, '') AS TEXT) AS current_state,
    CAST(coalesce(i.new_size, 0) AS INTEGER) AS new_size
FROM job_items ji
LEFT JOIN items i ON i.jellyfin_id = ji.jellyfin_id
WHERE ji.job_id = ?
ORDER BY ji.old_size DESC;

-- name: CountQueuedJobs :one
SELECT count(*) FROM jobs WHERE state = 'queued';
