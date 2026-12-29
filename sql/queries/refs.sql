-- name: CreateRef :one
INSERT INTO refs (doc_id, name, line, col, context)
VALUES (?, ?, ?, ?, ?)
RETURNING *;

-- name: DeleteRefsByDoc :exec
DELETE FROM refs
WHERE doc_id = ?;

-- name: FindRefs :many
SELECT refs.*, d.path, d.repo_id, r.name AS repo_name
FROM refs
JOIN documents d ON d.id = refs.doc_id
JOIN repositories r ON r.id = d.repo_id
WHERE SUBSTR(refs.name, 1, LENGTH(CAST(sqlc.arg(prefix) AS TEXT))) = sqlc.arg(prefix) COLLATE NOCASE
  AND (CAST(sqlc.arg(repo_name) AS TEXT) = '' OR r.name = sqlc.arg(repo_name))
ORDER BY LENGTH(refs.name), refs.name, r.name, d.path, refs.line
LIMIT sqlc.arg(max_results);
