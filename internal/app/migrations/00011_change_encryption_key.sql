-- +goose Up
-- Identifies the key with which a replica encrypts. Replicas of older versions
-- leave it empty. Values are encrypted with a new key only once all running
-- replicas have it.
ALTER TABLE replicas ADD COLUMN key_id text NOT NULL DEFAULT '';

-- The forwarder can only read secrets. Demux says separately that it encrypts
-- them again. Requests of users never do this.
CREATE FUNCTION is_reencrypting() RETURNS boolean LANGUAGE sql STABLE
RETURN coalesce(current_setting('demux.reencrypt', true), '') = 'on';
CREATE POLICY reencrypt ON sinks FOR UPDATE USING ((SELECT is_reencrypting()));
CREATE POLICY reencrypt ON knot_keys FOR UPDATE USING ((SELECT is_reencrypting()));

-- +goose Down
DROP POLICY reencrypt ON sinks;
DROP POLICY reencrypt ON knot_keys;
DROP FUNCTION is_reencrypting;
ALTER TABLE replicas DROP COLUMN key_id;
