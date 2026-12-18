-- name: ListTitleUsers :many
SELECT * FROM title_users;

-- name: SetTitleUsers :exec
INSERT INTO title_users (kind, provider_id, user_ids) VALUES (?, ?, ?)
ON CONFLICT (kind, provider_id) DO UPDATE SET user_ids = excluded.user_ids;

-- name: DeleteTitleUsers :exec
DELETE FROM title_users WHERE kind = ? AND provider_id = ?;
