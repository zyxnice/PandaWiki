-- Whether a document or folder takes its parent folder's permissions
-- (inherit = 1; at the top level: open) or keeps its own (inherit = 0). No
-- row means its own, so documents written before this table keep their
-- permissions. The inherited result is written into nodes.permissions and
-- node_auth_groups: every reader, and an image older than this migration,
-- only reads those. Rows of deleted documents and knowledge bases are
-- removed with them. New table only (version 5 is left to the MCP service);
-- rollback script: store/pg/migration_mysql_down/000006_create_node_acl_inherits.sql
CREATE TABLE IF NOT EXISTS node_acl_inherits (
  node_id    VARBINARY(191) NOT NULL,
  kb_id      VARBINARY(191) NOT NULL,
  inherit    TINYINT(1) NOT NULL DEFAULT 0,
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (node_id),
  KEY idx_node_acl_inherits_kb_id (kb_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
