-- +goose Up
-- Knot lists neither archived pages nor where a page was before a move. So
-- demux keeps which pages are covered by the pages that a user follows. All
-- replicas share this, as each event of Knot reaches only one of them.
CREATE TABLE page_lists (
    user_id  uuid PRIMARY KEY REFERENCES knot_keys ON DELETE CASCADE,
    asked_at timestamptz NOT NULL -- when the latest list was requested from Knot
);

CREATE TABLE followed_pages (
    user_id     uuid NOT NULL REFERENCES page_lists ON DELETE CASCADE,
    root_id     uuid NOT NULL, -- the page that is followed
    page_id     uuid NOT NULL, -- the same page or one below it
    gone_at     timestamptz,   -- since when the user does not see it there
    archived_at timestamptz,
    PRIMARY KEY (user_id, root_id, page_id)
);
CREATE INDEX followed_pages_page_id ON followed_pages (page_id);

-- Only for the forwarder.
ALTER TABLE page_lists ENABLE ROW LEVEL SECURITY;
ALTER TABLE page_lists FORCE ROW LEVEL SECURITY;
ALTER TABLE followed_pages ENABLE ROW LEVEL SECURITY;
ALTER TABLE followed_pages FORCE ROW LEVEL SECURITY;
CREATE POLICY forwarder ON page_lists USING ((SELECT is_forwarder()));
CREATE POLICY forwarder ON followed_pages USING ((SELECT is_forwarder()));

-- +goose Down
DROP TABLE followed_pages, page_lists;
