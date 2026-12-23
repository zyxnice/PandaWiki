-- Attachment access control (off by default, per knowledge base).
-- file_owners: which knowledge bases a file under /static-file/ belongs to
-- and who uploaded it. file_refs: which drafts, published versions, site
-- settings and comments link to it. key_hash is the SHA-256 of the object
-- key; the key itself, which opens the file in mode off, is not stored.
-- file_access_settings: the mode (no row = off). file_backfill_states: one
-- row, how far the background registration of existing content has come;
-- cutoff_at is when these tables were created. Rows are removed with their
-- document or knowledge base, except the mode and the owners of a knowledge
-- base that was deleted in mode enforce: they keep its files, which stay in
-- object storage, closed. New tables only: an older image ignores them
-- and serves every file to whoever has the link; documents and settings it
-- saves are registered by the next pass of a newer image. Rollback script:
-- store/pg/migration_mysql_down/000011_create_file_access.sql
CREATE TABLE IF NOT EXISTS file_owners (
  key_hash   VARBINARY(64) NOT NULL,
  kb_id      VARBINARY(191) NOT NULL DEFAULT '',
  kind       VARCHAR(16) NOT NULL,
  uploader   VARBINARY(191) NOT NULL DEFAULT '',
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (key_hash, kb_id),
  KEY idx_file_owners_kb_id (kb_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS file_refs (
  key_hash   VARBINARY(64) NOT NULL,
  ref_type   VARCHAR(16) NOT NULL,
  ref_id     VARBINARY(191) NOT NULL,
  kb_id      VARBINARY(191) NOT NULL,
  node_id    VARBINARY(191) NOT NULL DEFAULT '',
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (key_hash, ref_type, ref_id),
  KEY idx_file_refs_ref (ref_type, ref_id),
  KEY idx_file_refs_kb_id_node_id (kb_id, node_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS file_access_settings (
  kb_id      VARBINARY(191) NOT NULL,
  mode       VARCHAR(16) NOT NULL DEFAULT 'off',
  updated_by VARBINARY(191) NOT NULL DEFAULT '',
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (kb_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS file_backfill_states (
  id              INT NOT NULL,
  phase           VARCHAR(16) NOT NULL DEFAULT '',
  cursor_id       VARBINARY(191) NOT NULL DEFAULT '',
  scanned         BIGINT NOT NULL DEFAULT 0,
  cutoff_at       DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  covered_at      DATETIME(6) NULL,
  pass_started_at DATETIME(6) NULL,
  finished_at     DATETIME(6) NULL,
  updated_at      DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

INSERT IGNORE INTO file_backfill_states (id) VALUES (1);
