-- Whether a document or folder takes its parent folder's permissions
-- (inherit = true; at the top level: open) or keeps its own (false). No row
-- means its own, so documents written before this table keep their
-- permissions. The inherited result is written into nodes.permissions and
-- node_auth_groups, which every reader uses. Version 43 is left to the MCP
-- service.
CREATE TABLE IF NOT EXISTS node_acl_inherits (
    node_id    text        NOT NULL,
    kb_id      text        NOT NULL,
    inherit    boolean     NOT NULL DEFAULT false,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT node_acl_inherits_pkey PRIMARY KEY (node_id)
);

CREATE INDEX IF NOT EXISTS idx_node_acl_inherits_kb_id ON node_acl_inherits (kb_id);
