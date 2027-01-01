package mcp

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/cryskram/relith/internal/git"
	"github.com/cryskram/relith/internal/indexer"
)

func (s *Server) handleGetFileOutline(ctx context.Context, params map[string]any) CallToolResult {
	repo, doc, err := s.findFile(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	symbols, err := s.places(ctx, `
		SELECT `+placeColumns+`, x.kind
		FROM symbols x JOIN documents d ON d.id = x.doc_id JOIN repositories r ON r.id = d.repo_id
		WHERE x.doc_id = ? ORDER BY x.line, x.col`, doc.ID)
	if err != nil {
		return s.errorContent(fmt.Sprintf("read outline: %v", err))
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s/%s (%s, %d bytes)\n\nSymbols:\n", repo.Name, doc.Path, cmp.Or(doc.Language.String, "unknown language"), doc.Size)
	for _, p := range symbols {
		fmt.Fprintf(&sb, "%5d  %s (%s)\n", p.line, p.name, p.kind)
	}
	if len(symbols) == 0 {
		sb.WriteString("  (none)\n")
	}
	limit := intParam(params, "max_results", 20)
	for _, direction := range []struct{ title, self, other string }{
		{"Uses", "source_doc_id", "target_doc_id"},
		{"Used by", "target_doc_id", "source_doc_id"},
	} {
		links, err := s.links(ctx, doc.ID, direction.self, direction.other)
		if err != nil {
			return s.errorContent(fmt.Sprintf("read links: %v", err))
		}
		fmt.Fprintf(&sb, "\n%s %s", direction.title, plural(len(links), "file", "files"))
		if len(links) == 0 {
			sb.WriteByte('\n')
			continue
		}
		shown := links[:min(len(links), limit)]
		writeCut(&sb, len(shown), len(links))
		for _, l := range shown {
			fmt.Fprintf(&sb, "%s (%s)\n", l.path, l.reason())
		}
	}
	// Without git, or if it takes too long, the answer is useful without this.
	if together, commits, err := git.ChangedWith(ctx, repo.Path, doc.Path); err == nil {
		writeTogether(&sb, together, commits)
	}
	crossLinks, err := indexer.CrossLinks(ctx, s.db)
	if err != nil {
		return s.errorContent(err.Error())
	}
	writeRepoLinks(&sb, crossLinks, func(e indexer.End) bool { return e.DocID == doc.ID }, limit)
	return s.textContent(sb.String() + s.notes(ctx, repo.ID, "", doc.ID))
}

const (
	maxChangedWith = 8
	// A file changed together with another one fewer times than this, or in a
	// smaller share of its commits, may have done so by chance.
	minChangedWith      = 3
	minChangedWithShare = 4 // a quarter
)

func writeTogether(sb *strings.Builder, files []git.Together, commits int) {
	often := slices.DeleteFunc(files, func(f git.Together) bool {
		return f.Times < minChangedWith || f.Times*minChangedWithShare < commits
	})
	if len(often) == 0 {
		return
	}
	fmt.Fprintf(sb, "\nOften changed in the same commit (this file changed in %d)", commits)
	writeCut(sb, min(len(often), maxChangedWith), len(often))
	for _, f := range often[:min(len(often), maxChangedWith)] {
		fmt.Fprintf(sb, "%s (%d times)\n", f.Path, f.Times)
	}
}

// link connects a file to another one.
type link struct {
	path    string
	imports bool
	calls   []string // names called that the other file defines
	weight  int64
}

const maxLinkNames = 5

func (l link) reason() string {
	var reasons []string
	if l.imports {
		reasons = append(reasons, "imports")
	}
	if len(l.calls) > 0 {
		calls := "calls "
		if !l.imports {
			calls = "may call " // the two files only share a name
		}
		calls += strings.Join(l.calls[:min(len(l.calls), maxLinkNames)], ", ")
		if more := len(l.calls) - maxLinkNames; more > 0 {
			calls += fmt.Sprintf(" and %d more", more)
		}
		reasons = append(reasons, calls)
	}
	return strings.Join(reasons, ", ")
}

// links returns the files linked to a document: imports first, as links without
// one are guessed from names, then those with most calls.
// self and other name the columns for the two ends of a link.
func (s *Server) links(ctx context.Context, docID int64, self, other string) ([]link, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT d.path, MAX(ge.kind = 'imports'), SUM(ge.weight), COALESCE((
			SELECT GROUP_CONCAT(name, ' ') FROM (
				SELECT refs.name FROM refs JOIN symbols ON symbols.name = refs.name
				WHERE refs.doc_id = ge.source_doc_id AND symbols.doc_id = ge.target_doc_id
				GROUP BY refs.name ORDER BY COUNT(*) DESC, refs.name)), '')
		FROM graph_edges ge JOIN documents d ON d.id = ge.`+other+`
		WHERE ge.`+self+` = ?
		GROUP BY d.id`, docID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []link
	for rows.Next() {
		var l link
		var calls string
		if err := rows.Scan(&l.path, &l.imports, &l.weight, &calls); err != nil {
			return nil, err
		}
		l.calls = strings.Fields(calls)
		found = append(found, l)
	}
	slices.SortFunc(found, func(a, b link) int {
		return cmp.Or(cmp.Compare(boolInt(b.imports), boolInt(a.imports)), cmp.Compare(b.weight, a.weight), cmp.Compare(a.path, b.path))
	})
	return found, rows.Err()
}
