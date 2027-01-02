-- +goose Up
-- Whether Knot rejected the user's key when it was last asked.
ALTER TABLE page_lists ADD COLUMN rejected boolean NOT NULL DEFAULT false;

-- Users note themselves that a key works, as Knot has just accepted it.
CREATE POLICY own_list ON page_lists
    USING (user_id = (SELECT current_user_id()));

-- Members may know whether the subscriptions in their tenants work. The
-- subscriptions in these policies are only those of the current tenants.
CREATE POLICY used_in_own_tenants ON page_lists FOR SELECT
    USING (EXISTS (SELECT 1 FROM subscriptions WHERE subscriptions.user_id = page_lists.user_id));
CREATE POLICY used_in_own_tenants ON followed_pages FOR SELECT
    USING (page_id = root_id AND EXISTS (
        SELECT 1 FROM subscriptions
        WHERE subscriptions.user_id = followed_pages.user_id AND subscriptions.page_id = followed_pages.root_id));

-- Why a subscription brings no events, NULL if it does. If asked_at is too long
-- ago, it does not either, because Knot has not answered since then.
CREATE VIEW subscription_states WITH (security_invoker = true) AS
SELECT subscriptions.sink_id, subscriptions.page_id, page_lists.asked_at,
    CASE
        WHEN memberships.user_id IS NULL THEN 'left_tenant'
        WHEN page_lists.user_id IS NULL THEN 'no_key'
        WHEN page_lists.rejected THEN 'key_rejected'
        WHEN followed_pages.archived_at IS NOT NULL THEN 'page_archived'
        WHEN followed_pages.gone_at IS NOT NULL THEN 'page_not_visible'
    END AS paused
FROM subscriptions
LEFT JOIN memberships
    ON memberships.tenant_id = subscriptions.tenant_id AND memberships.user_id = subscriptions.user_id
LEFT JOIN page_lists ON page_lists.user_id = subscriptions.user_id
LEFT JOIN followed_pages ON followed_pages.user_id = subscriptions.user_id
    AND followed_pages.root_id = subscriptions.page_id AND followed_pages.page_id = subscriptions.page_id;

-- +goose Down
DROP VIEW subscription_states;
DROP POLICY used_in_own_tenants ON followed_pages;
DROP POLICY used_in_own_tenants ON page_lists;
DROP POLICY own_list ON page_lists;
ALTER TABLE page_lists DROP COLUMN rejected;
