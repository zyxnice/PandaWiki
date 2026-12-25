-- What reviewing a contribution (contributes: a document or a change a
-- reader submitted) needs besides the contribution itself: the target
-- folder, the published version it was written against, the reason of a
-- refusal, and a numbered slot while it is pending. The unique key on the
-- slot caps the pending contributions of one submitter per document even
-- when several are sent at once; a handled contribution has no slot (NULL).
-- submitter is "auth:<id>" or an address key, only used to count.
-- New table only: an image older than this migration does not use it;
-- rollback script: store/pg/migration_mysql_down/000007_create_contribute_reviews.sql
CREATE TABLE IF NOT EXISTS contribute_reviews (
  contribute_id   VARBINARY(191) NOT NULL,
  kb_id           VARBINARY(191) NOT NULL,
  submitter       VARBINARY(191) NOT NULL,
  node_id         VARBINARY(191) NOT NULL DEFAULT '',
  pending_slot    INT NULL,
  parent_id       VARBINARY(191) NOT NULL DEFAULT '',
  base_release_id VARBINARY(191) NOT NULL DEFAULT '',
  base_version    VARBINARY(64) NOT NULL DEFAULT '',
  audit_reason    VARCHAR(2000) NOT NULL DEFAULT '',
  created_at      DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (contribute_id),
  UNIQUE KEY uk_contribute_reviews_pending (kb_id, submitter, node_id, pending_slot)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
