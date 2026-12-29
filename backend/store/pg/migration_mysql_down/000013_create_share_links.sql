-- Rollback of migration_mysql/000013_create_share_links.sql.
-- Run by hand (it is not embedded in the binary). Images older than that
-- migration do not use the tables (share links do not open with them), so
-- nothing has to be dropped to go back; dropping them loses every share link,
-- its visits and the record of who changed what. Deleting the version row
-- lets a newer image create the tables again.
DROP TABLE IF EXISTS share_link_audits;
DROP TABLE IF EXISTS share_link_visits;
DROP TABLE IF EXISTS share_link_settings;
DROP TABLE IF EXISTS share_links;
DELETE FROM pw_schema_migrations WHERE version = 13;
