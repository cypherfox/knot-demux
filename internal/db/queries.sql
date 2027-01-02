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

-- name: EnterOneTenant :exec
-- EnterOwnTenants for an API token, which works in one tenant only.
SELECT set_config('demux.tenant_ids', coalesce(array_agg(tenant_id), '{}')::text, true)
FROM memberships WHERE user_id = $1 AND tenant_id = $2;

-- name: EnterToken :exec
-- Lets the next query find the API token that a request presents.
SELECT set_config('demux.api_token', encode(sqlc.arg(token_hash)::bytea, 'hex'), true);

-- name: GetTokenUser :one
SELECT users.id, users.name, users.email, users.email_verified, api_tokens.tenant_id, api_tokens.name AS token_name
FROM api_tokens JOIN users ON users.id = api_tokens.user_id
WHERE api_tokens.token_hash = $1;

-- name: FindUser :one
SELECT id FROM users WHERE issuer = $1 AND subject = $2;

-- name: DeleteUserTokens :many
DELETE FROM api_tokens WHERE user_id = $1 RETURNING tenant_id, name;

-- name: CreateApiToken :one
INSERT INTO api_tokens (tenant_id, user_id, name, token_hash) VALUES ($1, $2, $3, $4) RETURNING id;

-- name: ListApiTokens :many
SELECT api_tokens.id, api_tokens.name, users.name AS created_by, api_tokens.created_at
FROM api_tokens JOIN users ON users.id = api_tokens.user_id
WHERE api_tokens.tenant_id = $1 AND (api_tokens.user_id = $2 OR sqlc.arg(of_all)::boolean)
ORDER BY lower(api_tokens.name), api_tokens.id;

-- name: RevokeApiToken :one
DELETE FROM api_tokens
WHERE tenant_id = $1 AND id = $2 AND (user_id = $3 OR sqlc.arg(of_all)::boolean)
RETURNING name;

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

-- name: WithdrawInvitation :one
DELETE FROM invitations WHERE tenant_id = $1 AND id = $2 RETURNING email;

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
SELECT sinks.id, sinks.name, sinks.type, sinks.url, (sinks.token IS NOT NULL)::boolean AS has_token,
    (SELECT count(*) FROM sink_connections JOIN replicas ON replicas.id = sink_connections.replica_id
     WHERE sink_connections.sink_id = sinks.id AND replicas.seen_at > now() - interval '30 seconds') AS reports,
    (SELECT count(*) FROM sink_connections JOIN replicas ON replicas.id = sink_connections.replica_id
     WHERE sink_connections.sink_id = sinks.id AND replicas.seen_at > now() - interval '30 seconds'
       AND sink_connections.connected) AS connections,
    sink_activity.last_delivery_at, sink_activity.last_error, sink_activity.last_error_at,
    (SELECT count(*) FROM subscription_states WHERE subscription_states.sink_id = sinks.id
       AND (subscription_states.paused IS NOT NULL OR subscription_states.asked_at <= sqlc.arg(outage)::timestamptz)) AS paused_pages
FROM sinks LEFT JOIN sink_activity ON sink_activity.sink_id = sinks.id
WHERE sinks.tenant_id = $1
ORDER BY lower(sinks.name), sinks.id;

-- name: GetSink :one
SELECT sinks.id, sinks.name, sinks.type, sinks.url, (sinks.token IS NOT NULL)::boolean AS has_token,
    (SELECT count(*) FROM sink_connections JOIN replicas ON replicas.id = sink_connections.replica_id
     WHERE sink_connections.sink_id = sinks.id AND replicas.seen_at > now() - interval '30 seconds') AS reports,
    (SELECT count(*) FROM sink_connections JOIN replicas ON replicas.id = sink_connections.replica_id
     WHERE sink_connections.sink_id = sinks.id AND replicas.seen_at > now() - interval '30 seconds'
       AND sink_connections.connected) AS connections,
    sink_activity.last_delivery_at, sink_activity.last_error, sink_activity.last_error_at,
    (SELECT count(*) FROM subscription_states WHERE subscription_states.sink_id = sinks.id
       AND (subscription_states.paused IS NOT NULL OR subscription_states.asked_at <= sqlc.arg(outage)::timestamptz)) AS paused_pages
FROM sinks LEFT JOIN sink_activity ON sink_activity.sink_id = sinks.id
WHERE sinks.tenant_id = $1 AND sinks.id = $2;

