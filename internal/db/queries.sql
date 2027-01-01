-- name: SaveUser :one
INSERT INTO users (issuer, subject, name, email)
VALUES ($1, $2, $3, $4)
ON CONFLICT (issuer, subject) DO UPDATE SET name = excluded.name, email = excluded.email
RETURNING id;

-- name: CreateSession :exec
INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, $3);

-- name: GetSessionUser :one
SELECT users.id, users.name, users.email
FROM sessions JOIN users ON users.id = sessions.user_id
WHERE sessions.token_hash = $1 AND sessions.expires_at > sqlc.arg(now)::timestamptz;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash = $1;

-- name: DeleteUserSessions :exec
DELETE FROM sessions USING users
WHERE users.id = sessions.user_id AND users.issuer = $1 AND users.subject = $2;

-- name: DeleteExpiredSessions :exec
DELETE FROM sessions WHERE expires_at <= sqlc.arg(now)::timestamptz;
