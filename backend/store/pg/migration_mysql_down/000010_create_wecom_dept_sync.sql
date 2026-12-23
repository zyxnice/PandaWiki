-- Rollback of migration_mysql/000010_create_wecom_dept_sync.sql.
-- Run by hand (it is not embedded in the binary). Images older than that
-- migration do not use the tables: the synced user groups stay as the last
-- round left them (auth_groups rows with a sync_id), read-only and no longer
-- updated. Deleting the version row lets a newer image create the tables
-- again (empty: the synchronization is then off everywhere; switched on
-- again, the first round takes over the existing groups by department id).
DROP TABLE IF EXISTS wecom_dept_groups;
DROP TABLE IF EXISTS wecom_dept_syncs;
DELETE FROM pw_schema_migrations WHERE version = 10;
