-- name: GetFlip :one
SELECT * FROM flips WHERE series_id = ?;

-- name: InsertFlip :exec
INSERT INTO flips (series_id, original_profile_id, flipped_at) VALUES (?, ?, ?);

-- name: ListFlips :many
SELECT * FROM flips ORDER BY flipped_at;

-- name: DeleteFlip :exec
DELETE FROM flips WHERE series_id = ?;
