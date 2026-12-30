-- +goose Up

-- The text of a call site is part of the chunk around it.
ALTER TABLE refs DROP COLUMN context;

-- Each of these is a prefix of another index on the same table, or unused.
DROP INDEX IF EXISTS idx_refs_name;
DROP INDEX IF EXISTS idx_symbols_name;
DROP INDEX IF EXISTS idx_symbols_kind;
DROP INDEX IF EXISTS idx_chunks_doc_id;
DROP INDEX IF EXISTS idx_documents_repo_id;
DROP INDEX IF EXISTS idx_documents_language;
DROP INDEX IF EXISTS idx_graph_edges_source;
DROP INDEX IF EXISTS idx_graph_edges_kind;

-- +goose Down

CREATE INDEX idx_graph_edges_kind ON graph_edges(kind);
CREATE INDEX idx_graph_edges_source ON graph_edges(source_doc_id);
CREATE INDEX idx_documents_language ON documents(language);
CREATE INDEX idx_documents_repo_id ON documents(repo_id);
CREATE INDEX idx_chunks_doc_id ON chunks(doc_id);
CREATE INDEX idx_symbols_kind ON symbols(kind);
CREATE INDEX idx_symbols_name ON symbols(name);
CREATE INDEX idx_refs_name ON refs(name);
ALTER TABLE refs ADD COLUMN context TEXT NOT NULL DEFAULT '';
