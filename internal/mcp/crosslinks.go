package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/cryskram/relith/internal/indexer"
)

const maxRepoLinks = 15

// linkName describes what a link is about.
func linkName(l indexer.CrossLink) string {
	if l.From.Kind == "package" {
		return "package " + l.To.Name
	}
	return strings.TrimSpace(l.To.Method + " " + l.To.Name)
}

// writeRepoLinks lists links between repositories from the side of one end: who
// uses it, and what it uses. Requests are matched by path, which the title says.
func writeRepoLinks(sb *strings.Builder, links []indexer.CrossLink, here func(indexer.End) bool, limit int) {
	for _, direction := range []struct {
		title string
		sides func(indexer.CrossLink) (this, other indexer.End)
	}{
		{"Used by other repositories", func(l indexer.CrossLink) (indexer.End, indexer.End) { return l.To, l.From }},
		{"Uses other repositories", func(l indexer.CrossLink) (indexer.End, indexer.End) { return l.From, l.To }},
	} {
		var lines []string
		seen := map[string]bool{}
		for _, l := range links {
			this, other := direction.sides(l)
			if !here(this) {
				continue
			}
			if line := fmt.Sprintf("%s (%s, line %d)", other, linkName(l), this.Line); !seen[line] {
				seen[line] = true
				lines = append(lines, line)
			}
		}
		if len(lines) == 0 {
			continue
		}
		sb.WriteString("\n" + direction.title + " (requests are matched by path)")
		writeCut(sb, min(len(lines), limit), len(lines))
		sb.WriteString(strings.Join(lines[:min(len(lines), limit)], "\n") + "\n")
	}
}

// writeConnectedRepos sums up the links of one repository by the other one.
func (s *Server) writeConnectedRepos(ctx context.Context, sb *strings.Builder, repoID int64) error {
	links, err := indexer.CrossLinks(ctx, s.db)
	if err != nil {
		return err
	}
	usedBy, uses := map[string]int{}, map[string]int{}
	seen := map[string]bool{}
	for _, l := range links {
		var counts map[string]int
		var other string
		switch repoID {
		case l.To.RepoID:
			counts, other = usedBy, l.From.Repo
		case l.From.RepoID:
			counts, other = uses, l.To.Repo
		default:
			continue
		}
		if key := fmt.Sprint(repoID == l.To.RepoID, other, linkName(l)); !seen[key] {
			seen[key] = true
			counts[other]++
		}
	}
	writeCounts(sb, "Used by repositories (endpoints and packages; get_file_outline names them)", usedBy)
	writeCounts(sb, "Uses repositories (endpoints and packages)", uses)
	return nil
}

// symbolEnds tells which ends of links between repositories belong to a
// definition: requests in its body, and endpoints that it handles.
func (s *Server) symbolEnds(ctx context.Context, name string, defs, body []place) (func(indexer.End) bool, error) {
	inBody := map[[2]int64]bool{}
	for _, p := range body {
		inBody[[2]int64{p.docID, p.line}] = true
	}
	handled, err := s.handledBy(ctx, name, defs)
	return func(e indexer.End) bool { return inBody[[2]int64{e.DocID, e.Line}] || handled(e) }, err
}

// handledBy tells which endpoints are handled by the definitions of a name.
func (s *Server) handledBy(ctx context.Context, name string, defs []place) (func(indexer.End) bool, error) {
	handled := map[[2]int64]bool{} // endpoints declared right above, by an annotation
	repos := map[string]bool{}
	for _, def := range defs {
		repos[def.repo] = true
		rows, err := s.db.QueryContext(ctx, `
			SELECT c.line FROM connections c
			WHERE c.doc_id = ?1 AND c.line <= ?2 AND c.handler = '' AND NOT EXISTS (
				SELECT 1 FROM symbols x WHERE x.doc_id = ?1 AND x.line >= c.line AND x.line < ?2)`, def.docID, def.line)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var line int64
			if err := rows.Scan(&line); err != nil {
				return nil, errors.Join(err, rows.Close())
			}
			handled[[2]int64{def.docID, line}] = true
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	return func(e indexer.End) bool {
		return handled[[2]int64{e.DocID, e.Line}] || (e.Handler == name && repos[e.Repo])
	}, nil
}
