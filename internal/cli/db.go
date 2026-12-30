package cli

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/cryskram/relith/internal/config"
	"github.com/cryskram/relith/internal/db"
)

var dbCmd = &cobra.Command{
	Use:   "db",
	Short: "Database management commands",
}

var dbVacuumCmd = &cobra.Command{
	Use:   "vacuum",
	Short: "Reclaim unused database space",
	Long: `Run VACUUM to rebuild the database file and reclaim space from deleted rows and free pages.

This is useful after removing repositories or re-indexing, which can leave behind
dead space in the SQLite file. VACUUM rewrites the entire database file, so you
need free disk space equal to the current database size.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := config.Load()
		if err != nil {
			return fmt.Errorf("config: %w", err)
		}

		dbPath := filepath.Join(cfg.Core.DataDir, "relith.db")
		if _, err := os.Stat(dbPath); os.IsNotExist(err) {
			return fmt.Errorf("database not found at %s", dbPath)
		}

		fmt.Printf("Opening database: %s\n", dbPath)
		database, err := db.Open(dbPath)
		if err != nil {
			return fmt.Errorf("open db: %w", err)
		}
		defer database.Close()

		if err := optimizeSearchIndex(database); err != nil {
			return err
		}

		var pageCount, freelistCount int
		ctx := context.Background()
		_ = database.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pageCount)
		_ = database.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&freelistCount)
		pageSize := 4096
		_ = database.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize)
		freeMB := float64(freelistCount*pageSize) / (1024 * 1024)
		usedMB := float64((pageCount-freelistCount)*pageSize) / (1024 * 1024)

		if freelistCount == 0 {
			fmt.Println("Database has no free pages; nothing to reclaim.")
			return nil
		}

		fmt.Printf("Pages: %d total, %d free (%.1f MB free of %.1f MB)\n", pageCount, freelistCount, freeMB, float64(pageCount*pageSize)/(1024*1024))
		fmt.Printf("Actual data: %.1f MB\n", usedMB)
		fmt.Println("Running VACUUM...")

		if _, err := database.ExecContext(ctx, "VACUUM"); err != nil {
			return fmt.Errorf("vacuum: %w", err)
		}

		before := pageCount
		_ = database.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&freelistCount)
		_ = database.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pageCount)
		fmt.Printf("Done. Database now uses %.1f MB (%.1f MB reclaimed)\n",
			float64(pageCount*pageSize)/(1024*1024), float64((before-pageCount)*pageSize)/(1024*1024))
		return nil
	},
}

// optimizeSearchIndex merges the full-text index. Deleted text otherwise stays
// in it as tombstones.
func optimizeSearchIndex(database *sql.DB) error {
	if _, err := database.Exec(`INSERT INTO chunks_fts(chunks_fts) VALUES ('optimize')`); err != nil {
		return fmt.Errorf("optimize search index: %w", err)
	}
	return nil
}

// compactIfWorthwhile compacts when a tenth of the files changed or a twelfth
// of the database is empty; for less, the rewrite costs more than it returns.
func compactIfWorthwhile(database *sql.DB, changed int) {
	var files, pages, free int
	err := database.QueryRow(`SELECT (SELECT COUNT(*) FROM documents),
		(SELECT page_count FROM pragma_page_count), (SELECT freelist_count FROM pragma_freelist_count)`).Scan(&files, &pages, &free)
	if err == nil && changed > 0 && (changed*10 > files || free*12 > pages) {
		compact(database)
	}
}

// compact returns disk space after much of the index was replaced or removed.
// The index is usable without it, so failures are only reported.
func compact(database *sql.DB) {
	if err := optimizeSearchIndex(database); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: %v\n", err)
		return
	}
	var pages, free int
	err := database.QueryRow(`SELECT (SELECT page_count FROM pragma_page_count), (SELECT freelist_count FROM pragma_freelist_count)`).Scan(&pages, &free)
	if err != nil || free*5 < pages {
		return
	}
	fmt.Println("Compacting the database...")
	if _, err := database.Exec("VACUUM"); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: compact database: %v\n", err)
	}
}

func init() {
	rootCmd.AddCommand(dbCmd)
	dbCmd.AddCommand(dbVacuumCmd)
}
