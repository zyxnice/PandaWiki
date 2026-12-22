-- WeCom (and future) SSO identities mapped to local admin-console users.
CREATE TABLE IF NOT EXISTS user_identities (
    id          BIGSERIAL PRIMARY KEY,
    user_id     text        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    source_type text        NOT NULL,
    union_id    text        NOT NULL,
    name        text        NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT user_identities_source_union_uniq UNIQUE (source_type, union_id)
);

CREATE INDEX IF NOT EXISTS user_identities_user_id_idx ON user_identities (user_id);

-- One knowledge-base access record per WeCom member and knowledge base.
CREATE UNIQUE INDEX IF NOT EXISTS auths_wecom_kb_union_uniq ON auths (kb_id, union_id) WHERE source_type = 'wecom';
