-- Personal tokens for the MCP endpoint (Claude Code, Codex): one account, one
-- knowledge base, document management or full control. Only the SHA-256 of
-- the token (hex) and its first characters (to tell tokens apart) are kept;
-- the token itself is shown once when it is created. Every request re-checks
-- expiry, revocation, the account and its permission on the knowledge base,
-- so nothing here is cached. last_used_* are written at most once a minute
-- per token. New table only; rollback script:
-- store/pg/migration_mysql_down/000003_create_mcp_tokens.sql
CREATE TABLE IF NOT EXISTS mcp_tokens (
  id           VARBINARY(191) NOT NULL,
  user_id      VARBINARY(191) NOT NULL,
  kb_id        VARBINARY(191) NOT NULL,
  name         VARCHAR(191) NOT NULL,
  token_hash   VARBINARY(64) NOT NULL,
  token_prefix VARCHAR(32) NOT NULL,
  permission   VARCHAR(64) NOT NULL,
  expires_at   DATETIME(6) NOT NULL,
  revoked_at   DATETIME(6) NULL,
  revoked_by   VARBINARY(191) NULL,
  last_used_at DATETIME(6) NULL,
  last_used_ip VARCHAR(64) NULL,
  created_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  UNIQUE KEY uniq_mcp_tokens_token_hash (token_hash),
  KEY idx_mcp_tokens_user_id_kb_id (user_id, kb_id),
  KEY idx_mcp_tokens_kb_id (kb_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
