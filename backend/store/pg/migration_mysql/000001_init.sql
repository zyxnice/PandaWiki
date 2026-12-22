-- Initial MySQL schema, equivalent to PostgreSQL migrations 000001..000039.
--
-- Works on MySQL 5.7.8+ and 8.0. Conventions:
--   * utf8mb4 + utf8mb4_bin: equality, LIKE and unique keys stay
--     case-sensitive, exactly like PostgreSQL text.
--   * identifiers (ids, *_id, token, nonce, union_id): VARBINARY(191). Unlike
--     utf8mb4_bin (a PAD SPACE collation on 5.7) binary strings also keep
--     trailing spaces significant, so matching is byte-exact as in
--     PostgreSQL. Other indexed strings: VARCHAR(191) (fits every index
--     prefix limit, even ROW_FORMAT=COMPACT); unbounded text: TEXT/LONGTEXT.
--   * timestamptz / timestamp -> DATETIME(6), stored in UTC (the session
--     time_zone is pinned to +00:00).
--   * jsonb -> JSON (nullable; 5.7 does not allow JSON defaults).
--   * text[] / int[] -> the PostgreSQL array literal ("{a,b}") in a string
--     column, so pq.StringArray / pq.Int64Array work unchanged. Columns that
--     are NOT NULL DEFAULT '{}' in PostgreSQL are VARCHAR(8192) (TEXT cannot
--     have a default on 5.7); auth_groups.auth_ids can be long and stays TEXT.
--   * every table has a primary key (row-based replication on the shared
--     instance stays cheap).
-- Every statement is idempotent so a half-applied run can be repeated.

