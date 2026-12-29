-- External share links (docs/adr/ADR-0002-external-share-links.md).
-- share_links: one folder or document of one knowledge base. Only the SHA-256
-- of the link token (hex), its first characters and an AES-GCM copy are kept;
-- the password as a bcrypt hash and an AES-GCM copy ('' for anonymous links).
-- expires_at NULL = permanent. include_partial: full control chose to show
-- content open only to some members ("部分开放") through this link; "完全禁止"
-- is never shown. creator_name: the creator's account at creation, shown
-- once it is deleted. session_version is raised to end every open
-- session. share_link_settings: whether a knowledge base allows them (no row
-- = off). share_link_visits: documents opened and wrong passwords, kept 90
-- days. share_link_audits: who created, changed, disabled or deleted a link;
-- kept when the link is deleted. New tables only.
CREATE TABLE IF NOT EXISTS share_links (
    id                text        PRIMARY KEY,
    kb_id             text        NOT NULL,
    node_id           text        NOT NULL,
    node_name         text        NOT NULL DEFAULT '',
    node_type         smallint    NOT NULL DEFAULT 0,
    token_hash        text        NOT NULL,
    token_prefix      text        NOT NULL,
    token_cipher      text        NOT NULL DEFAULT '',
    password_hash     text        NOT NULL DEFAULT '',
    password_cipher   text        NOT NULL DEFAULT '',
    include_partial   boolean     NOT NULL DEFAULT false,
    expires_at        timestamptz,
    disabled_at       timestamptz,
    disabled_by       text        NOT NULL DEFAULT '',
    session_version   bigint      NOT NULL DEFAULT 1,
    creator_id        text        NOT NULL,
    creator_name      text        NOT NULL DEFAULT '',
    updated_by        text        NOT NULL DEFAULT '',
    visit_count       bigint      NOT NULL DEFAULT 0,
    password_failures bigint      NOT NULL DEFAULT 0,
    last_visited_at   timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT uniq_share_links_token_hash UNIQUE (token_hash)
);

CREATE INDEX IF NOT EXISTS idx_share_links_kb_id ON share_links (kb_id, created_at);

CREATE TABLE IF NOT EXISTS share_link_settings (
    kb_id      text        PRIMARY KEY,
    enabled    boolean     NOT NULL DEFAULT false,
    updated_by text        NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS share_link_visits (
    id         bigserial   PRIMARY KEY,
    link_id    text        NOT NULL,
    kb_id      text        NOT NULL,
    kind       text        NOT NULL,
    node_id    text        NOT NULL DEFAULT '',
    ip         text        NOT NULL DEFAULT '',
    browser    text        NOT NULL DEFAULT '',
    user_agent text        NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_share_link_visits_link_id ON share_link_visits (link_id, created_at);
CREATE INDEX IF NOT EXISTS idx_share_link_visits_created_at ON share_link_visits (created_at);

CREATE TABLE IF NOT EXISTS share_link_audits (
    id           text        PRIMARY KEY,
    kb_id        text        NOT NULL,
    link_id      text        NOT NULL,
    node_id      text        NOT NULL DEFAULT '',
    node_name    text        NOT NULL DEFAULT '',
    token_prefix text        NOT NULL DEFAULT '',
    action       text        NOT NULL,
    detail       text        NOT NULL DEFAULT '',
    actor_id     text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_share_link_audits_kb_id ON share_link_audits (kb_id, created_at);
