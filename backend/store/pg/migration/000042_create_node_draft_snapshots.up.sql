-- Copies of a document's draft (title, body, content type) taken just before
-- a write replaced it, so a broken draft can be restored. version is the
-- replaced draft's version (domain.NodeDraftVersion); editor_id / edited_at
-- describe who last wrote it; source / operator_id / created_at the write
-- that replaced it (admin, mcp or restore). content_size is the body's
-- length in bytes. Kept per node: the newest 50 and at most 64 MiB, for 30
-- days. Version 41 is left to the MCP token table.
CREATE TABLE IF NOT EXISTS node_draft_snapshots (
    id           bigserial   NOT NULL,
    kb_id        text        NOT NULL,
    node_id      text        NOT NULL,
    name         text,
    content      text,
    content_type text        NOT NULL DEFAULT '',
    content_size bigint      NOT NULL DEFAULT 0,
    version      text        NOT NULL,
    editor_id    text        NOT NULL DEFAULT '',
    edited_at    timestamptz,
    source       text        NOT NULL,
    operator_id  text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT node_draft_snapshots_pkey PRIMARY KEY (id)
);

CREATE INDEX IF NOT EXISTS idx_node_draft_snapshots_node_id_id ON node_draft_snapshots (node_id, id);
CREATE INDEX IF NOT EXISTS idx_node_draft_snapshots_kb_id ON node_draft_snapshots (kb_id);
CREATE INDEX IF NOT EXISTS idx_node_draft_snapshots_created_at ON node_draft_snapshots (created_at);
