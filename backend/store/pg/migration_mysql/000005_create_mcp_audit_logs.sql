-- One row per MCP tool call (POST /api/mcp): who (user_id, token_id), on
-- which knowledge base, which tool and document, the draft version before
-- and after a write, the result and the client (ip, user_agent). Bodies and
-- tokens are never stored. A write first inserts its row as 'pending' and
-- then sets the result, so no write can succeed without a row; reason is a
-- short code (e.g. html_forbidden, rate_limited), never document text.
-- Kept 180 days, deleted in small batches by primary key (consumer cron).
-- New table only; rollback script:
-- store/pg/migration_mysql_down/000005_create_mcp_audit_logs.sql
CREATE TABLE IF NOT EXISTS mcp_audit_logs (
  id           BIGINT NOT NULL AUTO_INCREMENT,
  user_id      VARBINARY(191) NOT NULL,
  token_id     VARBINARY(191) NOT NULL,
  kb_id        VARBINARY(191) NOT NULL,
  tool         VARCHAR(32) NOT NULL,
  node_id      VARBINARY(191) NOT NULL DEFAULT '',
  base_version VARBINARY(64) NOT NULL DEFAULT '',
  new_version  VARBINARY(64) NOT NULL DEFAULT '',
  result       VARCHAR(16) NOT NULL,
  reason       VARCHAR(64) NOT NULL DEFAULT '',
  ip           VARCHAR(64) NOT NULL DEFAULT '',
  user_agent   VARCHAR(255) NOT NULL DEFAULT '',
  created_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  KEY idx_mcp_audit_logs_kb_id_id (kb_id, id),
  KEY idx_mcp_audit_logs_token_id_id (token_id, id),
  KEY idx_mcp_audit_logs_created_at (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