-- name: LockSink :one
SELECT id, name, type, url, token FROM sinks WHERE tenant_id = $1 AND id = $2 FOR UPDATE;

-- name: CountSinks :one
SELECT count(*) FROM sinks WHERE tenant_id = $1;

-- name: CreateSink :exec
INSERT INTO sinks (id, tenant_id, name, type, url, token) VALUES ($1, $2, $3, $4, $5, $6);

-- name: ChangeSink :exec
UPDATE sinks SET name = $3, url = $4, token = $5 WHERE tenant_id = $1 AND id = $2;

-- name: DeleteSink :one
DELETE FROM sinks WHERE tenant_id = $1 AND id = $2 RETURNING name;

-- name: GetKnotKey :one
SELECT key, expires_on FROM knot_keys WHERE user_id = $1;

-- name: SaveKnotKey :exec
INSERT INTO knot_keys (user_id, key, expires_on) VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE SET key = excluded.key, expires_on = excluded.expires_on;

-- name: DeleteKnotKey :exec
DELETE FROM knot_keys WHERE user_id = $1;

-- name: ListSubscriptions :many
SELECT subscriptions.page_id, subscriptions.subtree, users.name AS added_by,
    (subscriptions.user_id = current_user_id())::boolean AS mine,
    coalesce(subscription_states.paused, CASE
        WHEN subscription_states.asked_at <= sqlc.arg(outage)::timestamptz THEN 'knot_unavailable' ELSE ''
    END)::text AS paused
FROM subscriptions JOIN users ON users.id = subscriptions.user_id
JOIN subscription_states
    ON subscription_states.sink_id = subscriptions.sink_id AND subscription_states.page_id = subscriptions.page_id
WHERE subscriptions.tenant_id = $1 AND subscriptions.sink_id = $2
ORDER BY subscriptions.created_at, subscriptions.page_id;

-- name: GetSubscriptions :many
SELECT page_id, subtree, user_id FROM subscriptions WHERE tenant_id = $1 AND sink_id = $2;

-- name: CountSubscriptions :one
SELECT count(*) FROM subscriptions WHERE tenant_id = $1 AND sink_id = $2;

-- name: SaveSubscription :exec
INSERT INTO subscriptions (sink_id, tenant_id, page_id, subtree, user_id) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (sink_id, page_id) DO UPDATE SET subtree = excluded.subtree, user_id = excluded.user_id;

-- name: DeleteSubscriptions :exec
DELETE FROM subscriptions
WHERE tenant_id = $1 AND sink_id = $2 AND page_id = ANY (sqlc.arg(page_ids)::uuid[]);

-- name: ForgetSinkConnections :exec
DELETE FROM sink_connections WHERE tenant_id = $1 AND sink_id = $2;

-- name: ForgetSinkActivity :exec
DELETE FROM sink_activity WHERE tenant_id = $1 AND sink_id = $2;

-- name: Record :exec
-- Adds to the audit log.
INSERT INTO audit_log (tenant_id, at, user_id, token_name, action, object, old_name, changed, page_id, subtree, role)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);

-- name: ListAuditLog :many
SELECT audit_log.id, audit_log.at, users.name AS user_name, audit_log.token_name, audit_log.action, audit_log.object,
    audit_log.old_name, audit_log.changed, audit_log.page_id, audit_log.subtree, audit_log.role
FROM audit_log JOIN users ON users.id = audit_log.user_id
WHERE audit_log.tenant_id = $1 AND audit_log.at > sqlc.arg(since)::timestamptz
    AND (sqlc.narg(before)::bigint IS NULL OR audit_log.id < sqlc.narg(before)::bigint)
ORDER BY audit_log.id DESC
LIMIT sqlc.arg(at_most);

-- name: ListFollowedPages :many
-- Without archived pages, which Knot shows to nobody.
SELECT subscriptions.page_id
FROM subscriptions JOIN subscription_states
    ON subscription_states.sink_id = subscriptions.sink_id AND subscription_states.page_id = subscriptions.page_id
WHERE subscriptions.tenant_id = $1
GROUP BY subscriptions.page_id
HAVING bool_and(subscription_states.paused IS DISTINCT FROM 'page_archived')
ORDER BY min(subscriptions.created_at), subscriptions.page_id;

-- name: EnterAccessCheck :exec
-- Lets an admin's request read the encrypted Knot keys of a tenant's members.
SELECT set_config('demux.access_check', sqlc.arg(tenant_id)::uuid::text, true);

