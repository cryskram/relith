package chunker

import (
	"slices"
	"strings"
	"unicode"
)

// Symbol is a named declaration. Line and Col are zero-based.
type Symbol struct {
	Name string
	Kind string
	Line int
	Col  int
}

// Chunk is a run of consecutive lines. StartLine and EndLine are zero-based and
// inclusive.
type Chunk struct {
	Content   string
	StartLine int
	EndLine   int
	Index     int
	Symbols   []Symbol
}

type Chunker func(content string) []Chunk

var registry = map[string]Chunker{
	"Go":          GoChunkerAST,
	"Python":      PythonChunker,
	"JavaScript":  JSChunker,
	"TypeScript":  JSChunker,
	"Rust":        RustChunker,
	"Java":        JavaChunker,
	"Kotlin":      CppChunker,
	"C":           CppChunker,
	"C++":         CppChunker,
	"C#":          CppChunker,
	"Objective-C": CppChunker,
	"Zig":         CppChunker,
	"Swift":       CppChunker,
	"Scala":       CppChunker,
	"Dart":        CppChunker,
	"PHP":         PHPChunker,
	"Ruby":        RubyChunker,
	"Perl":        BraceChunker,
	"F#":          BraceChunker,
}

func ForLanguage(language string) Chunker {
	if fn, ok := registry[language]; ok {
		return fn
	}
	return FallbackChunker
}

func FallbackChunker(content string) []Chunk {
	return lineBasedChunk(content, fallbackChunkLines)
}

const fallbackChunkLines = 50

// Split divides a file into chunks that together cover all of its code. The
// language chunker supplies one chunk per declaration; whatever it leaves out
// (imports, package docs, top-level statements) becomes line-based chunks.
func Split(language, content string) []Chunk {
	decls := ForLanguage(language)(content)
	if len(decls) == 0 {
		return FallbackChunker(content)
	}
	slices.SortStableFunc(decls, func(a, b Chunk) int { return a.StartLine - b.StartLine })

	lines := strings.Split(content, "\n")
	var chunks []Chunk
	addGap := func(start, end int) {
		if start >= end {
			return
		}
		text := strings.Join(lines[start:end], "\n")
		if !strings.ContainsFunc(text, unicode.IsLetter) {
			return
		}
		for _, c := range lineBasedChunk(text, fallbackChunkLines) {
			c.StartLine += start
			c.EndLine += start
			chunks = append(chunks, c)
		}
	}
	next := 0
	for _, c := range decls {
		addGap(next, c.StartLine)
		chunks = append(chunks, c)
		next = max(next, c.EndLine+1)
	}
	addGap(next, len(lines))

	for i := range chunks {
		chunks[i].Index = i
	}
	return chunks
}

func lineBasedChunk(content string, chunkSize int) []Chunk {
	if content == "" {
		return nil
	}
	lines := strings.Split(content, "\n")
	var chunks []Chunk
	for start := 0; start < len(lines); start += chunkSize {
		end := min(start+chunkSize, len(lines))
		chunks = append(chunks, Chunk{
			Content:   strings.Join(lines[start:end], "\n"),
			StartLine: start,
			EndLine:   end - 1,
			Index:     len(chunks),
		})
	}
	return chunks
}

// decl is a declaration found by one of the regex chunkers. startLine includes
// annotations and decorators; line is where the name itself appears.
type decl struct {
	startLine int
	endLine   int
	line      int
	col       int
	name      string
	kind      string
}

var containerKinds = map[string]bool{
	"class": true, "struct": true, "interface": true, "trait": true, "enum": true,
	"impl": true, "module": true, "record": true, "annotation": true,
}

// chunkDecls turns the declarations find reports into chunks. Members of a
// container stay in its chunk but are recorded as symbols of their own.
func chunkDecls(content string, find func(lines []string) []decl) []Chunk {
	lines := strings.Split(content, "\n")
	decls := find(lines)
	if len(decls) == 0 {
		return FallbackChunker(content)
	}
	chunks := make([]Chunk, len(decls))
	for i, d := range decls {
		chunks[i] = Chunk{
			Content:   strings.Join(lines[d.startLine:d.endLine+1], "\n"),
			StartLine: d.startLine,
			EndLine:   d.endLine,
			Index:     i,
			Symbols:   collectSymbols(lines, d, find),
		}
	}
	return chunks
}

func collectSymbols(lines []string, d decl, find func(lines []string) []decl) []Symbol {
	symbols := []Symbol{{Name: d.name, Kind: d.kind, Line: d.line, Col: d.col}}
	if !containerKinds[d.kind] || d.endLine <= d.line+1 {
		return symbols
	}
	body := d.line + 1
	for _, member := range find(lines[body:d.endLine]) {
		member.startLine += body
		member.endLine += body
		member.line += body
		symbols = append(symbols, collectSymbols(lines, member, find)...)
	}
	return symbols
}

// signatureContinues lists what may start the line after an unfinished
// declaration header, e.g. a brace on its own line or a Java throws clause.
var signatureContinues = []string{"{", ":", "->", "=>", "where", "throws", "extends", "implements"}

// declEnd returns the last line of the brace-delimited declaration starting at
// lines[start]. Braces inside the parameter list, double-quoted strings and
// line comments are ignored.
// shortcut: other literals (char, raw, template strings) are not skipped, move to a real parser if that bites.
func declEnd(lines []string, start int) int {
	parens, braces := 0, 0
	for i := start; i < len(lines); i++ {
		line := lines[i]
		inString := false
		for j := 0; j < len(line); j++ {
			ch := line[j]
			if inString {
				switch ch {
				case '\\':
					j++
				case '"':
					inString = false
				}
				continue
			}
			// The colon keeps URLs in quotes we do not track from hiding the rest.
			if ch == '/' && j+1 < len(line) && line[j+1] == '/' && (j == 0 || line[j-1] != ':') {
				break
			}
			switch ch {
			case '"':
				inString = true
			case '(':
				if braces == 0 {
					parens++
				}
			case ')':
				if braces == 0 {
					parens--
				}
			case '{':
				if parens <= 0 {
					braces++
				}
			case '}':
				if braces == 1 {
					return i
				}
				if braces > 0 {
					braces--
				}
			case ';':
				if braces == 0 && parens <= 0 {
					return i
				}
			}
		}
		if braces == 0 && parens <= 0 && !signatureContinuesAfter(lines, i) {
			return i
		}
	}
	return len(lines) - 1
}

func signatureContinuesAfter(lines []string, i int) bool {
	for _, line := range lines[i+1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		return slices.ContainsFunc(signatureContinues, func(p string) bool { return strings.HasPrefix(trimmed, p) })
	}
	return false
}

type declInfo struct {
	line    int
	symbols []Symbol
	endLine int
}

func buildChunks(lines []string, decls []declInfo) []Chunk {
	if len(decls) == 0 {
		return nil
	}

	// Close any unclosed decls
	for i := 0; i < len(decls); i++ {
		if decls[i].endLine < 0 {
			if i+1 < len(decls) {
				decls[i].endLine = decls[i+1].line
			} else {
				decls[i].endLine = len(lines)
			}
		}
	}

	var chunks []Chunk
	for idx, d := range decls {
		chunks = append(chunks, Chunk{
			Content:   strings.Join(lines[d.line:d.endLine], "\n"),
			StartLine: d.line,
			EndLine:   d.endLine - 1,
			Index:     idx,
			Symbols:   d.symbols,
		})
	}

	return chunks
}
