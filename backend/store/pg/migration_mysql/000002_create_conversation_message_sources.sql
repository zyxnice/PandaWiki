-- Documents each new share-side answer was built from (retrieved for it, or
-- inherited from earlier answers given to the model). An answer is shown
-- again (conversation history, follow-up questions) only while the reader may
-- still use every one of them, and may still open those whose title and link
-- were given to the model (title_shown = 1). node_id '' marks an answer built
-- from no document. Answers without rows (written before this table existed,
-- or built on such answers) are treated as of unknown origin. New table only;
-- rollback script:
-- store/pg/migration_mysql_down/000002_create_conversation_message_sources.sql
CREATE TABLE IF NOT EXISTS conversation_message_sources (
  message_id  VARBINARY(191) NOT NULL,
  node_id     VARBINARY(191) NOT NULL DEFAULT '',
  kb_id       VARBINARY(191) NOT NULL,
  title_shown TINYINT(1) NOT NULL DEFAULT 0,
  created_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (message_id, node_id),
  KEY idx_conversation_message_sources_node_id (node_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
