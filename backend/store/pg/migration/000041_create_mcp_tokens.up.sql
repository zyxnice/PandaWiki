-- Personal tokens for the MCP endpoint: one account, one knowledge base,
-- doc_manage or full_control. Only the SHA-256 of the token (hex) and its
-- first characters are kept; the token is shown once when it is created.
CREATE TABLE IF NOT EXISTS mcp_tokens (
    id           text        PRIMARY KEY,
    user_id      text        NOT NULL,
    kb_id        text        NOT NULL,
    name         text        NOT NULL,
    token_hash   text        NOT NULL,
    token_prefix text        NOT NULL,
    permission   text        NOT NULL,
    expires_at   timestamptz NOT NULL,
    revoked_at   timestamptz,
    revoked_by   text,
    last_used_at timestamptz,
    last_used_ip text,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT uniq_mcp_tokens_token_hash UNIQUE (token_hash)
);

CREATE INDEX IF NOT EXISTS idx_mcp_tokens_user_id_kb_id ON mcp_tokens (user_id, kb_id);
CREATE INDEX IF NOT EXISTS idx_mcp_tokens_kb_id ON mcp_tokens (kb_id);
