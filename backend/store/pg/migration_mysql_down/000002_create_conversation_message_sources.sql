-- Rollback of migration_mysql/000002_create_conversation_message_sources.sql.
-- Run by hand (it is not embedded in the binary). Images older than that
-- migration do not use the table, so dropping it is enough; deleting the
-- version row lets a newer image create it again.
DROP TABLE IF EXISTS conversation_message_sources;
DELETE FROM pw_schema_migrations WHERE version = 2;
