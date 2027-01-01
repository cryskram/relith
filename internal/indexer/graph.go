package indexer

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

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
	imports, err := idx.resolveImports(ctx, repoID, repoPath, nil)
	if err != nil {
		return err
	}
	return idx.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM graph_edges WHERE repo_id = ?`, repoID); err != nil {
			return fmt.Errorf("clear graph edges: %w", err)
		}
		if err := insertImportEdges(ctx, tx, repoID, imports); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, referenceEdgesOfRepo, repoID); err != nil {
			return fmt.Errorf("store reference edges: %w", err)
		}
		return nil
	})
}

// maxGraphUpdates is the number of changed files above which rebuilding the
// whole graph is cheaper than updating it file by file.
const maxGraphUpdates = 50

// steersImports reports whether the content of a file decides what other files
// import: the names of modules and packages, aliases, and index files that
// export what they import.
func steersImports(path string) bool {
	name := filepath.Base(path)
	switch {
	case name == "go.mod", name == "package.json", name == "jsconfig.json":
		return true
	case strings.HasPrefix(name, "tsconfig"):
		return filepath.Ext(name) == ".json"
	}
	return strings.HasPrefix(name, "index.")
}

// updateGraph refreshes the edges of changed files, none of which steersImports.
// If files appeared or disappeared, imports in any other file may now resolve
// differently.
//
// shortcut: a script whose first import resolves only now keeps its links by
// name until it changes, rebuild here too if that shows up in answers.
func (idx *Indexer) updateGraph(ctx context.Context, repoID int64, repoPath string, changed []int64, moved bool) error {
	if len(changed) > maxGraphUpdates {
		return idx.BuildGraphForRepo(ctx, repoID, repoPath)
	}
	only := changed
	if moved {
		only = nil
	}
	imports, err := idx.resolveImports(ctx, repoID, repoPath, only)
	if err != nil {
		return err
	}
	return idx.inTx(ctx, func(tx *sql.Tx) error {
		if moved {
			if _, err := tx.ExecContext(ctx, `DELETE FROM graph_edges WHERE repo_id = ? AND kind = 'imports'`, repoID); err != nil {
				return fmt.Errorf("clear import edges: %w", err)
			}
		}
		for _, docID := range changed {
			// Imports pointing at the file belong to other files and stay.
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM graph_edges WHERE source_doc_id = ?1 OR (target_doc_id = ?1 AND kind = 'references')`, docID); err != nil {
				return fmt.Errorf("clear graph edges: %w", err)
			}
		}
		if err := insertImportEdges(ctx, tx, repoID, imports); err != nil {
			return err
		}
		for _, docID := range changed {
			for _, query := range []string{referenceEdgesFromFile, referenceEdgesToFile} {
				if _, err := tx.ExecContext(ctx, query, repoID, docID); err != nil {
					return fmt.Errorf("store reference edges: %w", err)
				}
			}
		}
		return nil
	})
}

// resolveImports returns the import edges of the documents in only, or of the
// whole repository if only is nil.
func (idx *Indexer) resolveImports(ctx context.Context, repoID int64, repoPath string, only []int64) ([]GraphEdge, error) {
	docs, err := idx.queries().ListDocuments(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("list documents: %w", err)
	}
	byPath := make(map[string]db.Document, len(docs))
	for _, d := range docs {
		byPath[d.Path] = d
	}
	resolver := newImportResolver(repoPath, byPath)
	var edges []GraphEdge
	for _, doc := range docs {
		if only != nil && !slices.Contains(only, doc.ID) {
			continue
		}
		found, err := resolver.importEdges(doc)
		if err != nil {
			idx.logger.Warn("extract imports", "err", err, "path", doc.Path)
			continue
		}
		edges = append(edges, found...)
	}
	return edges, nil
}

