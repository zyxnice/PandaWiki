-- Read-only MCP keys of readers. mcp_reader_tokens: one reader (visitor
-- identity auth_id, checked together with its WeCom userid because ids can be
-- handed out again), one knowledge base. Only the SHA-256 of the key (hex) and
-- its first characters are kept; the key is shown once when it is created.
-- mcp_reader_settings: whether readers may use it (no row = off).
-- New tables only.
CREATE TABLE IF NOT EXISTS mcp_reader_tokens (
    id           text        PRIMARY KEY,
    kb_id        text        NOT NULL,
    auth_id      bigint      NOT NULL,
    wecom_userid text        NOT NULL,
    name         text        NOT NULL,
    token_hash   text        NOT NULL,
    token_prefix text        NOT NULL,
    expires_at   timestamptz NOT NULL,
    revoked_at   timestamptz,
    revoked_by   text,
    last_used_at timestamptz,
    last_used_ip text,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT uniq_mcp_reader_tokens_token_hash UNIQUE (token_hash)
);

CREATE INDEX IF NOT EXISTS idx_mcp_reader_tokens_kb_id_auth_id ON mcp_reader_tokens (kb_id, auth_id);

CREATE TABLE IF NOT EXISTS mcp_reader_settings (
    kb_id      text        PRIMARY KEY,
    enabled    boolean     NOT NULL DEFAULT false,
    updated_by text        NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now()
);
