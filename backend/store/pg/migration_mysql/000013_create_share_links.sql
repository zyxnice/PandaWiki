-- External share links (docs/adr/ADR-0002-external-share-links.md).
-- share_links: one folder or document of one knowledge base. Only the SHA-256
-- of the link token (hex), its first characters and an AES-GCM copy are kept;
-- the password as a bcrypt hash and an AES-GCM copy ('' for anonymous links).
-- expires_at NULL = permanent. include_partial: full control chose to show
-- content open only to some members ("部分开放") through this link; "完全禁止"
-- is never shown. creator_name: the creator's account at creation, shown
-- once it is deleted. node_name is TEXT like the name of a node (no default:
-- MySQL 5.7 has none for TEXT). session_version is raised to end every open
-- session. share_link_settings: whether a knowledge base allows them (no row
-- = off). share_link_visits: documents opened and wrong passwords, kept 90
-- days. share_link_audits: who created, changed, disabled or deleted a link;
-- kept when the link is deleted. New tables only; rollback script:
-- store/pg/migration_mysql_down/000013_create_share_links.sql
CREATE TABLE IF NOT EXISTS share_links (
  id                VARBINARY(191) NOT NULL,
  kb_id             VARBINARY(191) NOT NULL,
  node_id           VARBINARY(191) NOT NULL,
  node_name         TEXT NOT NULL,
  node_type         SMALLINT NOT NULL DEFAULT 0,
  token_hash        VARBINARY(64) NOT NULL,
  token_prefix      VARCHAR(32) NOT NULL,
  token_cipher      VARCHAR(255) NOT NULL DEFAULT '',
  password_hash     VARCHAR(255) NOT NULL DEFAULT '',
  password_cipher   VARCHAR(255) NOT NULL DEFAULT '',
  include_partial   TINYINT(1) NOT NULL DEFAULT 0,
  expires_at        DATETIME(6) NULL,
  disabled_at       DATETIME(6) NULL,
  disabled_by       VARBINARY(191) NOT NULL DEFAULT '',
  session_version   BIGINT NOT NULL DEFAULT 1,
  creator_id        VARBINARY(191) NOT NULL,
  creator_name      VARCHAR(255) NOT NULL DEFAULT '',
  updated_by        VARBINARY(191) NOT NULL DEFAULT '',
  visit_count       BIGINT NOT NULL DEFAULT 0,
  password_failures BIGINT NOT NULL DEFAULT 0,
  last_visited_at   DATETIME(6) NULL,
  created_at        DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at        DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  UNIQUE KEY uniq_share_links_token_hash (token_hash),
  KEY idx_share_links_kb_id (kb_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS share_link_settings (
  kb_id      VARBINARY(191) NOT NULL,
  enabled    TINYINT(1) NOT NULL DEFAULT 0,
  updated_by VARBINARY(191) NOT NULL DEFAULT '',
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (kb_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS share_link_visits (
  id         BIGINT NOT NULL AUTO_INCREMENT,
  link_id    VARBINARY(191) NOT NULL,
  kb_id      VARBINARY(191) NOT NULL,
  kind       VARCHAR(32) NOT NULL,
  node_id    VARBINARY(191) NOT NULL DEFAULT '',
  ip         VARCHAR(64) NOT NULL DEFAULT '',
  browser    VARCHAR(64) NOT NULL DEFAULT '',
  user_agent VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  KEY idx_share_link_visits_link_id (link_id, created_at),
  KEY idx_share_link_visits_created_at (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS share_link_audits (
  id           VARBINARY(191) NOT NULL,
  kb_id        VARBINARY(191) NOT NULL,
  link_id      VARBINARY(191) NOT NULL,
  node_id      VARBINARY(191) NOT NULL DEFAULT '',
  node_name    TEXT NOT NULL,
  token_prefix VARCHAR(32) NOT NULL DEFAULT '',
  action       VARCHAR(32) NOT NULL,
  detail       VARCHAR(1024) NOT NULL DEFAULT '',
  actor_id     VARBINARY(191) NOT NULL DEFAULT '',
  created_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  KEY idx_share_link_audits_kb_id (kb_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
