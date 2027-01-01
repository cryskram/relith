package mcp

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/cryskram/relith/internal/indexer"
)

const (
	maxCallees  = 12
	maxReached  = 12  // indirect callers shown
	maxFollowed = 100 // callers looked at to find them
	maxCallers  = 50  // calls of one function that are followed
	maxSteps    = 3   // calls between a symbol and the callers looked for
)

// linked holds for a call in document ?1 of a symbol in x.doc_id, if they are in
// the same file or the index links their files. Names alone would mix up
// everything called run or get.
const linked = `(x.doc_id = ?1 OR EXISTS (SELECT 1 FROM graph_edges g WHERE g.source_doc_id = ?1 AND g.target_doc_id = x.doc_id))`

// writeCallees lists what a function calls in its own and in linked files, in
// the order of the calls. In Go, calling a type converts a value.
func (s *Server) writeCallees(ctx context.Context, sb *strings.Builder, def place) error {
	if hasMembers[def.kind] {
		return nil // a class is the sum of its members
	}
	start, _, _, end, err := s.extent(ctx, def)
	if err != nil {
		return err
	}
	found, err := s.places(ctx, `
		SELECT `+placeColumns+`, x.kind
		FROM (SELECT name, MIN(id) AS first FROM refs WHERE doc_id = ?1 AND line BETWEEN ?2 AND ?3 GROUP BY name) c
		CROSS JOIN symbols x ON x.name = c.name
		JOIN documents d ON d.id = x.doc_id JOIN repositories r ON r.id = d.repo_id
		WHERE x.name <> ?4 AND (d.language <> 'Go' OR x.kind IN ('function', 'method', 'variable')) AND `+linked+`
		ORDER BY c.first, x.doc_id <> ?1, d.path, x.line`, def.docID, def.line, start+int64(end)-1, def.name)
	if err != nil {
		return err
	}
	var lines []string
	count := map[string]int{}
	for _, p := range found {
		count[p.name]++
		if count[p.name] == 1 {
			lines = append(lines, p.name+" "+p.String())
		}
	}
	if len(lines) == 0 {
		return nil
	}
	sb.WriteString("\nCalls")
	writeCut(sb, min(len(lines), maxCallees), len(lines))
	for _, line := range lines[:min(len(lines), maxCallees)] {
		name, _, _ := strings.Cut(line, " ")
		if more := count[name] - 1; more > 0 {
			line += fmt.Sprintf(" or %s", plural(more, "other place", "other places"))
		}
		sb.WriteString(line + "\n")
	}
	return nil
}

// callersOf returns the declarations outside tests that call a symbol from its
// own file or from one linked to it.
func (s *Server) callersOf(ctx context.Context, def place) ([]place, error) {
	calls, err := s.places(ctx, `
		SELECT `+placeColumns+`, ''
		FROM refs x JOIN documents d ON d.id = x.doc_id JOIN repositories r ON r.id = d.repo_id
		WHERE x.name = ?2 AND (x.doc_id = ?1 OR EXISTS (SELECT 1 FROM graph_edges g WHERE g.source_doc_id = x.doc_id AND g.target_doc_id = ?1))
			AND NOT EXISTS (SELECT 1 FROM symbols s WHERE s.doc_id = x.doc_id AND s.name = x.name AND s.line = x.line)
		ORDER BY d.path, x.line LIMIT ?3`, def.docID, def.name, maxCallers)
	if err != nil {
		return nil, err
	}
	var callers []place
	for _, call := range calls {
		if isTestPath(call.path) {
			continue
		}
		caller, ok, err := s.enclosing(ctx, call)
		if err != nil {
			return nil, err
		}
		if ok && caller.kind != "interface" && !slices.Contains(callers, caller) { // those only declare
			callers = append(callers, caller)
		}
	}
	return callers, nil
}

// writeReached lists what calls the callers of a symbol, and the endpoints on
// the way that other repositories use: a change may be felt there.
func (s *Server) writeReached(ctx context.Context, sb *strings.Builder, defs []place, links []indexer.CrossLink) error {
	if len(defs) > maxSources {
		return nil // the name alone says too little
	}
	seen := map[place]bool{}
	for _, def := range defs {
		seen[def] = true
	}
	var lines []string
	level, followed := defs, 0
	for step := 1; step <= maxSteps && followed < maxFollowed; step++ {
		var next []place
		for _, target := range level {
			followed++
			if followed > maxFollowed {
				break
			}
			callers, err := s.callersOf(ctx, target)
			if err != nil {
				return err
			}
			for _, caller := range callers {
				if seen[caller] {
					continue
				}
				seen[caller] = true
				next = append(next, caller)
				if step > 1 { // the direct callers are listed already
					lines = append(lines, fmt.Sprintf("%s %s, calls %s", caller.name, caller, target.name))
				}
				handled, err := s.handledBy(ctx, caller.name, []place{caller})
				if err != nil {
					return err
				}
				used := map[string]bool{}
				for _, l := range links {
					if line := fmt.Sprintf("%s, through %s in %s", l.From, linkName(l), caller.name); handled(l.To) && !used[line] {
						used[line] = true
						lines = append(lines, line)
					}
				}
			}
		}
		level = next
	}
	if len(lines) == 0 {
		return nil
	}
	sb.WriteString("\nReached through its callers (calls between linked files; there may be more)")
	writeCut(sb, min(len(lines), maxReached), len(lines))
	sb.WriteString(strings.Join(lines[:min(len(lines), maxReached)], "\n") + "\n")
	return nil
}

var (
	generics  = regexp.MustCompile(`<[^<>]*>`)
	goFieldOf = regexp.MustCompile(`^\s*\*?(\w+\.)?(\w+)\s*(//.*)?$`)
)

// subtypeOf returns a test for lines on which a type extends, implements or
// embeds the named one. Interfaces that Go types satisfy without naming them
// are not found.
func subtypeOf(name string) (func(p place, line string) bool, error) {
	quoted := regexp.QuoteMeta(name)
	declares, err := regexp.Compile(
		`\b(extends|implements)\b[^{]*\b` + quoted + `\b` + // Java, TypeScript, PHP
			`|^\s*class\s+\w+\s*\(.*\b` + quoted + `\b` + // Python
			`|\b(class|struct|interface|object|record|protocol)\s+\w+[^{=]*:[^{]*\b` + quoted + `\b` + // C#, C++, Kotlin, Swift
			`|^\s*class\s+\w+\s*<\s*` + quoted + `\b` + // Ruby
			`|^\s*impl\b.*\b` + quoted + `\s+for\b`) // Rust
	if err != nil {
		return nil, err
	}
	return func(p place, line string) bool {
		if !strings.Contains(line, name) || isComment(line) {
			return false
		}
		if strings.HasSuffix(p.path, ".go") {
			match := goFieldOf.FindStringSubmatch(line)
			return len(match) > 2 && match[2] == name
		}
		for generics.MatchString(line) {
			line = generics.ReplaceAllString(line, "")
		}
		return declares.MatchString(line)
	}, nil
}
