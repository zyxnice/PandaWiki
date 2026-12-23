-- Attachment access control (off by default, per knowledge base).
-- file_owners: which knowledge bases a file under /static-file/ belongs to
-- and who uploaded it. file_refs: which drafts, published versions, site
-- settings and comments link to it. key_hash is the SHA-256 of the object
-- key; the key itself, which opens the file in mode off, is not stored.
-- file_access_settings: the mode (no row = off). file_backfill_states: one
-- row, how far the background registration of existing content has come;
-- cutoff_at is when these tables were created. The mode and the owners of a
-- knowledge base that was deleted in mode enforce stay: they keep its files,
-- which stay in object storage, closed. New tables only.
CREATE TABLE IF NOT EXISTS file_owners (
    key_hash   text        NOT NULL,
    kb_id      text        NOT NULL DEFAULT '',
    kind       text        NOT NULL,
    uploader   text        NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT file_owners_pkey PRIMARY KEY (key_hash, kb_id)
);

CREATE INDEX IF NOT EXISTS idx_file_owners_kb_id ON file_owners (kb_id);

CREATE TABLE IF NOT EXISTS file_refs (
    key_hash   text        NOT NULL,
    ref_type   text        NOT NULL,
    ref_id     text        NOT NULL,
    kb_id      text        NOT NULL,
    node_id    text        NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT file_refs_pkey PRIMARY KEY (key_hash, ref_type, ref_id)
);

CREATE INDEX IF NOT EXISTS idx_file_refs_ref ON file_refs (ref_type, ref_id);
CREATE INDEX IF NOT EXISTS idx_file_refs_kb_id_node_id ON file_refs (kb_id, node_id);

CREATE TABLE IF NOT EXISTS file_access_settings (
    kb_id      text        NOT NULL,
    mode       text        NOT NULL DEFAULT 'off',
    updated_by text        NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT file_access_settings_pkey PRIMARY KEY (kb_id)
);

CREATE TABLE IF NOT EXISTS file_backfill_states (
    id              integer     NOT NULL,
    phase           text        NOT NULL DEFAULT '',
    cursor_id       text        NOT NULL DEFAULT '',
    scanned         bigint      NOT NULL DEFAULT 0,
    cutoff_at       timestamptz NOT NULL DEFAULT now(),
    covered_at      timestamptz NULL,
    pass_started_at timestamptz NULL,
    finished_at     timestamptz NULL,
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT file_backfill_states_pkey PRIMARY KEY (id)
);

INSERT INTO file_backfill_states (id) VALUES (1) ON CONFLICT (id) DO NOTHING;
