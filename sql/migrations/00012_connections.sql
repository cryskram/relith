-- +goose Up

-- What a file offers to other repositories, or takes from them: the paths of
-- HTTP endpoints and the names of packages.
CREATE TABLE connections (
    doc_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    line INTEGER NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('http', 'package')),
    provides INTEGER NOT NULL,
    name TEXT NOT NULL,
    method TEXT NOT NULL DEFAULT '',  -- of a provided endpoint, if known
    handler TEXT NOT NULL DEFAULT ''  -- function named where the endpoint is registered
);
CREATE INDEX idx_connections_doc ON connections(doc_id);

-- Clearing the change markers makes the next index run re-read every file.
UPDATE documents SET hash = '', mod_time = '1970-01-01 00:00:00';

-- +goose Down

DROP TABLE connections;
