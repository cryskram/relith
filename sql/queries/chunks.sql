-- name: ListChunks :many
SELECT * FROM chunks
WHERE doc_id = ?
ORDER BY chunk_index;

-- name: CreateChunk :one
INSERT INTO chunks (doc_id, chunk_index, content)
VALUES (?, ?, ?)
RETURNING *;

-- name: DeleteChunksByDoc :exec
DELETE FROM chunks
WHERE doc_id = ?;

-- name: CountRepoChunks :one
SELECT COUNT(*) FROM chunks
WHERE doc_id IN (SELECT id FROM documents WHERE repo_id = ?);