CREATE TABLE IF NOT EXISTS users (
  id          VARBINARY(191) NOT NULL,
  account     VARCHAR(191) NULL,
  password    TEXT NULL,
  role        VARCHAR(64) NOT NULL DEFAULT 'user',
  created_at  DATETIME(6) NULL,
  last_access DATETIME(6) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY idx_users_account (account)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS user_identities (
  id          BIGINT NOT NULL AUTO_INCREMENT,
  user_id     VARBINARY(191) NOT NULL,
  source_type VARCHAR(64) NOT NULL,
  union_id    VARBINARY(191) NOT NULL,
  name        VARCHAR(255) NOT NULL DEFAULT '',
  created_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  UNIQUE KEY user_identities_source_union_uniq (source_type, union_id),
  KEY user_identities_user_id_idx (user_id),
  CONSTRAINT user_identities_user_id_fkey FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS knowledge_bases (
  id              VARBINARY(191) NOT NULL,
  name            TEXT NULL,
  access_settings JSON NULL,
  dataset_id      VARBINARY(191) NULL,
  created_at      DATETIME(6) NULL,
  updated_at      DATETIME(6) NULL,
  PRIMARY KEY (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS kb_users (
  id         BIGINT NOT NULL AUTO_INCREMENT,
  kb_id      VARBINARY(191) NOT NULL,
  user_id    VARBINARY(191) NOT NULL,
  perm       VARCHAR(64) NOT NULL DEFAULT 'full_control',
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  UNIQUE KEY uniq_kb_users_kb_id_user_id (kb_id, user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS api_tokens (
  id         VARBINARY(191) NOT NULL,
  kb_id      VARBINARY(191) NOT NULL,
  name       VARCHAR(255) NOT NULL,
  user_id    VARBINARY(191) NOT NULL,
  token      VARBINARY(191) NOT NULL,
  permission VARCHAR(64) NOT NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  UNIQUE KEY api_tokens_token_key (token)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS apps (
  id         VARBINARY(191) NOT NULL,
  kb_id      VARBINARY(191) NULL,
  name       TEXT NULL,
  type       SMALLINT NULL,
  settings   JSON NULL,
  created_at DATETIME(6) NULL,
  updated_at DATETIME(6) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY idx_apps_kb_id_type (kb_id, type)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS auth_configs (
  id           INT NOT NULL AUTO_INCREMENT,
  kb_id        VARBINARY(191) NOT NULL,
  auth_setting JSON NULL,
  source_type  VARCHAR(64) NOT NULL,
  created_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  UNIQUE KEY uniq_auth_configs_source_type_kb_id (source_type, kb_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS auth_groups (
  id             INT NOT NULL AUTO_INCREMENT,
  kb_id          VARBINARY(191) NOT NULL,
  name           VARCHAR(100) NOT NULL,
  auth_ids       TEXT NULL,
  parent_id      INT NULL,
  position       DOUBLE NULL DEFAULT 0,
  sync_id        VARBINARY(191) NOT NULL DEFAULT '',
  sync_parent_id VARBINARY(191) NOT NULL DEFAULT '',
  source_type    VARCHAR(64) NOT NULL DEFAULT '',
  created_at     DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at     DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  KEY idx_auth_groups_kb_id (kb_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- PostgreSQL has a partial unique index
--   UNIQUE (kb_id, union_id) WHERE source_type = 'wecom'.
-- MySQL has no partial indexes; the generated column is NULL for every other
-- source type and NULLs never collide in a unique key.
CREATE TABLE IF NOT EXISTS auths (
  id              INT NOT NULL AUTO_INCREMENT,
  user_info       JSON NULL,
  union_id        VARBINARY(191) NOT NULL,
  ip              VARCHAR(64) NOT NULL,
  kb_id           VARBINARY(191) NOT NULL,
  source_type     VARCHAR(64) NOT NULL,
  last_login_time DATETIME(6) NOT NULL,
  created_at      DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at      DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  wecom_union_id  VARBINARY(191) GENERATED ALWAYS AS (IF(source_type = 'wecom', union_id, NULL)) VIRTUAL,
  PRIMARY KEY (id),
  UNIQUE KEY auths_wecom_kb_union_uniq (kb_id, wecom_union_id),
  KEY idx_auths_kb_id_source_type (kb_id, source_type)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS comments (
  id         VARBINARY(191) NOT NULL,
  user_id    VARBINARY(191) NULL,
  node_id    VARBINARY(191) NOT NULL,
  kb_id      VARBINARY(191) NOT NULL,
  info       JSON NULL,
  parent_id  VARBINARY(191) NULL,
  root_id    VARBINARY(191) NULL,
  content    LONGTEXT NOT NULL,
  status     SMALLINT NOT NULL DEFAULT 0,
  pic_urls   VARCHAR(8192) NOT NULL DEFAULT '{}',
  created_at DATETIME(6) NULL,
  PRIMARY KEY (id),
  KEY idx_comments_kb_id (kb_id),
  KEY idx_comments_node_id (node_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS contributes (
  id            VARBINARY(191) NOT NULL,
  auth_id       BIGINT NULL,
  kb_id         VARBINARY(191) NOT NULL,
  status        VARCHAR(64) NOT NULL,
  type          VARCHAR(64) NOT NULL,
  node_id       VARBINARY(191) NULL,
  name          TEXT NULL,
  content       LONGTEXT NOT NULL,
  reason        TEXT NOT NULL,
  audit_user_id VARBINARY(191) NOT NULL,
  meta          JSON NULL,
  remote_ip     VARCHAR(64) NOT NULL DEFAULT '',
  audit_time    DATETIME(6) NULL,
  created_at    DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at    DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  KEY idx_contributes_kb_id (kb_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS conversations (
  id         VARBINARY(191) NOT NULL,
  nonce      VARBINARY(191) NULL,
  kb_id      VARBINARY(191) NULL,
  app_id     VARBINARY(191) NULL,
  subject    TEXT NULL,
  remote_ip  VARCHAR(64) NULL,
  info       JSON NULL,
  created_at DATETIME(6) NULL,
  PRIMARY KEY (id),
  KEY idx_conversations_app_id (app_id),
  KEY idx_conversations_kb_id (kb_id),
  KEY idx_conversations_created_at (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS conversation_messages (
  id                VARBINARY(191) NOT NULL,
  conversation_id   VARBINARY(191) NULL,
  app_id            VARBINARY(191) NULL,
  kb_id             VARBINARY(191) NOT NULL DEFAULT '',
  parent_id         VARBINARY(191) NULL DEFAULT '',
  role              VARCHAR(64) NULL,
  content           LONGTEXT NULL,
  provider          VARCHAR(191) NULL,
  model             VARCHAR(191) NULL,
  prompt_tokens     BIGINT NULL DEFAULT 0,
  completion_tokens BIGINT NULL DEFAULT 0,
  total_tokens      BIGINT NULL DEFAULT 0,
  remote_ip         VARCHAR(64) NULL,
  info              JSON NULL,
  image_paths       VARCHAR(8192) NOT NULL DEFAULT '{}',
  created_at        DATETIME(6) NULL,
  PRIMARY KEY (id),
  KEY idx_conversation_messages_app_id (app_id),
  KEY idx_conversation_messages_conversation_id (conversation_id),
  KEY idx_conversation_messages_kb_id_created_at (kb_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- PostgreSQL has no primary key here; MySQL gets a surrogate one.
CREATE TABLE IF NOT EXISTS conversation_references (
  id              BIGINT NOT NULL AUTO_INCREMENT,
  conversation_id VARBINARY(191) NULL,
  app_id          VARBINARY(191) NULL,
  node_id         VARBINARY(191) NULL,
  name            TEXT NULL,
  url             TEXT NULL,
  favicon         TEXT NULL,
  PRIMARY KEY (id),
  KEY idx_conversation_references_conversation_id (conversation_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS document_feedbacks (
  id                    BIGINT NOT NULL AUTO_INCREMENT,
  user_id               VARBINARY(191) NULL,
  kb_id                 VARBINARY(191) NOT NULL,
  node_id               VARBINARY(191) NOT NULL DEFAULT '',
  content               LONGTEXT NOT NULL,
  correction_suggestion LONGTEXT NOT NULL,
  info                  JSON NULL,
  created_at            DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  KEY idx_document_feedbacks_kb_id (kb_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS kb_releases (
  id           VARBINARY(191) NOT NULL,
  kb_id        VARBINARY(191) NOT NULL,
  tag          VARCHAR(255) NULL,
  message      TEXT NULL,
  publisher_id VARBINARY(191) NULL DEFAULT '',
  created_at   DATETIME(6) NULL,
  PRIMARY KEY (id),
  KEY idx_kb_releases_kb_id (kb_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS kb_release_node_releases (
  id              VARBINARY(191) NOT NULL,
  kb_id           VARBINARY(191) NOT NULL,
  release_id      VARBINARY(191) NOT NULL,
  node_id         VARBINARY(191) NOT NULL,
  node_release_id VARBINARY(191) NOT NULL,
  nav_id          VARBINARY(191) NULL DEFAULT '',
  created_at      DATETIME(6) NULL,
  PRIMARY KEY (id),
  KEY idx_kb_release_node_releases_kb_id (kb_id),
  KEY idx_kb_release_node_releases_node_id (node_id),
  KEY idx_kb_release_node_releases_release_id_node_release_id (release_id, node_release_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS licenses (
  id         INT NOT NULL AUTO_INCREMENT,
  type       VARCHAR(64) NULL,
  code       TEXT NULL,
  data       LONGBLOB NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS mcp_calls (
  id              INT NOT NULL AUTO_INCREMENT,
  mcp_session_id  VARBINARY(191) NOT NULL,
  kb_id           VARBINARY(191) NOT NULL,
  remote_ip       VARCHAR(64) NULL,
  initialize_req  JSON NULL,
  initialize_resp JSON NULL,
  tool_call_req   JSON NULL,
  tool_call_resp  LONGTEXT NULL,
  created_at      DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  KEY idx_mcp_calls_kb_id (kb_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- Bookkeeping of the Go data migrations (migration/fns), not of this file.
CREATE TABLE IF NOT EXISTS migrations (
  id          INT NOT NULL AUTO_INCREMENT,
  name        VARCHAR(191) NOT NULL,
  executed_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  UNIQUE KEY idx_migrations_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS models (
  id                VARBINARY(191) NOT NULL,
  provider          VARCHAR(191) NULL,
  model             VARCHAR(191) NULL,
  api_key           TEXT NULL,
  api_header        TEXT NULL,
  base_url          TEXT NULL,
  api_version       VARCHAR(191) NULL,
  prompt_tokens     BIGINT NULL DEFAULT 0,
  completion_tokens BIGINT NULL DEFAULT 0,
  total_tokens      BIGINT NULL DEFAULT 0,
  is_active         TINYINT(1) NULL DEFAULT 0,
  type              VARCHAR(191) NOT NULL DEFAULT 'chat',
  parameters        JSON NULL,
  created_at        DATETIME(6) NULL,
  updated_at        DATETIME(6) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY idx_models_type (type)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS navs (
  id         VARBINARY(191) NOT NULL,
  name       VARCHAR(255) NOT NULL,
  position   DOUBLE NULL DEFAULT 0,
  kb_id      VARBINARY(191) NOT NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  KEY idx_navs_kb_id (kb_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS nav_releases (
  id         VARBINARY(191) NOT NULL,
  nav_id     VARBINARY(191) NOT NULL,
  release_id VARBINARY(191) NOT NULL,
  kb_id      VARBINARY(191) NOT NULL,
  name       VARCHAR(255) NOT NULL,
  position   DOUBLE NULL DEFAULT 0,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  KEY idx_nav_releases_kb_id (kb_id),
  KEY idx_nav_releases_release_id (release_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS nodes (
  id          VARBINARY(191) NOT NULL,
  kb_id       VARBINARY(191) NULL,
  doc_id      VARBINARY(191) NULL,
  type        SMALLINT NULL,
  name        TEXT NULL,
  content     LONGTEXT NULL,
  meta        JSON NULL,
  parent_id   VARBINARY(191) NULL,
  position    DOUBLE NULL,
  status      SMALLINT NOT NULL DEFAULT 1,
  visibility  SMALLINT NOT NULL DEFAULT 1,
  permissions JSON NULL,
  creator_id  VARBINARY(191) NOT NULL DEFAULT '',
  editor_id   VARBINARY(191) NOT NULL DEFAULT '',
  edit_time   DATETIME(6) NULL,
  rag_info    JSON NULL,
  nav_id      VARBINARY(191) NULL DEFAULT '',
  created_at  DATETIME(6) NULL,
  updated_at  DATETIME(6) NULL,
  PRIMARY KEY (id),
  KEY idx_nodes_doc_id (doc_id),
  KEY idx_nodes_kb_id (kb_id),
  KEY idx_nodes_parent_id (parent_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS node_releases (
  id           VARBINARY(191) NOT NULL,
  kb_id        VARBINARY(191) NOT NULL,
  node_id      VARBINARY(191) NOT NULL,
  doc_id       VARBINARY(191) NOT NULL,
  type         SMALLINT NULL,
  visibility   SMALLINT NULL,
  name         TEXT NULL,
  meta         JSON NULL,
  content      LONGTEXT NULL,
  parent_id    VARBINARY(191) NULL,
  position     DOUBLE NULL,
  publisher_id VARBINARY(191) NULL DEFAULT '',
  editor_id    VARBINARY(191) NULL DEFAULT '',
  created_at   DATETIME(6) NULL,
  -- NOT NULL: "latest release per node" (DISTINCT ON in PostgreSQL) is
  -- MAX(updated_at) here, which never picks a NULL row
  updated_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  KEY idx_node_releases_doc_id (doc_id),
  KEY idx_node_releases_kb_id (kb_id),
  KEY idx_node_releases_node_id_updated_at (node_id, updated_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS node_release_backup (
  id           VARBINARY(191) NOT NULL,
  kb_id        VARBINARY(191) NOT NULL,
  node_id      VARBINARY(191) NOT NULL,
  doc_id       VARBINARY(191) NOT NULL,
  type         SMALLINT NULL,
  name         TEXT NULL,
  meta         JSON NULL,
  content      LONGTEXT NULL,
  parent_id    VARBINARY(191) NULL,
  position     DOUBLE NULL,
  publisher_id VARBINARY(191) NULL,
  editor_id    VARBINARY(191) NULL,
  created_at   DATETIME(6) NULL,
  updated_at   DATETIME(6) NULL,
  deleted_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  KEY node_release_backup_deleted_at_idx (deleted_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS node_auth_groups (
  id            INT NOT NULL AUTO_INCREMENT,
  node_id       VARBINARY(191) NOT NULL,
  auth_group_id INT NOT NULL,
  perm          VARCHAR(64) NOT NULL,
  created_at    DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at    DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  UNIQUE KEY node_auth_groups_node_id_auth_group_id_perm_key (node_id, auth_group_id, perm),
  KEY idx_node_auth_groups_auth_group_id (auth_group_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS node_stats (
  id         BIGINT NOT NULL AUTO_INCREMENT,
  node_id    VARBINARY(191) NOT NULL,
  pv         BIGINT NOT NULL DEFAULT 0,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  UNIQUE KEY node_stats_node_id_key (node_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS settings (
  id          INT NOT NULL AUTO_INCREMENT,
  kb_id       VARBINARY(191) NOT NULL,
  `key`       VARCHAR(191) NOT NULL,
  value       JSON NOT NULL,
  description TEXT NULL,
  created_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  UNIQUE KEY idx_settings_kb_id_key (kb_id, `key`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS system_settings (
  id          INT NOT NULL AUTO_INCREMENT,
  `key`       VARCHAR(191) NOT NULL,
  value       JSON NOT NULL,
  description TEXT NULL,
  created_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  UNIQUE KEY idx_uniq_system_settings_key (`key`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS stat_pages (
  id           BIGINT NOT NULL AUTO_INCREMENT,
  kb_id        VARBINARY(191) NOT NULL,
  node_id      VARBINARY(191) NOT NULL,
  user_id      BIGINT NULL,
  session_id   VARBINARY(191) NULL,
  scene        INT NOT NULL,
  ip           VARCHAR(64) NULL,
  ua           TEXT NULL,
  browser_name VARCHAR(191) NULL,
  browser_os   VARCHAR(191) NULL,
  referer      TEXT NULL,
  referer_host VARCHAR(255) NULL,
  created_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  KEY idx_stat_pages_kb_id_node_id (kb_id, node_id),
  -- covers the hot-page / scene aggregations without reading the rows
  KEY idx_stat_pages_kb_scene_node (kb_id, scene, node_id),
  KEY idx_stat_pages_created_at (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS stat_page_hours (
  id                        BIGINT NOT NULL AUTO_INCREMENT,
  kb_id                     VARBINARY(191) NOT NULL,
  hour                      DATETIME(6) NOT NULL,
  ip_count                  BIGINT NOT NULL DEFAULT 0,
  session_count             BIGINT NOT NULL DEFAULT 0,
  page_visit_count          BIGINT NOT NULL DEFAULT 0,
  conversation_count        BIGINT NOT NULL DEFAULT 0,
  geo_count                 JSON NULL,
  conversation_distribution JSON NULL,
  hot_referer_host          JSON NULL,
  hot_page                  JSON NULL,
  hot_os                    JSON NULL,
  hot_browser               JSON NULL,
  created_at                DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  UNIQUE KEY stat_page_hours_kb_id_hour_key (kb_id, hour),
  KEY idx_stat_page_hours_hour (hour)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- The Go data migrations in migration/fns only rewrite data written by
-- older PostgreSQL releases. A MySQL database always starts empty, so they
-- are marked as done instead of being run.
INSERT IGNORE INTO migrations (name) VALUES
  ('0001_migrate_node_version'),
  ('0002_create_bot_auth'),
  ('0003_fix_group_ids'),
  ('0004_update_node_status_unreleased'),
  ('0005_create_first_navs');

-- Seed row from PostgreSQL migration 000032 (a new database has no
-- knowledge base, so the mode is 'auto').
INSERT IGNORE INTO system_settings (`key`, value, description) VALUES
  ('model_setting_mode',
   JSON_OBJECT('mode', 'auto', 'auto_mode_api_key', '', 'chat_model', '', 'is_manual_embedding_updated', CAST('false' AS JSON)),
   'Model setting mode configuration');
