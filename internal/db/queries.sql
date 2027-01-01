-- name: SaveUser :one
INSERT INTO users (issuer, subject, name, email, email_verified)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (issuer, subject) DO UPDATE
SET name = excluded.name, email = excluded.email, email_verified = excluded.email_verified
RETURNING id;

-- name: CreateSession :exec
INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, $3);

-- name: GetSessionUser :one
SELECT users.id, users.name, users.email, users.email_verified
FROM sessions JOIN users ON users.id = sessions.user_id
WHERE sessions.token_hash = $1 AND sessions.expires_at > sqlc.arg(now)::timestamptz;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash = $1;

-- name: DeleteUserSessions :exec
DELETE FROM sessions USING users
WHERE users.id = sessions.user_id AND users.issuer = $1 AND users.subject = $2;

-- name: DeleteExpiredSessions :exec
DELETE FROM sessions WHERE expires_at <= sqlc.arg(now)::timestamptz;

-- The queries below touch tenant data. Run them through apiServer.asUser, or
-- row-level security hides every row.

-- name: EnterUser :exec
SELECT set_config('demux.user_id', sqlc.arg(user_id)::uuid::text, true),
       set_config('demux.email', sqlc.arg(verified_email)::text, true);

-- name: EnterOwnTenants :exec
SELECT set_config('demux.tenant_ids', coalesce(array_agg(tenant_id), '{}')::text, true)
FROM memberships WHERE user_id = $1;

-- name: EnterTenant :exec
-- Adds a tenant that the user is about to join. Check first that they may.
SELECT set_config('demux.tenant_ids', array_append(current_tenant_ids(), sqlc.arg(tenant_id)::uuid)::text, true);

-- name: LockUser :exec
SELECT 1 FROM users WHERE id = $1 FOR UPDATE;

-- name: CountCreatedTenants :one
SELECT count(*) FROM tenant_creations WHERE user_id = $1;

-- name: CreateTenant :exec
INSERT INTO tenants (id, name) VALUES ($1, $2);

-- name: RecordTenantCreation :exec
INSERT INTO tenant_creations (tenant_id, user_id) VALUES ($1, $2);

-- name: ListTenants :many
SELECT tenants.id, tenants.name, memberships.role
FROM tenants JOIN memberships ON memberships.tenant_id = tenants.id
WHERE memberships.user_id = $1
ORDER BY lower(tenants.name), tenants.id;

-- name: GetTenant :one
SELECT tenants.id, tenants.name, memberships.role
FROM tenants JOIN memberships ON memberships.tenant_id = tenants.id
WHERE tenants.id = $1 AND memberships.user_id = $2;

-- name: LockTenant :exec
-- Makes changes to the members of a tenant take turns.
SELECT 1 FROM tenants WHERE id = $1 FOR UPDATE;

-- name: DeleteTenant :exec
DELETE FROM tenants WHERE id = $1;

-- name: AddMember :exec
INSERT INTO memberships (tenant_id, user_id, role) VALUES ($1, $2, $3)
ON CONFLICT (tenant_id, user_id) DO NOTHING;

-- name: ListMembers :many
SELECT users.id, users.name, users.email, memberships.role
FROM memberships JOIN users ON users.id = memberships.user_id
WHERE memberships.tenant_id = $1
ORDER BY lower(users.name), users.id;

-- name: GetMember :one
SELECT users.id, users.name, users.email, memberships.role
FROM memberships JOIN users ON users.id = memberships.user_id
WHERE memberships.tenant_id = $1 AND memberships.user_id = $2;

-- name: CountOtherAdmins :one
SELECT count(*) FROM memberships WHERE tenant_id = $1 AND user_id <> $2 AND role = 'admin';

-- name: ChangeRole :exec
UPDATE memberships SET role = $3 WHERE tenant_id = $1 AND user_id = $2;

