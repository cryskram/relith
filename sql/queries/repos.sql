-- name: ListRepos :many
SELECT * FROM repositories
ORDER BY name;

-- name: GetRepo :one
SELECT * FROM repositories
WHERE id = ?;

-- name: GetRepoByPath :one
SELECT * FROM repositories
WHERE path = ?;

-- name: CreateRepo :one
INSERT INTO repositories (path, name, remote_url)
VALUES (?, ?, ?)
RETURNING *;

-- name: SetRepoStatus :exec
UPDATE repositories
SET status = ?, updated_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: MarkRepoIndexed :exec
UPDATE repositories
SET status = 'ready',
    last_indexed_at = CURRENT_TIMESTAMP,
    file_count = (SELECT COUNT(*) FROM documents d WHERE d.repo_id = repositories.id),
    updated_at = CURRENT_TIMESTAMP
WHERE repositories.id = ?;

-- name: UpdateRepoFileCount :exec
UPDATE repositories
SET file_count = MAX(file_count + sqlc.arg(delta), 0),
    last_indexed_at = CURRENT_TIMESTAMP,
    updated_at = CURRENT_TIMESTAMP
WHERE id = sqlc.arg(id);

-- name: GetStats :one
SELECT
  (SELECT COUNT(*) FROM repositories) AS repo_count,
  (SELECT COUNT(*) FROM documents) AS doc_count,
  (SELECT COUNT(*) FROM chunks) AS chunk_count,
  (SELECT CAST(COALESCE(SUM(size), 0) AS INTEGER) FROM documents) AS total_raw_bytes,
  (SELECT CAST(COALESCE(SUM(LENGTH(content)), 0) AS INTEGER) FROM chunks) AS total_chunk_bytes,
  (SELECT COUNT(*) FROM symbols) AS symbol_count,
  (SELECT COUNT(*) FROM refs) AS ref_count;

-- name: UpdateRepoStatus :exec
UPDATE repositories
SET status = ?,
    last_indexed_at = ?,
    file_count = ?,
    updated_at = CURRENT_TIMESTAMP
WHERE id = ?;
