-- Documents each new share-side answer was built from (node_id '' marks an
-- answer built from no document). Answers written before this table existed
-- have no rows and are treated as of unknown origin.
CREATE TABLE IF NOT EXISTS conversation_message_sources (
    message_id text        NOT NULL,
    node_id    text        NOT NULL DEFAULT '',
    kb_id      text        NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (message_id, node_id)
);

CREATE INDEX IF NOT EXISTS idx_conversation_message_sources_node_id ON conversation_message_sources (node_id);