-- name: RemoveMember :exec
DELETE FROM memberships WHERE tenant_id = $1 AND user_id = $2;

-- name: IsMemberEmail :one
SELECT EXISTS (
    SELECT 1 FROM memberships JOIN users ON users.id = memberships.user_id
    WHERE memberships.tenant_id = $1 AND lower(users.email) = sqlc.arg(email)::text AND users.email_verified
);

-- name: SaveInvitation :one
INSERT INTO invitations (tenant_id, email, expires_at) VALUES ($1, $2, $3)
ON CONFLICT (tenant_id, email) DO UPDATE SET expires_at = excluded.expires_at
RETURNING id, email, expires_at;

-- name: ListTenantInvitations :many
SELECT id, email, expires_at FROM invitations
WHERE tenant_id = $1 AND expires_at > sqlc.arg(now)::timestamptz
ORDER BY email;

-- name: WithdrawInvitation :execrows
DELETE FROM invitations WHERE tenant_id = $1 AND id = $2;

-- name: ListInvitationsTo :many
SELECT invitations.id, tenants.name AS tenant_name, invitations.expires_at
FROM invitations JOIN tenants ON tenants.id = invitations.tenant_id
WHERE invitations.email = $1 AND invitations.expires_at > sqlc.arg(now)::timestamptz
ORDER BY lower(tenants.name), invitations.id;

-- name: TakeInvitation :one
DELETE FROM invitations
WHERE id = $1 AND email = $2 AND expires_at > sqlc.arg(now)::timestamptz
RETURNING tenant_id;

-- name: ListSinks :many
SELECT id, name, type, url, (token IS NOT NULL)::boolean AS has_token
FROM sinks WHERE tenant_id = $1
ORDER BY lower(name), id;

-- name: GetSink :one
SELECT id, name, type, url, (token IS NOT NULL)::boolean AS has_token
FROM sinks WHERE tenant_id = $1 AND id = $2;

-- name: LockSink :one
SELECT id, name, type, url, token FROM sinks WHERE tenant_id = $1 AND id = $2 FOR UPDATE;

-- name: CountSinks :one
SELECT count(*) FROM sinks WHERE tenant_id = $1;

-- name: CreateSink :exec
INSERT INTO sinks (id, tenant_id, name, type, url, token) VALUES ($1, $2, $3, $4, $5, $6);

-- name: ChangeSink :exec
UPDATE sinks SET name = $3, url = $4, token = $5 WHERE tenant_id = $1 AND id = $2;

-- name: DeleteSink :execrows
DELETE FROM sinks WHERE tenant_id = $1 AND id = $2;

-- name: GetKnotKey :one
SELECT key, expires_on FROM knot_keys WHERE user_id = $1;

-- name: SaveKnotKey :exec
INSERT INTO knot_keys (user_id, key, expires_on) VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE SET key = excluded.key, expires_on = excluded.expires_on;

-- name: DeleteKnotKey :exec
DELETE FROM knot_keys WHERE user_id = $1;

-- name: ListSubscriptions :many
SELECT subscriptions.page_id, subscriptions.subtree, users.name AS added_by
FROM subscriptions JOIN users ON users.id = subscriptions.user_id
WHERE subscriptions.tenant_id = $1 AND subscriptions.sink_id = $2
ORDER BY subscriptions.created_at, subscriptions.page_id;

-- name: CountSubscriptions :one
SELECT count(*) FROM subscriptions WHERE tenant_id = $1 AND sink_id = $2;

-- name: SaveSubscription :exec
INSERT INTO subscriptions (sink_id, tenant_id, page_id, subtree, user_id) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (sink_id, page_id) DO UPDATE SET subtree = excluded.subtree, user_id = excluded.user_id;

-- name: DeleteSubscriptions :exec
DELETE FROM subscriptions
WHERE tenant_id = $1 AND sink_id = $2 AND page_id = ANY (sqlc.arg(page_ids)::uuid[]);
