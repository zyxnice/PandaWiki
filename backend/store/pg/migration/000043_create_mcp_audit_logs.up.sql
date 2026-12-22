-- One row per MCP tool call: who (user_id, token_id), knowledge base, tool,
-- document, draft version before and after a write, result, client ip and
-- user agent. Bodies and tokens are never stored. A write inserts its row as
-- 'pending' first and then sets the result. Kept 180 days, deleted in small
-- batches by primary key.
CREATE TABLE IF NOT EXISTS mcp_audit_logs (
    id           bigserial   NOT NULL,
    user_id      text        NOT NULL,
    token_id     text        NOT NULL,
    kb_id        text        NOT NULL,
    tool         text        NOT NULL,
    node_id      text        NOT NULL DEFAULT '',
    base_version text        NOT NULL DEFAULT '',
    new_version  text        NOT NULL DEFAULT '',
    result       text        NOT NULL,
    reason       text        NOT NULL DEFAULT '',
    ip           text        NOT NULL DEFAULT '',
    user_agent   text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT mcp_audit_logs_pkey PRIMARY KEY (id)
);

CREATE INDEX IF NOT EXISTS idx_mcp_audit_logs_kb_id_id ON mcp_audit_logs (kb_id, id);
CREATE INDEX IF NOT EXISTS idx_mcp_audit_logs_token_id_id ON mcp_audit_logs (token_id, id);
CREATE INDEX IF NOT EXISTS idx_mcp_audit_logs_created_at ON mcp_audit_logs (created_at);
