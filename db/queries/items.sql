-- name: GetItem :one
SELECT * FROM items WHERE jellyfin_id = ?;

-- name: UpsertItem :exec
INSERT INTO items (jellyfin_id, kind, title, arr_id, series_id, old_file_id, old_size, command_id, state, reason, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (jellyfin_id) DO UPDATE SET
    title = excluded.title,
    arr_id = excluded.arr_id,
    series_id = excluded.series_id,
    old_file_id = excluded.old_file_id,
    old_size = excluded.old_size,
    new_size = 0,
    command_id = excluded.command_id,
    state = excluded.state,
    reason = excluded.reason,
    updated_at = excluded.updated_at;

-- name: FinishItem :exec
UPDATE items SET state = ?, reason = ?, new_size = ?, updated_at = ? WHERE jellyfin_id = ?;

-- name: ListItemsByState :many
SELECT * FROM items WHERE state = ? ORDER BY created_at;

-- name: ListRecentItems :many
SELECT * FROM items ORDER BY updated_at DESC LIMIT ?;

-- name: CountSearchingInSeries :one
SELECT count(*) FROM items WHERE state = 'searching' AND series_id = ?;

-- name: Stats :one
SELECT
    CAST(coalesce(sum(CASE WHEN state = 'done' THEN old_size - new_size END), 0) AS INTEGER) AS saved_bytes,
    CAST(coalesce(sum(state = 'done'), 0) AS INTEGER) AS done,
    CAST(coalesce(sum(state = 'searching'), 0) AS INTEGER) AS searching,
    CAST(coalesce(sum(state = 'no_release'), 0) AS INTEGER) AS no_release,
    CAST(coalesce(sum(state = 'candidate'), 0) AS INTEGER) AS candidates
FROM items;
