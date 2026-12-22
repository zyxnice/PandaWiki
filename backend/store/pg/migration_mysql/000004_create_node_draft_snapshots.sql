-- Copies of a document's draft (title, body, content type) taken just before
-- a write replaced it, so a broken draft can be restored. version is the
-- replaced draft's version (domain.NodeDraftVersion); editor_id / edited_at
-- describe who last wrote it; source / operator_id / created_at the write
-- that replaced it (admin, mcp or restore). content_size is the body's
-- length in bytes, so retention never reads bodies. Kept per node: the
-- newest 50 and at most 64 MiB, for 30 days; rows of deleted documents and
-- knowledge bases are removed after the deletion. New table only (version 3
-- is left to the MCP token table); rollback script:
-- store/pg/migration_mysql_down/000004_create_node_draft_snapshots.sql
CREATE TABLE IF NOT EXISTS node_draft_snapshots (
  id           BIGINT NOT NULL AUTO_INCREMENT,
  kb_id        VARBINARY(191) NOT NULL,
  node_id      VARBINARY(191) NOT NULL,
  name         TEXT NULL,
  content      LONGTEXT NULL,
  content_type VARCHAR(32) NOT NULL DEFAULT '',
  content_size BIGINT NOT NULL DEFAULT 0,
  version      VARBINARY(64) NOT NULL,
  editor_id    VARBINARY(191) NOT NULL DEFAULT '',
  edited_at    DATETIME(6) NULL,
  source       VARCHAR(16) NOT NULL,
  operator_id  VARBINARY(191) NOT NULL DEFAULT '',
  created_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  KEY idx_node_draft_snapshots_node_id_id (node_id, id),
  KEY idx_node_draft_snapshots_kb_id (kb_id),
  KEY idx_node_draft_snapshots_created_at (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
