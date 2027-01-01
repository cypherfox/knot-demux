-- +goose Up
ALTER TABLE users ADD COLUMN email_verified boolean NOT NULL DEFAULT false;

CREATE TABLE tenants (
    id         uuid PRIMARY KEY,
    name       text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE memberships (
    tenant_id uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
    user_id   uuid NOT NULL REFERENCES users ON DELETE CASCADE,
    role      text NOT NULL CHECK (role IN ('admin', 'member')),
    PRIMARY KEY (tenant_id, user_id)
);
CREATE INDEX memberships_user_id ON memberships (user_id);

CREATE TABLE invitations (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
    email      text NOT NULL, -- in lower case
    expires_at timestamptz NOT NULL,
    UNIQUE (tenant_id, email)
);
CREATE INDEX invitations_email ON invitations (email);

-- Who created which tenant, for the limit per user. It is a table of its own
-- because creators must not see a tenant any more after leaving it.
CREATE TABLE tenant_creations (
    tenant_id uuid PRIMARY KEY REFERENCES tenants ON DELETE CASCADE,
    user_id   uuid NOT NULL REFERENCES users ON DELETE CASCADE
);
CREATE INDEX tenant_creations_user_id ON tenant_creations (user_id);

-- Row-level security is a second barrier between tenants, in case a query or
-- an application check is wrong. Each transaction says who is asking, and
-- without that it sees nothing. FORCE is needed because demux owns the tables.
CREATE FUNCTION current_tenant_ids() RETURNS uuid[] LANGUAGE sql STABLE
RETURN coalesce(nullif(current_setting('demux.tenant_ids', true), ''), '{}')::uuid[];

CREATE FUNCTION current_user_id() RETURNS uuid LANGUAGE sql STABLE
RETURN nullif(current_setting('demux.user_id', true), '')::uuid;

-- The user's address, only if the identity provider has verified it.
CREATE FUNCTION current_email() RETURNS text LANGUAGE sql STABLE
RETURN nullif(current_setting('demux.email', true), '');

ALTER TABLE tenants ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenants FORCE ROW LEVEL SECURITY;
ALTER TABLE memberships ENABLE ROW LEVEL SECURITY;
ALTER TABLE memberships FORCE ROW LEVEL SECURITY;
ALTER TABLE invitations ENABLE ROW LEVEL SECURITY;
ALTER TABLE invitations FORCE ROW LEVEL SECURITY;
ALTER TABLE tenant_creations ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenant_creations FORCE ROW LEVEL SECURITY;

CREATE POLICY own_tenants ON tenants
    USING (id = ANY ((SELECT current_tenant_ids())::uuid[]));
-- An invitation shows the name of its tenant.
CREATE POLICY invited ON tenants FOR SELECT
    USING (EXISTS (SELECT 1 FROM invitations
                   WHERE invitations.tenant_id = tenants.id AND invitations.email = current_email()));

CREATE POLICY own_tenants ON memberships
    USING (tenant_id = ANY ((SELECT current_tenant_ids())::uuid[]));
-- The list of a user's tenants is read from here.
CREATE POLICY own_memberships ON memberships FOR SELECT
    USING (user_id = (SELECT current_user_id()));

CREATE POLICY own_tenants ON invitations
    USING (tenant_id = ANY ((SELECT current_tenant_ids())::uuid[]));
CREATE POLICY invited ON invitations FOR SELECT
    USING (email = (SELECT current_email()));
CREATE POLICY answer ON invitations FOR DELETE
    USING (email = (SELECT current_email()));

CREATE POLICY own_creations ON tenant_creations
    USING (user_id = (SELECT current_user_id()));

-- +goose Down
DROP TABLE tenant_creations, invitations, memberships, tenants;
DROP FUNCTION current_tenant_ids, current_user_id, current_email;
ALTER TABLE users DROP COLUMN email_verified;
