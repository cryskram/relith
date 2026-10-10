-- +goose Up

CREATE TABLE context_entries (
    id INTEGER PRIMARY KEY,
    repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK(kind IN ('decision', 'convention', 'gotcha', 'fact')),
    title TEXT NOT NULL,
    content TEXT NOT NULL,
    path TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL DEFAULT '',
    author TEXT NOT NULL DEFAULT 'unknown',
    status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active', 'archived')),
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_context_entries_repo_status_updated
    ON context_entries(repo_id, status, updated_at DESC);

CREATE VIRTUAL TABLE context_entries_fts USING fts5(
    title,
    content,
    path,
    tokenize='porter unicode61'
);

-- +goose StatementBegin
CREATE TRIGGER context_entries_ai AFTER INSERT ON context_entries BEGIN
    INSERT INTO context_entries_fts(rowid, title, content, path)
    VALUES (new.id, new.title, new.content, new.path);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER context_entries_ad AFTER DELETE ON context_entries BEGIN
    DELETE FROM context_entries_fts WHERE rowid = old.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER context_entries_au AFTER UPDATE OF title, content, path ON context_entries BEGIN
    DELETE FROM context_entries_fts WHERE rowid = old.id;
    INSERT INTO context_entries_fts(rowid, title, content, path)
    VALUES (new.id, new.title, new.content, new.path);
END;
-- +goose StatementEnd

-- +goose Down

DROP TRIGGER IF EXISTS context_entries_au;
DROP TRIGGER IF EXISTS context_entries_ad;
DROP TRIGGER IF EXISTS context_entries_ai;
DROP TABLE IF EXISTS context_entries_fts;
DROP INDEX IF EXISTS idx_context_entries_repo_status_updated;
DROP TABLE IF EXISTS context_entries;
