-- Rollback of migration_mysql/000003_create_mcp_tokens.sql.
-- Run by hand (it is not embedded in the binary). Images older than that
-- migration do not use the table, so dropping it is enough (every MCP token
-- is lost); deleting the version row lets a newer image create it again.
DROP TABLE IF EXISTS mcp_tokens;
DELETE FROM pw_schema_migrations WHERE version = 3;
