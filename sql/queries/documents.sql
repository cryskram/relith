-- name: ListDocuments :many
SELECT * FROM documents
WHERE repo_id = ?
ORDER BY path;

-- name: GetDocument :one
SELECT * FROM documents
WHERE id = ?;

-- name: GetDocumentByPath :one
SELECT * FROM documents
WHERE repo_id = ? AND path = ?;

-- name: CreateDocument :one
INSERT INTO documents (repo_id, path, size, hash, mod_time, mime_type, language)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateDocument :exec
UPDATE documents
SET size = ?,
    hash = ?,
    mod_time = ?,
    mime_type = ?,
    language = ?,
    updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: ListDocPathsByPrefix :many
SELECT path FROM documents
WHERE repo_id = ? AND SUBSTR(path, 1, LENGTH(CAST(sqlc.arg(prefix) AS TEXT))) = sqlc.arg(prefix)
ORDER BY path;

-- name: ListDocumentsUnder :many
SELECT id FROM documents
WHERE repo_id = ?
  AND (path = sqlc.arg(path) OR SUBSTR(path, 1, LENGTH(CAST(sqlc.arg(prefix) AS TEXT))) = sqlc.arg(prefix));

-- name: ListRepoLanguages :many
SELECT repo_id, CAST(COALESCE(language, '') AS TEXT) AS name, COUNT(*) AS files, CAST(SUM(size) AS INTEGER) AS bytes
FROM documents
GROUP BY repo_id, name
ORDER BY repo_id, bytes DESC, name;

-- name: ListFiles :many
SELECT id, repo_id, path, CAST(COALESCE(language, '') AS TEXT) AS language, hash, mod_time
FROM documents
ORDER BY repo_id, path;