-- name: ListMemberKeys :many
-- Needs EnterAccessCheck. The key is NULL for members without one.
SELECT users.id, users.name, knot_keys.key
FROM memberships JOIN users ON users.id = memberships.user_id
LEFT JOIN knot_keys ON knot_keys.user_id = memberships.user_id
WHERE memberships.tenant_id = $1
ORDER BY lower(users.name), users.id;

-- The queries below are for the forwarder, which works for all tenants.

-- name: DeleteOldRecords :exec
DELETE FROM audit_log WHERE at <= sqlc.arg(until)::timestamptz;

-- name: EnterForwarder :exec
SELECT set_config('demux.forwarder', 'on', true);

-- name: ListAllSinks :many
SELECT id, type, url, token FROM sinks;

-- name: ListAllSubscriptions :many
-- Subscriptions of former members are left out.
SELECT subscriptions.sink_id, subscriptions.page_id, subscriptions.subtree, subscriptions.user_id
FROM subscriptions JOIN memberships
    ON memberships.tenant_id = subscriptions.tenant_id AND memberships.user_id = subscriptions.user_id;

-- name: ListUsedKnotKeys :many
SELECT user_id, key FROM knot_keys
WHERE EXISTS (SELECT 1 FROM subscriptions WHERE subscriptions.user_id = knot_keys.user_id);

-- name: KeepReplica :one
-- Returns whether the replica was unknown, so that its earlier reports are gone.
INSERT INTO replicas (id, key_id) VALUES ($1, $2)
ON CONFLICT (id) DO UPDATE SET seen_at = now()
RETURNING (xmax = 0)::boolean AS is_new;

-- name: CountReplicasWithOtherKeys :one
SELECT count(*) FROM replicas WHERE key_id <> $1 AND seen_at > now() - interval '30 seconds';

-- name: EnterReencryption :exec
SELECT set_config('demux.reencrypt', 'on', true);

-- name: ListSinkTokens :many
SELECT id, token FROM sinks WHERE token IS NOT NULL ORDER BY id;

-- name: ReplaceSinkToken :exec
-- Changes nothing if a user has changed the token meanwhile.
UPDATE sinks SET token = sqlc.arg(renewed) WHERE id = sqlc.arg(id) AND token = sqlc.arg(token);

-- name: ListKnotKeys :many
SELECT user_id, key FROM knot_keys ORDER BY user_id;

-- name: ReplaceKnotKey :exec
-- Changes nothing if the user has changed the key meanwhile.
UPDATE knot_keys SET key = sqlc.arg(renewed) WHERE user_id = sqlc.arg(user_id) AND key = sqlc.arg(key);

-- name: DeleteStaleReplicas :exec
DELETE FROM replicas WHERE seen_at < now() - interval '1 minute';

-- name: DeleteReplica :exec
DELETE FROM replicas WHERE id = $1;

-- name: SaveSinkConnection :exec
-- The sink may have been deleted meanwhile.
INSERT INTO sink_connections (sink_id, tenant_id, replica_id, connected)
SELECT sinks.id, sinks.tenant_id, sqlc.arg(replica_id)::uuid, sqlc.arg(connected)::boolean
FROM sinks WHERE sinks.id = sqlc.arg(sink_id)::uuid
ON CONFLICT (sink_id, replica_id) DO UPDATE SET connected = excluded.connected;

-- name: SaveSinkDelivery :exec
INSERT INTO sink_activity (sink_id, tenant_id, last_delivery_at)
SELECT sinks.id, sinks.tenant_id, sqlc.arg(at)::timestamptz
FROM sinks WHERE sinks.id = sqlc.arg(sink_id)::uuid
ON CONFLICT (sink_id) DO UPDATE
SET last_delivery_at = greatest(sink_activity.last_delivery_at, excluded.last_delivery_at);

-- name: SaveSinkError :exec
INSERT INTO sink_activity (sink_id, tenant_id, last_error, last_error_at)
SELECT sinks.id, sinks.tenant_id, sqlc.arg(error)::text, sqlc.arg(at)::timestamptz
FROM sinks WHERE sinks.id = sqlc.arg(sink_id)::uuid
ON CONFLICT (sink_id) DO UPDATE
SET last_error = excluded.last_error, last_error_at = excluded.last_error_at;

