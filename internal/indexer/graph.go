package indexer

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/cryskram/relith/internal/db"
)

type GraphEdge struct {
	SourceDocID int64
	TargetDocID int64
	Kind        string
	Weight      int
}

// BuildGraphForRepo replaces all graph edges of a repository.
func (idx *Indexer) BuildGraphForRepo(ctx context.Context, repoID int64, repoPath string) error {
	docs, err := idx.queries().ListDocuments(ctx, repoID)
	if err != nil {
		return fmt.Errorf("list documents: %w", err)
	}
	resolver := newImportResolver(repoPath, documentsByPath(docs))
	var imports []GraphEdge
	for _, doc := range docs {
		edges, err := resolver.importEdges(doc)
		if err != nil {
			idx.logger.Warn("extract imports", "err", err, "path", doc.Path)
			continue
		}
		imports = append(imports, edges...)
	}

	tx, err := idx.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM graph_edges WHERE repo_id = ?`, repoID); err != nil {
		return fmt.Errorf("clear graph edges: %w", err)
	}
	if err := insertImportEdges(ctx, tx, repoID, imports); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(insertReferenceEdges, "", ""), repoID); err != nil {
		return fmt.Errorf("store reference edges: %w", err)
	}
	return tx.Commit()
}

// updateGraphForFile refreshes the edges of one changed file. Imports pointing
// at it belong to other files and stay as they are.
func (idx *Indexer) updateGraphForFile(ctx context.Context, repoID int64, repoPath, relPath string, docID int64) error {
	docs, err := idx.queries().ListDocuments(ctx, repoID)
	if err != nil {
		return fmt.Errorf("list documents: %w", err)
	}
	byPath := documentsByPath(docs)
	imports, err := newImportResolver(repoPath, byPath).importEdges(byPath[relPath])
	if err != nil {
		return err
	}

	tx, err := idx.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM graph_edges WHERE source_doc_id = ?1 OR (target_doc_id = ?1 AND kind = 'references')`, docID); err != nil {
		return fmt.Errorf("clear graph edges: %w", err)
	}
	if err := insertImportEdges(ctx, tx, repoID, imports); err != nil {
		return err
	}
	const (
		namesInFile = `AND s2.name IN (SELECT name FROM refs WHERE doc_id = ?2 UNION SELECT name FROM symbols WHERE doc_id = ?2)`
		edgeOfFile  = `AND (r.doc_id = ?2 OR s.doc_id = ?2)`
	)
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(insertReferenceEdges, namesInFile, edgeOfFile), repoID, docID); err != nil {
		return fmt.Errorf("store reference edges: %w", err)
	}
	return tx.Commit()
}

// insertReferenceEdges links files that call a name to the files defining it.
// Names defined in more than 20 files (init, String, ...) say nothing about
// structure and would dominate the graph; each file keeps its 25 strongest
// links so that large repositories stay bounded.
const insertReferenceEdges = `
INSERT OR IGNORE INTO graph_edges (repo_id, source_doc_id, target_doc_id, kind, weight)
SELECT ?1, source, target, 'references', weight FROM (
  SELECT r.doc_id AS source, s.doc_id AS target, COUNT(*) AS weight,
    ROW_NUMBER() OVER (PARTITION BY r.doc_id ORDER BY COUNT(*) DESC, s.doc_id) AS position
  FROM refs r
  JOIN symbols s ON s.name = r.name
  JOIN documents src ON src.id = r.doc_id
  JOIN documents dst ON dst.id = s.doc_id
  WHERE src.repo_id = ?1 AND dst.repo_id = ?1 AND src.id != dst.id
    AND r.name IN (
      SELECT s2.name FROM symbols s2
      JOIN documents d2 ON d2.id = s2.doc_id
      WHERE d2.repo_id = ?1 %s
      GROUP BY s2.name
      HAVING COUNT(DISTINCT s2.doc_id) <= 20
    ) %s
  GROUP BY r.doc_id, s.doc_id
)
WHERE position <= 25`

func insertImportEdges(ctx context.Context, tx *sql.Tx, repoID int64, edges []GraphEdge) error {
	err := batchExec(ctx, tx, "INSERT OR IGNORE INTO graph_edges (repo_id, source_doc_id, target_doc_id, kind, weight) VALUES ", 5, len(edges),
		func(i int) []any {
			e := edges[i]
			return []any{repoID, e.SourceDocID, e.TargetDocID, e.Kind, e.Weight}
		})
	if err != nil {
		return fmt.Errorf("store import edges: %w", err)
	}
	return nil
}

func documentsByPath(docs []db.Document) map[string]db.Document {
	byPath := make(map[string]db.Document, len(docs))
	for _, d := range docs {
		byPath[d.Path] = d
	}
	return byPath
}
