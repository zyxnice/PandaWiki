-- Rollback of migration_mysql/000009_create_api_token_uses.sql.
-- Run by hand (it is not embedded in the binary). Images older than that
-- migration do not use the table; only the times and addresses of the last
-- use of API tokens are lost. Deleting the version row lets a newer image
-- create the table again. API tokens made by the newer image (stored as
-- "sha256....") are not accepted by an older one and need no cleanup.
DROP TABLE IF EXISTS api_token_uses;
DELETE FROM pw_schema_migrations WHERE version = 9;
