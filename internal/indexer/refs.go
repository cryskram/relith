package indexer

import "strings"

var skipWords = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true,
	"catch": true, "case": true, "return": true, "throw": true,
	"yield": true, "await": true, "delete": true,
	"import": true, "export": true, "include": true, "define": true,
	"typedef": true, "sizeof": true, "typeof": true, "instanceof": true,
	"require": true, "assert": true, "raise": true, "print": true,
	"printf": true, "sprintf": true, "fprintf": true,
	"expect": true, "describe": true, "it": true, "test": true,
	"var": true, "let": true, "const": true, "func": true, "fn": true,
	"def": true, "class": true, "struct": true, "enum": true,
	"trait": true, "interface": true, "impl": true, "type": true,
	"package": true, "new": true, "make": true, "append": true,
	"len": true, "cap": true, "copy": true, "close": true,
	"panic": true, "recover": true, "defer": true, "go": true,
	"select": true, "range": true, "map": true, "chan": true,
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

// ExtractReferences finds names followed by an opening parenthesis. A name
// called repeatedly by identical lines, or within one line, is reported once.
func ExtractReferences(content string) []Ref {
	var refs []Ref
	seen := make(map[string]bool)
	line, lineStart, lineText := 0, 0, ""

	for i := 0; i < len(content); i++ {
		ch := content[i]
		if ch == '\n' {
			line++
			lineStart, lineText = i+1, ""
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

		if skipWords[strings.ToLower(name)] {
			continue
		}

		if lineText == "" {
			lineText, _, _ = strings.Cut(content[lineStart:], "\n")
			lineText = strings.TrimSpace(lineText)
			lineText = lineText[:min(len(lineText), 120)]
		}
		key := name + ":" + lineText
		if seen[key] {
			continue
		}
		seen[key] = true

		// Cloned so that a short name does not keep the whole file in memory.
		refs = append(refs, Ref{Name: strings.Clone(name), Line: line, Col: nameStart - lineStart})
	}

	return refs
}
