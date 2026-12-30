package indexer

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// End is one side of a link between repositories.
type End struct {
	RepoID, DocID int64
	Repo, Path    string
	Line          int64
	Connection
}

func (e End) String() string { return fmt.Sprintf("[%s] %s:%d", e.Repo, e.Path, e.Line) }

// CrossLink connects a place in one repository with what it uses in another.
type CrossLink struct {
	From, To End
}

// maxProviders is the number of repositories above which something provided by
// all of them, such as /api/health, does not link them.
const maxProviders = 3

// CrossLinks matches what repositories provide with what others use. Endpoints
// are matched by their path only: hosts and prefixes are often configured
// elsewhere, so one path may be the end of the other.
func CrossLinks(ctx context.Context, database *sql.DB) ([]CrossLink, error) {
	rows, err := database.QueryContext(ctx, `
		SELECT r.id, d.id, r.name, d.path, c.line, c.kind, c.provides, c.name, c.method, c.handler
		FROM connections c JOIN documents d ON d.id = c.doc_id JOIN repositories r ON r.id = d.repo_id
		ORDER BY r.name, d.path, c.line`)
	if err != nil {
		return nil, fmt.Errorf("read connections: %w", err)
	}
	defer rows.Close()
	provided := map[string][]End{} // by lookup key
	providers := map[string]map[int64]bool{}
	var used []End
	for rows.Next() {
		var e End
		if err := rows.Scan(&e.RepoID, &e.DocID, &e.Repo, &e.Path, &e.Line, &e.Kind, &e.Provides, &e.Name, &e.Method, &e.Handler); err != nil {
			return nil, fmt.Errorf("read connections: %w", err)
		}
		if !e.Provides {
			used = append(used, e)
			continue
		}
		key := lookupKey(e.Connection)
		if key == "" {
			continue
		}
		provided[key] = append(provided[key], e)
		if providers[e.Name] == nil {
			providers[e.Name] = map[int64]bool{}
		}
		providers[e.Name][e.RepoID] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read connections: %w", err)
	}

	var links []CrossLink
	for _, from := range used {
		key := lookupKey(from.Connection)
		if key == "" {
			continue
		}
		best := 0 // segments the closest endpoints share with the path
		var found []CrossLink
		for _, to := range provided[key] {
			if to.RepoID == from.RepoID || len(providers[to.Name]) > maxProviders {
				continue
			}
			shared := 1
			if from.Kind == "http" {
				shared = sharedPath(from.Name, to.Name)
			}
			if shared == 0 || shared < best {
				continue
			}
			if shared > best {
				best, found = shared, nil
			}
			found = append(found, CrossLink{From: from, To: to})
		}
		// Tests and configuration name the endpoints of their own repository, which
		// may look like one of another.
		if len(found) > 0 && (from.Kind != "http" || !providesPath(provided[key], from, best)) {
			links = append(links, found...)
		}
	}
	return links, nil
}

func providesPath(ends []End, from End, best int) bool {
	return slices.ContainsFunc(ends, func(e End) bool {
		return e.RepoID == from.RepoID && sharedPath(from.Name, e.Name) >= best
	})
}

// lookupKey groups the connections that can match: packages by name, paths by
// their last fixed segment and what follows it.
func lookupKey(c Connection) string {
	if c.Kind != "http" {
		return c.Name
	}
	segments := strings.Split(c.Name, "/")[1:]
	for i := len(segments) - 1; i >= 0; i-- {
		if segments[i] != "{}" {
			return fmt.Sprintf("%s %d", segments[i], len(segments)-i)
		}
	}
	return ""
}

// sharedPath returns how many segments two paths share if one is the end of the
// other and at least two of these are fixed, or else 0.
func sharedPath(a, b string) int {
	as, bs := strings.Split(a, "/")[1:], strings.Split(b, "/")[1:]
	n, fixed := min(len(as), len(bs)), 0
	for i := range n {
		x, y := as[len(as)-1-i], bs[len(bs)-1-i]
		switch {
		case x == "{}" || y == "{}":
		case x != y:
			return 0
		default:
			fixed++
		}
	}
	if fixed < 2 {
		return 0
	}
	return n
}

// SortLinks puts links of one kind and name next to each other.
func SortLinks(links []CrossLink) {
	slices.SortStableFunc(links, func(a, b CrossLink) int {
		return cmp.Or(cmp.Compare(a.From.Repo, b.From.Repo), cmp.Compare(a.To.Repo, b.To.Repo), cmp.Compare(a.From.Name, b.From.Name))
	})
}
