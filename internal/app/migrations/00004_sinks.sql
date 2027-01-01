-- +goose Up
CREATE TABLE sinks (
    id         uuid PRIMARY KEY,
    tenant_id  uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
    name       text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    type       text NOT NULL,
    url        text NOT NULL,
    token      bytea, -- encrypted, NULL if there is none
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sinks_tenant_id ON sinks (tenant_id);

ALTER TABLE sinks ENABLE ROW LEVEL SECURITY;
ALTER TABLE sinks FORCE ROW LEVEL SECURITY;
CREATE POLICY own_tenants ON sinks
    USING (tenant_id = ANY ((SELECT current_tenant_ids())::uuid[]));

-- +goose Down
DROP TABLE sinks;
