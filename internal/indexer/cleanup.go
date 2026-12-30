package indexer

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

func DeleteDocuments(ctx context.Context, db *sql.DB, repoID int64, docIDs []int64) error {
	if len(docIDs) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := deleteDocuments(ctx, tx, repoID, docIDs); err != nil {
		return err
	}
	return tx.Commit()
}

func deleteDocuments(ctx context.Context, tx *sql.Tx, repoID int64, docIDs []int64) error {
	if err := deleteRows(ctx, tx, docIDs,
		"graph_edges WHERE source_doc_id",
		"graph_edges WHERE target_doc_id",
		"chunks WHERE doc_id",
		"symbols WHERE doc_id",
		"refs WHERE doc_id",
		"connections WHERE doc_id",
	); err != nil {
		return err
	}
	return deleteRows(ctx, tx, docIDs, fmt.Sprintf("documents WHERE repo_id = %d AND id", repoID))
}

// deleteRows deletes from each target, a table and a condition up to the name of
// the column, the rows whose column is one of ids.
func deleteRows(ctx context.Context, tx *sql.Tx, ids []int64, targets ...string) error {
	for _, target := range targets {
		for part := range slices.Chunk(ids, maxSQLiteParams) {
			args := make([]any, len(part))
			for i, id := range part {
				args[i] = id
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+target+" IN (?"+strings.Repeat(", ?", len(part)-1)+")", args...); err != nil {
				return fmt.Errorf("delete from %s: %w", target, err)
			}
		}
	}
	return nil
}

func DeleteRepoWithData(ctx context.Context, db *sql.DB, repoID int64) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	const ofRepo = " WHERE doc_id IN (SELECT id FROM documents WHERE repo_id = ?)"
	for _, target := range []string{
		"graph_edges WHERE repo_id = ?",
		"chunks" + ofRepo,
		"symbols" + ofRepo,
		"refs" + ofRepo,
		"connections" + ofRepo,
		"context_entries WHERE repo_id = ?",
		"documents WHERE repo_id = ?",
		"repositories WHERE id = ?",
	} {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+target, repoID); err != nil {
			return fmt.Errorf("delete from %s: %w", target, err)
		}
	}
	return tx.Commit()
}
