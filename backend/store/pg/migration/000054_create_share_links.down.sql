-- Run by hand (docs/share-links.md): stop the api and the consumer first,
-- then also UPDATE schema_migrations SET version = 53, dirty = false;
-- otherwise a later upgrade does not create the tables again.
DROP TABLE IF EXISTS share_link_audits;
DROP TABLE IF EXISTS share_link_visits;
DROP TABLE IF EXISTS share_link_settings;
DROP TABLE IF EXISTS share_links;
