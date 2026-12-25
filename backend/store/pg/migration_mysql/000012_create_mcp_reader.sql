-- Read-only MCP keys of readers. mcp_reader_tokens: one reader (visitor
-- identity auth_id, checked together with its WeCom userid because MySQL 5.7
-- can hand out an id again), one knowledge base. Only the SHA-256 of the key
-- (hex) and its first characters are kept; the key is shown once when it is
-- created. mcp_reader_settings: whether readers may use it (no row = off).
-- New tables only; rollback script:
-- store/pg/migration_mysql_down/000012_create_mcp_reader.sql
CREATE TABLE IF NOT EXISTS mcp_reader_tokens (
  id           VARBINARY(191) NOT NULL,
  kb_id        VARBINARY(191) NOT NULL,
  auth_id      BIGINT NOT NULL,
  wecom_userid VARBINARY(191) NOT NULL,
  name         VARCHAR(191) NOT NULL,
  token_hash   VARBINARY(64) NOT NULL,
  token_prefix VARCHAR(32) NOT NULL,
  expires_at   DATETIME(6) NOT NULL,
  revoked_at   DATETIME(6) NULL,
  revoked_by   VARBINARY(191) NULL,
  last_used_at DATETIME(6) NULL,
  last_used_ip VARCHAR(64) NULL,
  created_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  UNIQUE KEY uniq_mcp_reader_tokens_token_hash (token_hash),
  KEY idx_mcp_reader_tokens_kb_id_auth_id (kb_id, auth_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS mcp_reader_settings (
  kb_id      VARBINARY(191) NOT NULL,
  enabled    TINYINT(1) NOT NULL DEFAULT 0,
  updated_by VARBINARY(191) NOT NULL DEFAULT '',
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (kb_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