-- name: SavePageList :execrows
-- Changes nothing if a later list is known.
INSERT INTO page_lists (user_id, asked_at, rejected) VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE SET asked_at = excluded.asked_at, rejected = excluded.rejected
WHERE page_lists.asked_at <= excluded.asked_at;

-- name: SaveFollowedPages :exec
-- A page that was archived after the list was requested stays archived.
INSERT INTO followed_pages (user_id, root_id, page_id)
SELECT sqlc.arg(user_id)::uuid, unnest(sqlc.arg(roots)::uuid[]), unnest(sqlc.arg(pages)::uuid[])
ON CONFLICT (user_id, root_id, page_id) DO UPDATE SET gone_at = NULL, archived_at = NULL
WHERE followed_pages.gone_at IS NOT NULL
    AND (followed_pages.archived_at IS NULL OR followed_pages.archived_at < sqlc.arg(asked_at)::timestamptz);

-- name: MarkGonePages :exec
-- EXCEPT, because Postgres can misjudge the number of pages, and would then
-- compare each page with each other one for NOT EXISTS.
WITH gone AS (
    SELECT root_id, page_id FROM followed_pages WHERE user_id = sqlc.arg(user_id) AND gone_at IS NULL
    EXCEPT
    SELECT unnest(sqlc.arg(roots)::uuid[]), unnest(sqlc.arg(pages)::uuid[])
)
UPDATE followed_pages SET gone_at = sqlc.arg(asked_at)::timestamptz
FROM gone
WHERE followed_pages.user_id = sqlc.arg(user_id) AND followed_pages.gone_at IS NULL
    AND followed_pages.root_id = gone.root_id AND followed_pages.page_id = gone.page_id;

-- name: SaveUnseenPages :exec
-- Followed pages that the user has never seen with the current key. They have
-- not just left, so events for them are not expected.
INSERT INTO followed_pages (user_id, root_id, page_id, gone_at)
SELECT DISTINCT subscriptions.user_id, subscriptions.page_id, subscriptions.page_id, '-infinity'::timestamptz
FROM subscriptions WHERE subscriptions.user_id = $1
ON CONFLICT DO NOTHING;

-- name: FindMovedPage :many
-- Where the page is, and where it was until recently.
SELECT user_id, root_id FROM followed_pages
WHERE page_id = sqlc.arg(page_id) AND archived_at IS NULL
    AND (gone_at IS NULL OR gone_at > sqlc.arg(recent)::timestamptz);

-- name: ArchivePage :many
UPDATE followed_pages
SET archived_at = sqlc.arg(at)::timestamptz, gone_at = coalesce(gone_at, sqlc.arg(at)::timestamptz)
WHERE page_id = sqlc.arg(page_id)
    AND (archived_at IS NOT NULL OR gone_at IS NULL OR gone_at > sqlc.arg(recent)::timestamptz)
RETURNING user_id, root_id;

-- name: RestorePage :exec
-- Only affects users who do not see the page again. Either it is already back in
-- the archive, which an event is about to say, or it is out of their sight.
UPDATE followed_pages SET archived_at = NULL, gone_at = sqlc.arg(at)::timestamptz
WHERE page_id = sqlc.arg(page_id) AND archived_at IS NOT NULL;

-- name: PurgeFollowedPage :many
-- A page that is itself followed stays known as one that is gone.
UPDATE followed_pages SET archived_at = NULL, gone_at = '-infinity'
WHERE page_id = sqlc.arg(page_id) AND root_id = page_id
    AND (archived_at IS NOT NULL OR gone_at IS NULL OR gone_at > sqlc.arg(recent)::timestamptz)
RETURNING user_id, root_id;

-- name: PurgePage :many
DELETE FROM followed_pages
WHERE page_id = sqlc.arg(page_id) AND root_id <> page_id
    AND (archived_at IS NOT NULL OR gone_at IS NULL OR gone_at > sqlc.arg(recent)::timestamptz)
RETURNING user_id, root_id;

-- name: ForgetPages :exec
-- Removes pages that left long ago and those that nobody follows any more.
DELETE FROM followed_pages
WHERE (archived_at IS NULL AND root_id <> page_id AND gone_at < sqlc.arg(recent)::timestamptz) OR NOT EXISTS (
    SELECT 1 FROM subscriptions
    WHERE subscriptions.user_id = followed_pages.user_id AND subscriptions.page_id = followed_pages.root_id
);
