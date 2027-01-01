-- +goose Up
CREATE TABLE knot_keys (
    user_id    uuid PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    key        bytea NOT NULL, -- encrypted
    expires_on date            -- as entered by the user, NULL if never
);
ALTER TABLE knot_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE knot_keys FORCE ROW LEVEL SECURITY;
CREATE POLICY own_key ON knot_keys
    USING (user_id = (SELECT current_user_id()));

-- Lets subscriptions refer to a sink together with its tenant.
ALTER TABLE sinks ADD UNIQUE (id, tenant_id);

-- Page titles are not stored: they may be shown only to members who can see
-- the page in Knot at that moment.
CREATE TABLE subscriptions (
    sink_id    uuid NOT NULL,
    tenant_id  uuid NOT NULL,
    page_id    uuid NOT NULL,
    subtree    boolean NOT NULL,
    user_id    uuid NOT NULL REFERENCES users, -- whose access to Knot it uses
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (sink_id, page_id),
    FOREIGN KEY (sink_id, tenant_id) REFERENCES sinks (id, tenant_id) ON DELETE CASCADE
);
CREATE INDEX subscriptions_user_id ON subscriptions (user_id);
ALTER TABLE subscriptions ENABLE ROW LEVEL SECURITY;
ALTER TABLE subscriptions FORCE ROW LEVEL SECURITY;
CREATE POLICY own_tenants ON subscriptions
    USING (tenant_id = ANY ((SELECT current_tenant_ids())::uuid[]));

-- +goose Down
DROP TABLE subscriptions, knot_keys;
ALTER TABLE sinks DROP CONSTRAINT sinks_id_tenant_id_key;
