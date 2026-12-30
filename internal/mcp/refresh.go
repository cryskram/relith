package mcp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cryskram/relith/internal/contextstore"
	"github.com/cryskram/relith/internal/db"
	"github.com/cryskram/relith/internal/indexer"
)

// maxRefreshWait bounds how long an answer waits for the index. Usually nothing
// or a few files changed; after an upgrade or a first use it can be everything.
var maxRefreshWait = 10 * time.Second

// readsIndex lists the tools whose answers come from the index.
var readsIndex = map[string]bool{
	"search_code": true, "find_symbol": true, "get_file_content": true,
	"get_file_outline": true, "get_overview": true, "save_context": true,
}

// showsLinks lists the tools that answer with lines of other repositories, even
// when asked about one.
var showsLinks = map[string]bool{"find_symbol": true, "get_file_outline": true, "get_overview": true}

// refresh updates the index of the repositories an answer draws on and
// returns a warning for the answer if some of it may be out of date.
func (s *Server) refresh(ctx context.Context, tool string, params map[string]any) string {
	if !readsIndex[tool] {
		return ""
	}
	repos, err := s.queries.ListRepos(ctx)
	if err != nil {
		return "" // the tool will run into the same error
	}
	if name := strParam(params, "repo_name"); name != "" && !showsLinks[tool] {
		repo, err := s.findRepo(ctx, name)
		if err != nil {
			return ""
		}
		repos = []db.Repository{repo}
	}

	done := make(chan []indexer.Outdated, 1)
	s.refreshes.Go(func() { done <- s.refresher.Refresh(ctx, repos) })
	select {
	case outdated := <-done:
		return outdatedWarning(outdated)
	case <-time.After(maxRefreshWait):
		return "Warning: many files changed and the index is still being updated. This answer may show old code; ask again in a minute.\n\n"
	}
}

func outdatedWarning(outdated []indexer.Outdated) string {
	if len(outdated) == 0 {
		return ""
	}
	const maxNamed = 3
	var parts []string
	for _, o := range outdated[:min(len(outdated), maxNamed)] {
		parts = append(parts, fmt.Sprintf("%s (%s)", o.Repo, contextstore.OneLine(o.Reason)))
	}
	if more := len(outdated) - maxNamed; more > 0 {
		parts = append(parts, fmt.Sprintf("%d more", more))
	}
	return "Warning: the index may be out of date for " + strings.Join(parts, ", ") + ".\n\n"
}
