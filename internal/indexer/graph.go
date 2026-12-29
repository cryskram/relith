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
	if _, err := tx.ExecContext(ctx, referenceEdgesOfRepo, repoID); err != nil {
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
	for _, query := range []string{referenceEdgesFromFile, referenceEdgesToFile} {
		if _, err := tx.ExecContext(ctx, query, repoID, docID); err != nil {
			return fmt.Errorf("store reference edges: %w", err)
		}
	}
	return tx.Commit()
}

// referenceEdges builds the statement that links files calling a name to the
// files defining it. defs yields the symbols s in documents d to consider, calls
// joins refs r with defs. CROSS JOIN pins the join order: left to itself, SQLite
// may try every name against every file.
//
// Names defined in more than 20 files (init, String, ...) say nothing about
// structure and would dominate the graph; each file keeps its 25 strongest
// links so that large repositories stay bounded.
func referenceEdges(defs, calls string) string {
	return `
WITH defs AS MATERIALIZED (
  SELECT s.name, s.doc_id FROM ` + defs + ` WHERE d.repo_id = ?1 GROUP BY s.name, s.doc_id
),
common AS MATERIALIZED (
  SELECT name FROM defs GROUP BY name HAVING COUNT(*) > 20
),
links AS (
  SELECT r.doc_id AS source, defs.doc_id AS target, COUNT(*) AS weight FROM ` + calls + `
    AND r.doc_id != defs.doc_id AND r.name NOT IN (SELECT name FROM common)
  GROUP BY r.doc_id, defs.doc_id
)
INSERT OR IGNORE INTO graph_edges (repo_id, source_doc_id, target_doc_id, kind, weight)
SELECT ?1, source, target, 'references', weight FROM (
  SELECT *, ROW_NUMBER() OVER (PARTITION BY source ORDER BY weight DESC, target) AS position FROM links
)
WHERE position <= 25`
}

var (
	referenceEdgesOfRepo = referenceEdges(
		`documents d CROSS JOIN symbols s ON s.doc_id = d.id`,
		`documents src CROSS JOIN refs r ON r.doc_id = src.id CROSS JOIN defs ON defs.name = r.name WHERE src.repo_id = ?1`)
	referenceEdgesFromFile = referenceEdges(
		`(SELECT DISTINCT name FROM refs WHERE doc_id = ?2) n CROSS JOIN symbols s ON s.name = n.name CROSS JOIN documents d ON d.id = s.doc_id`,
		`refs r CROSS JOIN defs ON defs.name = r.name WHERE r.doc_id = ?2`)
	referenceEdgesToFile = referenceEdges(
		`(SELECT DISTINCT name FROM symbols WHERE doc_id = ?2) n CROSS JOIN symbols s ON s.name = n.name CROSS JOIN documents d ON d.id = s.doc_id`,
		`defs CROSS JOIN refs r ON r.name = defs.name CROSS JOIN documents src ON src.id = r.doc_id WHERE defs.doc_id = ?2 AND src.repo_id = ?1`)
)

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