func (idx *Indexer) inTx(ctx context.Context, do func(tx *sql.Tx) error) error {
	tx, err := idx.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := do(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// genericNames are compared in lower case. Calls are matched by name only, so
// errors.New would link its file to every file that defines some New.
const genericNames = `
  'append', 'assert', 'cap', 'close', 'copy', 'define', 'delete', 'describe',
  'expect', 'fprintf', 'func', 'if', 'include', 'interface', 'it', 'len',
  'make', 'map', 'new', 'panic', 'print', 'printf', 'range', 'recover',
  'require', 'return', 'select', 'sprintf', 'test', 'type', 'var'`

// possible drops links that a language rules out: a file can only call what is in
// the same language, or one that it is mixed with, and in its own package or what
// it imports. Within a Java package nothing is imported, but
// the class is named. In JavaScript and TypeScript that may be
// through an index file that exports it again, and files without imports may be
// plain scripts, which share all names. An import edge of a Go file leads to one
// file that stands for the whole package.
const possible = `(s.language IS t.language
    OR s.language IN ('JavaScript', 'TypeScript', 'Vue', 'Svelte', 'Astro') AND t.language IN ('JavaScript', 'TypeScript', 'Vue', 'Svelte', 'Astro')
    OR s.language IN ('Java', 'Kotlin', 'Scala', 'Groovy') AND t.language IN ('Java', 'Kotlin', 'Scala', 'Groovy')
    OR s.language IN ('C', 'C++') AND t.language IN ('C', 'C++'))
  AND CASE s.language
  WHEN 'Go' THEN s.dir = t.dir OR EXISTS (SELECT 1 FROM imported i JOIN files f ON f.id = i.target WHERE i.source = s.id AND f.dir = t.dir)
  WHEN 'Java' THEN EXISTS (SELECT 1 FROM imported i WHERE i.source = s.id AND i.target = t.id)
    OR (s.dir = t.dir AND EXISTS (SELECT 1 FROM chunks c WHERE c.doc_id = s.id
      AND INSTR(c.content, REPLACE(SUBSTR(t.path, LENGTH(t.dir) + 1), '.java', '')) > 0))
  WHEN 'JavaScript' THEN ` + possibleInJS + `
  WHEN 'TypeScript' THEN ` + possibleInJS + `
  ELSE TRUE END`

const possibleInJS = `NOT EXISTS (SELECT 1 FROM imported i WHERE i.source = s.id)
    OR EXISTS (SELECT 1 FROM imported i WHERE i.source = s.id AND i.target = t.id)
    OR EXISTS (SELECT 1 FROM imported i JOIN files f ON f.id = i.target JOIN imported j ON j.source = i.target
      WHERE i.source = s.id AND j.target = t.id AND f.path LIKE '%index.%')`

// referenceEdges builds the statement that links files calling a name to the
// files defining it. defs yields the symbols s in documents d to consider, calls
// joins refs r with defs. CROSS JOIN pins the join order: left to itself, SQLite
// may try every name against every file.
//
// Names defined in more than 20 files (init, String, ...) and genericNames say
// nothing about structure and would dominate the graph; each file keeps its 25
// strongest links so that large repositories stay bounded.
func referenceEdges(defs, calls string) string {
	return `
WITH defs AS MATERIALIZED (
  SELECT s.name, s.doc_id FROM ` + defs + ` WHERE d.repo_id = ?1 GROUP BY s.name, s.doc_id
),
common AS MATERIALIZED (
  SELECT name FROM defs GROUP BY name HAVING COUNT(*) > 20 OR LOWER(name) IN (` + genericNames + `)
),
links AS (
  SELECT r.doc_id AS source, defs.doc_id AS target, COUNT(*) AS weight FROM ` + calls + `
    AND r.doc_id != defs.doc_id AND r.name NOT IN (SELECT name FROM common)
  GROUP BY r.doc_id, defs.doc_id
),
files AS MATERIALIZED (
  SELECT id, language, path, RTRIM(path, REPLACE(REPLACE(path, '/', ''), '\', '')) AS dir FROM documents WHERE repo_id = ?1
),
imported AS MATERIALIZED (
  SELECT source_doc_id AS source, target_doc_id AS target FROM graph_edges WHERE repo_id = ?1 AND kind = 'imports'
)
INSERT OR IGNORE INTO graph_edges (repo_id, source_doc_id, target_doc_id, kind, weight)
SELECT ?1, source, target, 'references', weight FROM (
  SELECT *, ROW_NUMBER() OVER (PARTITION BY source ORDER BY weight DESC, target) AS position
  FROM links JOIN files s ON s.id = source JOIN files t ON t.id = target
  WHERE ` + possible + `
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
