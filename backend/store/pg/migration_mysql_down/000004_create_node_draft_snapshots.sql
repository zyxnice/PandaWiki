-- Rollback of migration_mysql/000004_create_node_draft_snapshots.sql.
-- Run by hand (it is not embedded in the binary). Images older than that
-- migration do not use the table, so dropping it is enough (every draft
-- snapshot is lost); deleting the version row lets a newer image create it
-- again.
DROP TABLE IF EXISTS node_draft_snapshots;
DELETE FROM pw_schema_migrations WHERE version = 4;
