package indexer

import (
	"slices"
	"strings"

	"github.com/cryskram/relith/internal/chunker"
)

// keywords can stand directly before an opening parenthesis without being
// called. Names that are a keyword in one language but a common function in
// others, such as delete, print, range or select, are left out on purpose.
var keywords = map[string]bool{
	"if": true, "else": true, "elif": true, "elseif": true,
	"for": true, "foreach": true, "while": true, "switch": true, "case": true,
	"catch": true, "except": true, "throw": true, "raise": true,
	"return": true, "yield": true, "await": true, "defer": true, "go": true,
	"and": true, "or": true, "not": true, "in": true,
	"import": true, "export": true, "package": true, "typedef": true,
	"var": true, "let": true, "const": true, "type": true, "new": true,
	"func": true, "function": true, "fn": true, "def": true,
	"class": true, "struct": true, "enum": true, "trait": true,
	"interface": true, "impl": true, "chan": true,
	"sizeof": true, "typeof": true, "instanceof": true,
}

// Ref is a call, with zero-based line and column.
type Ref struct {
	Name string
	Line int
	Col  int
}

func isIdentByte(ch byte) bool {
	return ch == '_' || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')
}

// isMember reports whether the name starting at start belongs to a value or type
// before it, as in promise.catch or Foo::new. Such a name is never a keyword.
func isMember(content string, start int) bool {
	before := content[:start]
	return strings.HasSuffix(before, ".") || strings.HasSuffix(before, "::")
}

// ExtractReferences finds names followed by an opening parenthesis. A name
// called repeatedly within one line is reported once.
func ExtractReferences(content string) []Ref {
	var refs []Ref
	lastLine := make(map[string]int) // where a name was last reported, from one
	line, lineStart := 0, 0

	for i := 0; i < len(content); i++ {
		ch := content[i]
		if ch == '\n' {
			line++
			lineStart = i + 1
			continue
		}
		if ch != '(' {
			continue
		}

		start := i - 1
		for start >= 0 && (content[start] == ' ' || content[start] == '\t') {
			start--
		}
		if start < 0 || !isIdentByte(content[start]) {
			continue
		}
		nameEnd := start + 1
		for start >= 0 && isIdentByte(content[start]) {
			start--
		}
		nameStart := start + 1
		if nameStart >= nameEnd {
			continue
		}
		if content[nameStart] >= '0' && content[nameStart] <= '9' {
			continue
		}

		name := content[nameStart:nameEnd]
		if len(name) < 2 {
			continue
		}

		if keywords[name] && !isMember(content, nameStart) {
			continue
		}
		if lastLine[name] == line+1 {
			continue
		}
		lastLine[name] = line + 1

		// Cloned so that a short name does not keep the whole file in memory.
		refs = append(refs, Ref{Name: strings.Clone(name), Line: line, Col: nameStart - lineStart})
	}

	return refs
}

// withoutDeclarations drops the names that chunks declare on the same line:
// "func f(" is not a call to f. A one-line function that calls itself or another
// of the same name, as in "fun flush() = sink.flush()", loses that call, since a
// line records each name once.
func withoutDeclarations(refs []Ref, chunks []chunker.Chunk) []Ref {
	type site struct {
		name string
		line int
	}
	declared := make(map[site]bool)
	for _, c := range chunks {
		for _, s := range c.Symbols {
			declared[site{s.Name, s.Line}] = true
		}
	}
	return slices.DeleteFunc(refs, func(r Ref) bool { return declared[site{r.Name, r.Line}] })
}
