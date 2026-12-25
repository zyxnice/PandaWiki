-- What reviewing a contribution (contributes: a document or a change a
-- reader submitted) needs besides the contribution itself: the target
-- folder, the published version it was written against, the reason of a
-- refusal, and a numbered slot while it is pending. The unique index on the
-- slot caps the pending contributions of one submitter per document even
-- when several are sent at once; a handled contribution has no slot (NULL).
-- submitter is "auth:<id>" or an address key, only used to count.
-- Not one of the versions 45 to 47 that 000048 left free: a database that is
-- at 48 already never runs them. Versions 49 to 51 are left to other
-- features.
CREATE TABLE IF NOT EXISTS contribute_reviews (
    contribute_id   text        NOT NULL,
    kb_id           text        NOT NULL,
    submitter       text        NOT NULL,
    node_id         text        NOT NULL DEFAULT '',
    pending_slot    integer,
    parent_id       text        NOT NULL DEFAULT '',
    base_release_id text        NOT NULL DEFAULT '',
    base_version    text        NOT NULL DEFAULT '',
    audit_reason    text        NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT contribute_reviews_pkey PRIMARY KEY (contribute_id)
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_contribute_reviews_pending
    ON contribute_reviews (kb_id, submitter, node_id, pending_slot);
