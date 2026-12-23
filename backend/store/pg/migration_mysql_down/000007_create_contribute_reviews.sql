-- Rollback of migration_mysql/000007_create_contribute_reviews.sql.
-- Run by hand (it is not embedded in the binary). Images older than that
-- migration do not use the table. The contributions themselves stay in
-- contributes; their target folder, base version and refusal reasons are
-- lost, so a newer image started again shows the ones still pending as
-- written against an unknown version (to be confirmed before they are
-- applied). Deleting the version row lets a newer image create the table
-- again.
DROP TABLE IF EXISTS contribute_reviews;
DELETE FROM pw_schema_migrations WHERE version = 7;
