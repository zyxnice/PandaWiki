-- Rollback of migration_mysql/000011_create_file_access.sql.
-- Run by hand (it is not embedded in the binary), only once no image of
-- that version or newer runs: older images do not use the tables and serve
-- every file to whoever has the link. Deleting the version row lets a newer
-- image create the tables again; every knowledge base is then in mode off
-- and existing content is registered again by the background task.
DROP TABLE IF EXISTS file_backfill_states;
DROP TABLE IF EXISTS file_access_settings;
DROP TABLE IF EXISTS file_refs;
DROP TABLE IF EXISTS file_owners;
DELETE FROM pw_schema_migrations WHERE version = 11;
