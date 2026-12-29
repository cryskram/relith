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
	for ids := range slices.Chunk(docIDs, maxSQLiteParams-1) {
		in := "(?" + strings.Repeat(", ?", len(ids)-1) + ")"
		args := make([]any, len(ids))
		for i, id := range ids {
			args[i] = id
		}
		for _, target := range []string{
			"graph_edges WHERE source_doc_id",
			"graph_edges WHERE target_doc_id",
			"chunks WHERE doc_id",
			"symbols WHERE doc_id",
			"refs WHERE doc_id",
		} {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+target+" IN "+in, args...); err != nil {
				return fmt.Errorf("delete from %s: %w", target, err)
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM documents WHERE id IN "+in+" AND repo_id = ?", append(args, repoID)...); err != nil {
			return fmt.Errorf("delete documents: %w", err)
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
