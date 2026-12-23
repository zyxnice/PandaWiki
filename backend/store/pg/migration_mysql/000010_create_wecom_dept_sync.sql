-- Synchronization of the WeCom departments into the visitor user groups.
-- wecom_dept_syncs: one row per knowledge base that ever switched it on (no
-- row: off), with the outcome of the last round. wecom_dept_groups: the
-- user group (auth_groups) of each department, and since when a department
-- is gone (disabled_at). The groups and their members stay in auth_groups,
-- which is all an image older than this migration reads: it lists the synced
-- groups read-only and no longer updates them. New tables only (versions 7
-- to 9 are left to other features); rollback script:
-- store/pg/migration_mysql_down/000010_create_wecom_dept_sync.sql
CREATE TABLE IF NOT EXISTS wecom_dept_syncs (
  kb_id           VARBINARY(191) NOT NULL,
  enabled         TINYINT(1) NOT NULL DEFAULT 0,
  run_id          VARBINARY(64) NOT NULL DEFAULT '',
  status          VARCHAR(32) NOT NULL DEFAULT '',
  reason          VARCHAR(64) NOT NULL DEFAULT '',
  trigger_type    VARCHAR(32) NOT NULL DEFAULT '',
  started_at      DATETIME(6) NULL,
  finished_at     DATETIME(6) NULL,
  last_success_at DATETIME(6) NULL,
  departments     INT NOT NULL DEFAULT 0,
  members         INT NOT NULL DEFAULT 0,
  result          JSON NULL,
  pending         JSON NULL,
  updated_by      VARBINARY(191) NOT NULL DEFAULT '',
  created_at      DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at      DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (kb_id),
  KEY idx_wecom_dept_syncs_enabled (enabled)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS wecom_dept_groups (
  kb_id         VARBINARY(191) NOT NULL,
  department_id BIGINT NOT NULL,
  auth_group_id INT NOT NULL,
  disabled_at   DATETIME(6) NULL,
  created_at    DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (kb_id, department_id),
  UNIQUE KEY uniq_wecom_dept_groups_auth_group_id (auth_group_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
