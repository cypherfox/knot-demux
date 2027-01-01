-- +goose Up
-- Name and email are copies for display, refreshed at every login.
ALTER TABLE users
    ADD COLUMN name  text NOT NULL DEFAULT '',
    ADD COLUMN email text NOT NULL DEFAULT '';

-- Only a hash of the session token is stored, so that reading this table does
-- not let anyone take over a session.
CREATE TABLE sessions (
    token_hash bytea PRIMARY KEY,
    user_id    uuid NOT NULL REFERENCES users ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);
CREATE INDEX sessions_user_id ON sessions (user_id);
CREATE INDEX sessions_expires_at ON sessions (expires_at);

-- +goose Down
DROP TABLE sessions;
ALTER TABLE users DROP COLUMN name, DROP COLUMN email;
