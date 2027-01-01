package mcp

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/cryskram/relith/internal/db"
	"github.com/cryskram/relith/internal/indexer"
)

const (
	maxSourceLines   = 40
	maxSources       = 3  // definitions shown with their source
	maxDefinitions   = 10 // definitions shown at all
	maxMentions      = 8
	maxSimilar       = 10
	maxMentionChunks = 10000 // pieces of code read to find mentions
)

// subtype is the kind of a mention that makes a type a subtype.
const subtype = "subtype"

// place is a line of an indexed file.
type place struct {
	docID     int64
	repo      string
	path      string
	line, col int64
	name      string
	kind      string
}

func (p place) String() string { return fmt.Sprintf("[%s] %s:%d", p.repo, p.path, p.line) }

const placeColumns = `x.doc_id, r.name, d.path, x.line, x.col, x.name`

func (s *Server) places(ctx context.Context, query string, args ...any) ([]place, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []place
	for rows.Next() {
		var p place
		if err := rows.Scan(&p.docID, &p.repo, &p.path, &p.line, &p.col, &p.name, &p.kind); err != nil {
			return nil, err
		}
		found = append(found, p)
	}
	return found, rows.Err()
}

func (s *Server) definitions(ctx context.Context, repoID int64, name, kind string) ([]place, error) {
	found, err := s.places(ctx, `
		SELECT `+placeColumns+`, x.kind
		FROM symbols x JOIN documents d ON d.id = x.doc_id JOIN repositories r ON r.id = d.repo_id
		WHERE x.name = ? AND (? = 0 OR d.repo_id = ?) AND (? = '' OR x.kind = ?)
		ORDER BY r.name, d.path, x.line`, name, repoID, repoID, kind, kind)
	testsLast(found)
	return found, err
}

// calls leaves out definitions: func Name( looks like a call as well.
func (s *Server) calls(ctx context.Context, repoID int64, name string) ([]place, error) {
	found, err := s.places(ctx, `
		SELECT `+placeColumns+`, ''
		FROM refs x JOIN documents d ON d.id = x.doc_id JOIN repositories r ON r.id = d.repo_id
		WHERE x.name = ? AND (? = 0 OR d.repo_id = ?)
			AND NOT EXISTS (SELECT 1 FROM symbols s WHERE s.doc_id = x.doc_id AND s.name = x.name AND s.line = x.line)
		ORDER BY r.name, d.path, x.line`, name, repoID, repoID)
	testsLast(found)
	return found, err
}

