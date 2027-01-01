-- +goose Up
-- The forwarder works for all tenants. It says so in its transactions, and can
-- then read what decides where events go, but change nothing except the status
-- of sinks. Requests of users never do this.
CREATE FUNCTION is_forwarder() RETURNS boolean LANGUAGE sql STABLE
RETURN coalesce(current_setting('demux.forwarder', true), '') = 'on';

CREATE POLICY forwarder ON sinks FOR SELECT USING ((SELECT is_forwarder()));
CREATE POLICY forwarder ON subscriptions FOR SELECT USING ((SELECT is_forwarder()));
CREATE POLICY forwarder ON memberships FOR SELECT USING ((SELECT is_forwarder()));
CREATE POLICY forwarder ON knot_keys FOR SELECT USING ((SELECT is_forwarder()));

-- Running replicas. Each one connects to every target by itself.
CREATE TABLE replicas (
    id      uuid PRIMARY KEY,
    seen_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sink_connections (
    sink_id    uuid NOT NULL,
    tenant_id  uuid NOT NULL,
    replica_id uuid NOT NULL REFERENCES replicas ON DELETE CASCADE,
    connected  boolean NOT NULL,
    PRIMARY KEY (sink_id, replica_id),
    FOREIGN KEY (sink_id, tenant_id) REFERENCES sinks (id, tenant_id) ON DELETE CASCADE
);
CREATE INDEX sink_connections_replica_id ON sink_connections (replica_id);

-- Kept per sink, because a tenant must not see the deliveries that other
-- tenants cause at a shared target.
CREATE TABLE sink_activity (
    sink_id          uuid PRIMARY KEY,
    tenant_id        uuid NOT NULL,
    last_delivery_at timestamptz,
    last_error       text,
    last_error_at    timestamptz,
    FOREIGN KEY (sink_id, tenant_id) REFERENCES sinks (id, tenant_id) ON DELETE CASCADE
);

ALTER TABLE sink_connections ENABLE ROW LEVEL SECURITY;
ALTER TABLE sink_connections FORCE ROW LEVEL SECURITY;
ALTER TABLE sink_activity ENABLE ROW LEVEL SECURITY;
ALTER TABLE sink_activity FORCE ROW LEVEL SECURITY;
CREATE POLICY own_tenants ON sink_connections
    USING (tenant_id = ANY ((SELECT current_tenant_ids())::uuid[]));
CREATE POLICY own_tenants ON sink_activity
    USING (tenant_id = ANY ((SELECT current_tenant_ids())::uuid[]));
CREATE POLICY forwarder ON sink_connections USING ((SELECT is_forwarder()));
CREATE POLICY forwarder ON sink_activity USING ((SELECT is_forwarder()));

-- Tells all replicas to read their routes again. Postgres sends it on commit,
-- and only once per transaction.
-- +goose StatementBegin
CREATE FUNCTION notify_routes() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('demux_routes', '');
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER notify_routes AFTER INSERT OR UPDATE OR DELETE ON sinks
    FOR EACH STATEMENT EXECUTE FUNCTION notify_routes();
CREATE TRIGGER notify_routes AFTER INSERT OR UPDATE OR DELETE ON subscriptions
    FOR EACH STATEMENT EXECUTE FUNCTION notify_routes();
CREATE TRIGGER notify_routes AFTER INSERT OR UPDATE OR DELETE ON memberships
    FOR EACH STATEMENT EXECUTE FUNCTION notify_routes();
CREATE TRIGGER notify_routes AFTER INSERT OR UPDATE OR DELETE ON knot_keys
    FOR EACH STATEMENT EXECUTE FUNCTION notify_routes();

-- +goose Down
DROP TABLE sink_activity, sink_connections, replicas;
DROP TRIGGER notify_routes ON sinks;
DROP TRIGGER notify_routes ON subscriptions;
DROP TRIGGER notify_routes ON memberships;
DROP TRIGGER notify_routes ON knot_keys;
DROP POLICY forwarder ON sinks;
DROP POLICY forwarder ON subscriptions;
DROP POLICY forwarder ON memberships;
DROP POLICY forwarder ON knot_keys;
DROP FUNCTION notify_routes, is_forwarder;
