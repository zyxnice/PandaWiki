-- When and from where an API token was last used, for the token list of a
-- knowledge base: one row per token, written at most once a minute. No row
-- means never used (or only before this table). Versions 45 and 46 are left
-- to other features.
CREATE TABLE IF NOT EXISTS api_token_uses (
    token_id     text        NOT NULL,
    last_used_at timestamptz NOT NULL,
    last_used_ip text        NOT NULL DEFAULT '',
    CONSTRAINT api_token_uses_pkey PRIMARY KEY (token_id)
);
