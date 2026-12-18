-- name: AcquireLock :execrows
INSERT INTO locks (name, holder, acquired_at) VALUES (?, ?, ?) ON CONFLICT (name) DO NOTHING;

-- name: ReleaseLock :exec
DELETE FROM locks WHERE name = ? AND holder = ?;

-- name: ClearLocks :exec
DELETE FROM locks;
