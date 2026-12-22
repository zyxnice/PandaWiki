-- Built-in retrieval (RAG_PROVIDER=builtin): chunks, vectors and document
-- state. Only new tables; nothing here touches the business tables.
--
-- Writes are always small and rate limited (RAG_WRITE_ROWS_PER_SEC /
-- RAG_WRITE_BYTES_PER_SEC): chunks are inserted 50 rows per statement under a
-- new generation and the document switches to it with one single-row
-- UPDATE; deletes select a batch of primary keys and delete by key (no
-- DELETE ... LIMIT, safe with any binlog_format). There is no FULLTEXT
-- index: keyword recall runs in the api process (store/rag/builtin/terms.go).
-- Documents are keyed by (dataset_id, id): the same document id is indexed
-- again into a new dataset when the embedding model changes.

CREATE TABLE IF NOT EXISTS rag_datasets (
  id          VARCHAR(64) NOT NULL,
  -- vector space the dataset was built with: provider|model|base_url|api_version
  embed_model TEXT NULL,
  embed_dim   INT NOT NULL DEFAULT 0,
  created_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS rag_documents (
  id          VARCHAR(64) NOT NULL,
  dataset_id  VARCHAR(64) NOT NULL,
  title       TEXT NULL,
  -- 1: visible to everyone; 0: only to group_ids (empty: to nobody)
  acl_open    TINYINT(1) NOT NULL DEFAULT 1,
  group_ids   MEDIUMTEXT NULL,
  tags        TEXT NULL,
  status      VARCHAR(16) NOT NULL DEFAULT 'PENDING',
  message     TEXT NULL,
  -- live chunk generation (rag_chunks.gen)
  gen         BIGINT NOT NULL DEFAULT 0,
  chunk_count INT NOT NULL DEFAULT 0,
  created_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (dataset_id, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS rag_chunks (
  id          BIGINT NOT NULL AUTO_INCREMENT,
  dataset_id  VARCHAR(64) NOT NULL,
  doc_id      VARCHAR(64) NOT NULL,
  gen         BIGINT NOT NULL,
  seq         INT NOT NULL,
  path        TEXT NULL,
  content     MEDIUMTEXT NOT NULL,
  -- int8 copy of the unit vector and its scale: what the index loads (the
  -- float32 vector is not kept: nothing reads it, and a new embedding model
  -- needs new vectors anyway)
  embedding_q BLOB NOT NULL,
  q_scale     FLOAT NOT NULL,
  -- Bloom filter of the chunk's terms for in-process keyword recall
  terms       BLOB NOT NULL,
  term_count  INT NOT NULL,
  term_format SMALLINT NOT NULL,
  created_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  -- (dataset_id, id) pages a dataset in id order; doc_id, gen, created_at
  -- make it covering for the stale-chunk sweep, which then never reads the
  -- wide rows (content, vectors).
  KEY idx_rag_chunks_dataset (dataset_id, id, doc_id, gen, created_at),
  KEY idx_rag_chunks_doc (dataset_id, doc_id, gen)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- Change log: api and consumer are separate processes; each one's
-- in-memory index replays the other's writes from here. Pruned after 3 days.
CREATE TABLE IF NOT EXISTS rag_changes (
  id          BIGINT NOT NULL AUTO_INCREMENT,
  dataset_id  VARCHAR(64) NOT NULL,
  -- empty: the whole dataset changed (deleted)
  doc_id      VARCHAR(64) NOT NULL DEFAULT '',
  created_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  KEY idx_rag_changes_created (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- Models the retrieval engine uses (embedding, rerank, chat for query
-- rewriting), pushed by ModelUsecase like it pushes them to raglite.
CREATE TABLE IF NOT EXISTS rag_models (
  id          VARCHAR(64) NOT NULL,
  type        VARCHAR(32) NOT NULL,
  provider    VARCHAR(64) NOT NULL DEFAULT '',
  model       VARCHAR(191) NOT NULL DEFAULT '',
  base_url    TEXT NULL,
  api_key     TEXT NULL,
  api_header  TEXT NULL,
  api_version VARCHAR(64) NOT NULL DEFAULT '',
  parameters  TEXT NULL,
  is_active   TINYINT(1) NOT NULL DEFAULT 1,
  is_default  TINYINT(1) NOT NULL DEFAULT 0,
  created_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (id),
  KEY idx_rag_models_type (type)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
