-- +goose Up
-- Who changed what in a tenant. Names are kept as they were, because what they
-- belong to may be gone. Page titles and the URLs of sinks are never stored.
CREATE TABLE audit_log (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id  uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
    at         timestamptz NOT NULL,
    user_id    uuid NOT NULL REFERENCES users,
    token_name text, -- of the API token that was used
    action     text NOT NULL,
    object     text, -- name of the sink, member or API token, or an email address
    old_name   text,
    changed    text[],
    page_id    uuid,
    subtree    boolean,
    role       text
);
CREATE INDEX audit_log_tenant_id_id ON audit_log (tenant_id, id);
CREATE INDEX audit_log_at ON audit_log (at);

-- Users can only add what they did themselves, and only admins can read it.
-- Nobody can change it. Deleting a tenant deletes its log.
ALTER TABLE audit_log ENABLE ROW LEVEL SECURITY;
ALTER TABLE audit_log FORCE ROW LEVEL SECURITY;
CREATE POLICY own_changes ON audit_log FOR INSERT
    WITH CHECK (tenant_id = ANY ((SELECT current_tenant_ids())::uuid[]) AND user_id = (SELECT current_user_id()));
CREATE POLICY admins ON audit_log FOR SELECT
    USING (tenant_id = ANY ((SELECT current_tenant_ids())::uuid[]) AND EXISTS (
        SELECT 1 FROM memberships WHERE memberships.tenant_id = audit_log.tenant_id
            AND memberships.user_id = (SELECT current_user_id()) AND memberships.role = 'admin'));
-- Old entries are removed in the name of the forwarder.
CREATE POLICY read_old ON audit_log FOR SELECT USING ((SELECT is_forwarder()));
CREATE POLICY remove_old ON audit_log FOR DELETE USING ((SELECT is_forwarder()));

-- Admins can have demux check what the members of a tenant see in Knot. Only a
-- request that says so can read the members' keys, which are encrypted.
CREATE POLICY access_check ON knot_keys FOR SELECT
    USING (EXISTS (
        SELECT 1 FROM memberships AS admins JOIN memberships AS members ON members.tenant_id = admins.tenant_id
        WHERE admins.tenant_id = nullif(current_setting('demux.access_check', true), '')::uuid
            AND admins.user_id = (SELECT current_user_id()) AND admins.role = 'admin'
            AND members.user_id = knot_keys.user_id));

-- +goose Down
DROP POLICY access_check ON knot_keys;
DROP TABLE audit_log;
