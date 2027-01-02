-- +goose Up
-- Each token acts for the member who created it, and disappears with the
-- membership. So it does not work again if the user rejoins. Only a hash is
-- stored, so that reading this table does not let anyone use a token.
CREATE TABLE api_tokens (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL,
    user_id    uuid NOT NULL,
    name       text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    token_hash bytea NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, user_id) REFERENCES memberships (tenant_id, user_id) ON DELETE CASCADE
);
CREATE INDEX api_tokens_tenant_id_user_id ON api_tokens (tenant_id, user_id);

ALTER TABLE api_tokens ENABLE ROW LEVEL SECURITY;
ALTER TABLE api_tokens FORCE ROW LEVEL SECURITY;
CREATE POLICY own_tenants ON api_tokens
    USING (tenant_id = ANY ((SELECT current_tenant_ids())::uuid[]));
-- A request with a token says by its hash who is asking.
CREATE POLICY presented ON api_tokens FOR SELECT
    USING (token_hash = (SELECT decode(nullif(current_setting('demux.api_token', true), ''), 'hex')));

-- +goose Down
DROP TABLE api_tokens;
