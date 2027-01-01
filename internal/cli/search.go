package cli

import (
	"cmp"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/cryskram/relith/internal/db"
	"github.com/cryskram/relith/internal/indexer"
	"github.com/cryskram/relith/internal/search"
)

var searchCmd = &cobra.Command{
	Use:   "search <query>",
	Short: "Search indexed code",
	Long: `Search across all indexed repositories using SQLite FTS5 full-text search.

Simple term:  relith search "auth middleware"
Phrase:       relith search "\"jwt token\""
Prefix:       relith search "auth*"
Advanced:     relith search "auth AND (middleware OR interceptor)"`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		app, err := openDB()
		if err != nil {
			return err
		}
		defer app.close()

		limit, _ := cmd.Flags().GetInt("limit")

		repos, err := db.New(app.db).ListRepos(cmd.Context())
		if err != nil {
			return fmt.Errorf("list repositories: %w", err)
		}
		idx := indexer.New(app.db, app.logger, app.cfg.Indexer)
		for _, o := range indexer.NewRefresher(idx).Refresh(cmd.Context(), repos) {
			fmt.Fprintf(os.Stderr, "Warning: the index of %s may be out of date: %s\n", o.Repo, o.Reason)
		}

		searcher := search.New(app.db, app.logger, app.cfg.Search)
		results, err := searcher.Search(cmd.Context(), args[0], limit)
		if err != nil {
			return fmt.Errorf("search: %w", err)
		}

		if len(results) == 0 {
			fmt.Println("No results found.")
			return nil
		}

		if corrected := results[0].SearchedFor; corrected != "" {
			fmt.Printf("Nothing found for %q as it is spelled. Searching for %q instead.\n\n", args[0], corrected)
		} else if suggested := searcher.Suggest(cmd.Context(), args[0], nil); suggested != "" {
			fmt.Printf("Did you mean %q? It is far more common.\n\n", suggested)
		}
		fmt.Printf("%d result(s) for %q:\n\n", len(results), cmp.Or(results[0].SearchedFor, args[0]))

		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		for i, r := range results {
			partial := ""
			if r.Partial {
				partial = " (only some of the words)"
			}
			fmt.Fprintf(w, "%d.\t%s:%d\t[%s]%s\n", i+1, r.Path, r.Line, r.RepoName, partial)
			fmt.Fprintf(w, "\t%s\n", truncateForDisplay(r.Content, 120))
			fmt.Fprintln(w, "\t")
		}
		w.Flush()

		return nil
	},
}

func init() {
	rootCmd.AddCommand(searchCmd)
	searchCmd.Flags().Int("limit", 0, "Max results (default: from config)")
}

func truncateForDisplay(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "..."
}
