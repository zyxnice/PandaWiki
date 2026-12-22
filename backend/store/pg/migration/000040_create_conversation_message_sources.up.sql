-- Documents each new share-side answer was built from (retrieved for it, or
-- inherited from earlier answers given to the model); title_shown: the
-- document's title and link were given to the model. node_id '' marks an
-- answer built from no document. Answers without rows are treated as of
-- unknown origin.
CREATE TABLE IF NOT EXISTS conversation_message_sources (
    message_id  text        NOT NULL,
    node_id     text        NOT NULL DEFAULT '',
    kb_id       text        NOT NULL,
    title_shown boolean     NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (message_id, node_id)
);

CREATE INDEX IF NOT EXISTS idx_conversation_message_sources_node_id ON conversation_message_sources (node_id);
