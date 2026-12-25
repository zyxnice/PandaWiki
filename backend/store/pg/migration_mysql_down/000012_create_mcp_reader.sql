-- Rollback of migration_mysql/000012_create_mcp_reader.sql.
-- Run by hand (it is not embedded in the binary). Images older than that
-- migration do not use the tables and refuse the keys, so nothing has to be
-- dropped to go back; dropping them loses every reader's key and which
-- knowledge bases had them switched on. Deleting the version row lets a newer
-- image create the tables again.
DROP TABLE IF EXISTS mcp_reader_settings;
DROP TABLE IF EXISTS mcp_reader_tokens;
DELETE FROM pw_schema_migrations WHERE version = 12;
