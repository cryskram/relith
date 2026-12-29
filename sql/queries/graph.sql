-- name: GetGraphEdgesFromTable :many
SELECT
  ge.source_doc_id AS source_id,
  d.path AS source_path,
  ge.target_doc_id AS target_id,
  d2.path AS target_path,
  ge.weight
FROM graph_edges ge
JOIN documents d ON d.id = ge.source_doc_id
JOIN documents d2 ON d2.id = ge.target_doc_id
WHERE ge.repo_id = ?
  AND ge.kind = 'references'
ORDER BY ge.weight DESC
LIMIT 1000;

-- name: GetDocumentNeighbors :many
SELECT
  ge.source_doc_id AS source_id,
  src.path AS source_path,
  ge.target_doc_id AS target_id,
  dst.path AS target_path,
  ge.kind,
  ge.weight
FROM graph_edges ge
JOIN documents src ON src.id = ge.source_doc_id
JOIN documents dst ON dst.id = ge.target_doc_id
WHERE ge.source_doc_id = sqlc.arg(doc_id) OR ge.target_doc_id = sqlc.arg(doc_id)
ORDER BY ge.weight DESC, src.path, dst.path
LIMIT sqlc.arg(max_results);

-- name: GetHubFiles :many
SELECT d.path, r.name AS repo_name, COUNT(*) AS edge_count
FROM documents d
JOIN repositories r ON r.id = d.repo_id
JOIN graph_edges ge ON ge.source_doc_id = d.id OR ge.target_doc_id = d.id
WHERE CAST(sqlc.arg(repo_id) AS INTEGER) = 0 OR d.repo_id = sqlc.arg(repo_id)
GROUP BY d.id
ORDER BY edge_count DESC, r.name, d.path
LIMIT sqlc.arg(max_results);