func testsLast(places []place) {
	slices.SortStableFunc(places, func(a, b place) int {
		return cmp.Compare(boolInt(isTestPath(a.path)), boolInt(isTestPath(b.path)))
	})
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

var (
	testDirs = regexp.MustCompile(`(^|/)(tests?|__tests__|specs?|testdata)/`)
	testFile = regexp.MustCompile(`^test_|[._-](test|spec)s?\.|[a-z0-9]Tests?\.`)
)

// isTestPath goes by the naming habits of common languages.
func isTestPath(name string) bool {
	name = filepath.ToSlash(name)
	return testDirs.MatchString(name) || testFile.MatchString(path.Base(name))
}

// similar returns the symbols that start with prefix in any letter case, the
// shortest names first.
func (s *Server) similar(ctx context.Context, repoID int64, prefix, kind string) ([]place, error) {
	return s.places(ctx, `
		SELECT `+placeColumns+`, x.kind
		FROM symbols x JOIN documents d ON d.id = x.doc_id JOIN repositories r ON r.id = d.repo_id
		WHERE SUBSTR(x.name, 1, LENGTH(?)) = ? COLLATE NOCASE AND (? = 0 OR d.repo_id = ?) AND (? = '' OR x.kind = ?)
		ORDER BY LENGTH(x.name), x.name, r.name, d.path, x.line`, prefix, prefix, repoID, repoID, kind, kind)
}

// plainName accepts names the way they are written in code: pkg.Name, A::b, f().
func plainName(name string) string {
	name = strings.TrimSpace(name)
	name, _, _ = strings.Cut(name, "(")
	return name[strings.LastIndexAny(name, ".:#>")+1:]
}

func (s *Server) handleFindSymbol(ctx context.Context, params map[string]any) CallToolResult {
	name := plainName(strParam(params, "name"))
	if name == "" {
		return s.errorContent("name is required")
	}
	repo, err := s.repoFilter(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	kind, maxCalls := strings.ToLower(strParam(params, "kind")), intParam(params, "max_results", 20)
	text, docIDs, err := s.describeSymbol(ctx, repo, name, kind, maxCalls)
	if err != nil {
		return s.errorContent(fmt.Sprintf("find symbol: %v", err))
	}
	notes := s.notes(ctx, repo.ID, name, docIDs...)
	if text == "" {
		text, err = s.describeNear(ctx, repo, name, kind, maxCalls)
		if err != nil {
			return s.errorContent(fmt.Sprintf("find symbol: %v", err))
		}
	}
	if text == "" {
		return s.none(ctx, fmt.Sprintf("No symbol, call or mention of %q found. Try search_code with other words.", name), notes)
	}
	return s.textContent(text + notes)
}

// describeSymbol returns an empty text if nothing is known about name, and the
// files whose source it shows.
func (s *Server) describeSymbol(ctx context.Context, repo db.Repository, name, kind string, maxCalls int) (string, []int64, error) {
	defs, err := s.definitions(ctx, repo.ID, name, kind)
	if err != nil {
		return "", nil, err
	}
	calls, err := s.calls(ctx, repo.ID, name)
	if err != nil {
		return "", nil, err
	}
	similar, err := s.similar(ctx, repo.ID, name, kind)
	if err != nil {
		return "", nil, err
	}
	names := distinctNames(similar)

	var sb strings.Builder
	if len(defs) == 0 && len(calls) == 0 && len(similar) > 0 {
		if closest := closestName(names, name); closest != "" {
			fmt.Fprintf(&sb, "No symbol is named %q. Showing %s.\n", name, closest)
			text, docIDs, err := s.describeSymbol(ctx, repo, closest, kind, maxCalls)
			return sb.String() + text, docIDs, err
		}
		fmt.Fprintf(&sb, "No symbol is named %q. Symbols starting with it", name)
		writeCut(&sb, min(len(similar), maxCalls), len(similar))
		for _, p := range similar[:min(len(similar), maxCalls)] {
			fmt.Fprintf(&sb, "%s (%s) %s\n", p.name, p.kind, p)
		}
		return sb.String(), nil, nil
	}

	shown, err := s.writeDefinitions(ctx, &sb, repo, name, kind, defs)
	if err != nil {
		return "", nil, err
	}
	mentions, more, err := s.mentions(ctx, repo.ID, name, slices.Concat(defs, calls, shown))
	if err != nil {
		return "", nil, err
	}
	if len(defs)+len(calls)+len(mentions) == 0 {
		return "", nil, nil
	}
	if len(defs) == 1 {
		if err := s.writeCallees(ctx, &sb, defs[0]); err != nil {
			return "", nil, err
		}
	}
	if err := s.writeCalls(ctx, &sb, calls, maxCalls); err != nil {
		return "", nil, err
	}
	links, err := indexer.CrossLinks(ctx, s.db)
	if err != nil {
		return "", nil, err
	}
	if err := s.writeReached(ctx, &sb, defs, links); err != nil {
		return "", nil, err
	}
	here, err := s.symbolEnds(ctx, name, defs, shown)
	if err != nil {
		return "", nil, err
	}
	writeRepoLinks(&sb, links, here, maxRepoLinks)
	subtypes := slices.DeleteFunc(slices.Clone(mentions), func(p place) bool { return p.kind != subtype })
	mentions = slices.DeleteFunc(mentions, func(p place) bool { return p.kind == subtype })
	if len(subtypes) > 0 {
		sb.WriteString("\nExtended, implemented or embedded by")
		best := subtypes[:min(len(subtypes), maxCalls)]
		writeCut(&sb, len(best), len(subtypes))
		if err := s.writeUses(ctx, &sb, best); err != nil {
			return "", nil, err
		}
	}
	if len(mentions) > 0 {
		sb.WriteString("\nOther mentions (text matches, such as a function passed as a value, a type or a comment)")
		best := mentions[:min(len(mentions), maxMentions)]
		if more {
			fmt.Fprintf(&sb, ", showing %d of more than %d:\n", len(best), len(mentions))
		} else {
			writeCut(&sb, len(best), len(mentions))
		}
		if err := s.writeUses(ctx, &sb, best); err != nil {
			return "", nil, err
		}
	}
	if names = slices.DeleteFunc(names, func(n string) bool { return n == name }); len(names) > 0 {
		fmt.Fprintf(&sb, "\nOther symbols starting with %s", name)
		writeCut(&sb, min(len(names), maxSimilar), len(names))
		sb.WriteString(strings.Join(names[:min(len(names), maxSimilar)], ", ") + "\n")
	}
	var docIDs []int64
	for _, p := range shown {
		docIDs = append(docIDs, p.docID)
	}
	return sb.String(), slices.Compact(docIDs), nil
}

// describeNear shows the symbol that a name without one probably stands for, or
// lists several. It returns "" if there is none.
func (s *Server) describeNear(ctx context.Context, repo db.Repository, name, kind string, maxCalls int) (string, error) {
	var names []string
	var sb strings.Builder
	for _, near := range s.searcher.NearNames(ctx, name) {
		defs, err := s.definitions(ctx, repo.ID, near, kind)
		if err != nil {
			return "", err
		}
		if len(defs) > 0 {
			names = append(names, near)
			fmt.Fprintf(&sb, "%s (%s) %s\n", near, defs[0].kind, defs[0])
		}
	}
	if len(names) != 1 {
		if len(names) > 0 {
			return fmt.Sprintf("No symbol is named %q. Similar names, the closest first:\n%s", name, sb.String()), nil
		}
		return "", nil
	}
	text, _, err := s.describeSymbol(ctx, repo, names[0], kind, maxCalls)
	return fmt.Sprintf("No symbol is named %q. Showing %s.\n%s", name, names[0], text), err
}

func distinctNames(places []place) []string {
	var names []string
	for _, p := range places {
		if len(names) == 0 || names[len(names)-1] != p.name {
			names = append(names, p.name)
		}
	}
	return names
}

// closestName returns the name that was probably meant: the only one there is,
// or the only one that differs in nothing but letter case.
func closestName(names []string, name string) string {
	if len(names) == 1 {
		return names[0]
	}
	same := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return !strings.EqualFold(n, name) })
	if len(same) == 1 {
		return same[0]
	}
	return ""
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// writeCut ends the title of a list, with the total unless all is shown.
func writeCut(sb *strings.Builder, shown, total int) {
	if shown < total {
		fmt.Fprintf(sb, ", showing %d of %d", shown, total)
	}
	sb.WriteString(":\n")
}

// writeDefinitions returns every line of source it shows.
func (s *Server) writeDefinitions(ctx context.Context, sb *strings.Builder, repo db.Repository, name, kind string, defs []place) (shown []place, err error) {
	if len(defs) == 0 {
		where := "in an indexed repository"
		if repo.Name != "" {
			where = "in " + repo.Name
		}
		if kind != "" {
			fmt.Fprintf(sb, "No %s named %s is defined %s.\n", kind, name, where)
		} else {
			fmt.Fprintf(sb, "%s is not defined %s.\n", name, where)
		}
		return nil, nil
	}
	if len(defs) > 1 {
		fmt.Fprintf(sb, "%d definitions of %s. Calls are matched by name, so each may belong to any of them.\n", len(defs), name)
	}
	for i, def := range defs[:min(len(defs), maxDefinitions)] {
		if i >= maxSources {
			fmt.Fprintf(sb, "%s (%s)\n", def, def.kind)
			continue
		}
		source, first, last, err := s.source(ctx, def)
		if err != nil {
			return nil, err
		}
		if i > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(sb, "%s (%s)\n%s", def, def.kind, source)
		for line := first; line <= last; line++ {
			shown = append(shown, place{docID: def.docID, line: line})
		}
	}
	if more := len(defs) - maxDefinitions; more > 0 {
		fmt.Fprintf(sb, "and %d more definitions\n", more)
	}
	return shown, nil
}

// source returns a declaration and the comment above it, with the first and the
// last line that this covers. A member is stored in one piece with its class, so
// it ends where the next one starts, except in Python.
func (s *Server) source(ctx context.Context, def place) (text string, firstLine, lastLine int64, err error) {
	start, lines, first, end, err := s.extent(ctx, def)
	if err != nil || first >= len(lines) {
		return "(source is not in the index)\n", def.line, def.line, err
	}
	from := first
	for from > 0 && first-from < maxSourceLines/2 && isComment(lines[from-1]) {
		from--
	}
	for end > first+1 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	cut := min(end, from+maxSourceLines)
	text = strings.Join(lines[from:cut], "\n") + "\n"
	if cut < end {
		text += fmt.Sprintf("(cut; read lines %d-%d with get_file_content)\n", int(start)+cut, int(start)+end-1)
	}
	return text, start + int64(from), start + int64(cut) - 1, nil
}

// extent returns the lines of code around a declaration, which start at line
// start of the file, and where in them it begins and ends.
func (s *Server) extent(ctx context.Context, def place) (start int64, lines []string, first, end int, err error) {
	python := isPython(def)
	start, lines, err = s.code(ctx, def, python)
	first, end = int(def.line-start), len(lines)
	if err != nil || first >= len(lines) {
		return start, lines, first, end, err
	}
	if python {
		end = first + pythonBody(lines[first:])
	} else if !hasMembers[def.kind] {
		var next int64
		err = s.db.QueryRowContext(ctx, `SELECT COALESCE(MIN(line), 0) FROM symbols WHERE doc_id = ? AND line > ?`,
			def.docID, def.line).Scan(&next)
		if next > 0 {
			end = min(end, int(next-start))
		}
	}
	return start, lines, first, end, err
}

// code returns the piece of code that p is in, or the whole file, and the line
// it starts at.
func (s *Server) code(ctx context.Context, p place, whole bool) (start int64, lines []string, err error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT start_line, content FROM chunks
		WHERE doc_id = ?1 AND (?3 OR start_line = (SELECT MAX(start_line) FROM chunks WHERE doc_id = ?1 AND start_line <= ?2))
		ORDER BY start_line`, p.docID, p.line, whole)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var at int64
		var content string
		if err := rows.Scan(&at, &content); err != nil {
			return 0, nil, err
		}
		if lines == nil {
			start = at
		}
		// Blank lines are not stored, and those of a decorator are stored twice.
		piece := strings.Split(strings.TrimRight(content, "\n"), "\n")
		if missing := int(at-start) + len(piece) - len(lines); missing > 0 {
			lines = append(lines, make([]string, missing)...)
		}
		copy(lines[at-start:], piece)
	}
	return start, lines, rows.Err()
}

func isPython(p place) bool { return indexer.DetectLanguage(p.path) == "Python" }

// pythonBody counts the lines of the declaration that lines start with. The
// stored pieces end early, at a nested function or below a signature of several
// lines. shortcut: unindented text in a string ends it too, parse strings if
// that matters.
func pythonBody(lines []string) int {
	indent := func(line string) int { return len(line) - len(strings.TrimLeft(line, " \t")) }
	end := 1
	for i, line := range lines[1:] {
		text := strings.TrimSpace(line)
		if indent(line) <= indent(lines[0]) {
			if text == "" || text[0] == '#' {
				continue
			}
			if !strings.ContainsRune(")]}", rune(text[0])) {
				break
			}
		}
		if text != "" {
			end = i + 2
		}
	}
	return end
}

// hasMembers lists the kinds whose members are symbols of their own.
var hasMembers = map[string]bool{
	"class": true, "struct": true, "interface": true, "trait": true, "enum": true,
	"impl": true, "module": true, "record": true, "annotation": true,
}

func isComment(line string) bool {
	line = strings.TrimSpace(line)
	return slices.ContainsFunc([]string{"//", "#", "*", "/*", "--", "<!--"}, func(mark string) bool {
		return strings.HasPrefix(line, mark)
	})
}

// writeCalls lists calls outside tests before calls in tests.
func (s *Server) writeCalls(ctx context.Context, sb *strings.Builder, calls []place, limit int) error {
	if len(calls) == 0 {
		sb.WriteString("\nNo calls found.\n")
		return nil
	}
	tests := slices.IndexFunc(calls, func(p place) bool { return isTestPath(p.path) })
	if tests < 0 {
		tests = len(calls)
	}
	for _, part := range []struct {
		where string
		calls []place
	}{{"outside tests", calls[:tests]}, {"in tests", calls[tests:]}} {
		total := len(part.calls)
		if total == 0 {
			fmt.Fprintf(sb, "\nNo calls %s.\n", part.where)
			continue
		}
		shown := min(total, limit)
		limit -= shown
		fmt.Fprintf(sb, "\n%s %s", plural(total, "call", "calls"), part.where)
		switch shown {
		case 0:
			sb.WriteString(", not shown; raise max_results to see them\n")
			continue
		case total:
			sb.WriteString(":\n")
		default:
			fmt.Fprintf(sb, ", showing %d; raise max_results to see more:\n", shown)
		}
		if err := s.writeUses(ctx, sb, part.calls[:shown]); err != nil {
			return err
		}
	}
	return nil
}

// writeUses prints places with the declaration each one is in and its code.
func (s *Server) writeUses(ctx context.Context, sb *strings.Builder, uses []place) error {
	for _, p := range uses {
		symbol, ok, err := s.enclosing(ctx, p)
		if err != nil {
			return err
		}
		in := "at top level"
		if ok {
			in = "in " + symbol.name
		}
		fmt.Fprintf(sb, "%s %s: %s\n", p, in, s.searcher.LineText(ctx, p.docID, p.line, p.col))
	}
	return nil
}

// enclosing returns the closest symbol at or above a line. Code outside of
// declarations is stored in pieces without symbols, so a symbol only counts if
// it is in the same piece as the line or, in Python, if its body reaches it.
func (s *Server) enclosing(ctx context.Context, p place) (symbol place, ok bool, err error) {
	python := isPython(p)
	start, lines, err := s.code(ctx, p, python)
	if err != nil {
		return place{}, false, err
	}
	above, err := s.places(ctx, `
		SELECT `+placeColumns+`, x.kind
		FROM symbols x JOIN documents d ON d.id = x.doc_id JOIN repositories r ON r.id = d.repo_id
		WHERE x.doc_id = ? AND x.line BETWEEN ? AND ?
		ORDER BY x.line DESC, x.col DESC`, p.docID, start, p.line)
	if err != nil {
		return place{}, false, err
	}
	for _, symbol := range above {
		first := int(symbol.line - start)
		if !python || first < len(lines) && first+pythonBody(lines[first:]) > int(p.line-start) {
			return symbol, true, nil
		}
	}
	return place{}, false, nil
}

// mentions finds lines containing exactly name that are none of the known
// places: code first, then comments, tests and prose. Files take turns, so that
// a short list shows as many as possible. It reports whether it stopped before
// the end of the index. Lines that declare a subtype have that as their kind.
func (s *Server) mentions(ctx context.Context, repoID int64, name string, known []place) (found []place, more bool, err error) {
	type position struct{ docID, line int64 }
	seen := make(map[position]bool, len(known))
	for _, p := range known {
		seen[position{p.docID, p.line}] = true
	}
	word, err := regexp.Compile(`(^|[^\pL\pN_])` + regexp.QuoteMeta(name) + `($|[^\pL\pN_])`)
	if err != nil {
		return nil, false, err
	}
	isSubtype, err := subtypeOf(name)
	if err != nil {
		return nil, false, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.doc_id, r.name, d.path, c.start_line, c.content,
			EXISTS (SELECT 1 FROM symbols WHERE doc_id = d.id)
		FROM chunks_fts f
		JOIN chunks c ON c.id = f.rowid JOIN documents d ON d.id = c.doc_id JOIN repositories r ON r.id = d.repo_id
		WHERE chunks_fts MATCH ? AND (? = 0 OR d.repo_id = ?) LIMIT ?`,
		`"`+strings.ReplaceAll(name, `"`, `""`)+`"`, repoID, repoID, maxMentionChunks+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	type kindOfLine struct {
		docID int64
		order int
	}
	order, inFile := map[position][2]int{}, map[kindOfLine]int{}
	chunks := 0
	for rows.Next() {
		var p place
		var start int64
		var content string
		var code bool
		if err := rows.Scan(&p.docID, &p.repo, &p.path, &start, &content, &code); err != nil {
			return nil, false, err
		}
		chunks++
		if chunks > maxMentionChunks {
			more = true
			break
		}
		if !strings.Contains(content, name) {
			continue
		}
		for i, line := range strings.Split(content, "\n") {
			at := word.FindStringIndex(line)
			p.line = start + int64(i)
			key := position{p.docID, p.line}
			if at == nil || seen[key] {
				continue
			}
			seen[key] = true
			p.col = int64(at[0]) + 1
			p.kind = ""
			if code && isSubtype(p, line) {
				p.kind = subtype
			}
			kind := kindOfLine{p.docID, 2*boolInt(isTestPath(p.path)) + 4*boolInt(!code) + boolInt(isComment(line))}
			order[key] = [2]int{kind.order, inFile[kind]}
			inFile[kind]++
			found = append(found, p)
		}
	}
	slices.SortFunc(found, func(a, b place) int {
		left, right := order[position{a.docID, a.line}], order[position{b.docID, b.line}]
		return cmp.Or(
			slices.Compare(left[:], right[:]),
			cmp.Compare(a.repo, b.repo), cmp.Compare(a.path, b.path), cmp.Compare(a.line, b.line))
	})
	return found, more, rows.Err()
}
