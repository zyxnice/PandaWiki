-- Rollback of migration_mysql/000006_create_node_acl_inherits.sql.
-- Run by hand (it is not embedded in the binary). Images older than that
-- migration do not use the table: every document keeps the permissions
-- last written into nodes.permissions and node_auth_groups, and no longer
-- follows its folder. Deleting the version row lets a newer image create
-- the table again (empty: every document then counts as having its own
-- permissions).
DROP TABLE IF EXISTS node_acl_inherits;
DELETE FROM pw_schema_migrations WHERE version = 6;
