-- Rollback of migration_mysql/000005_create_mcp_audit_logs.sql.
-- Run by hand (it is not embedded in the binary). Images older than that
-- migration do not use the table, so dropping it is enough (the MCP audit
-- log is lost); deleting the version row lets a newer image create it again.
DROP TABLE IF EXISTS mcp_audit_logs;
DELETE FROM pw_schema_migrations WHERE version = 5;
