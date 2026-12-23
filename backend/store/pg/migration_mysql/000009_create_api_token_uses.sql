-- When and from where an API token was last used, for the token list of a
-- knowledge base: one row per token, written at most once a minute. No row
-- means never used (or only before this table). Rows are removed with their
-- token; one left behind by an older image is harmless. New table only
-- (versions 7 and 8 are left to other features);
-- rollback script: store/pg/migration_mysql_down/000009_create_api_token_uses.sql
CREATE TABLE IF NOT EXISTS api_token_uses (
  token_id     VARBINARY(191) NOT NULL,
  last_used_at DATETIME(6) NOT NULL,
  last_used_ip VARCHAR(64) NOT NULL DEFAULT '',
  PRIMARY KEY (token_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
