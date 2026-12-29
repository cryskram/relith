package chunker

import (
	"regexp"
	"strings"
)

var (
	phpFnPat    = regexp.MustCompile(`(?m)^\s*(?:public|private|protected|static|abstract|final)?\s*(?:static\s+)?function\s+&?\s*([A-Za-z_]\w*)\s*\(`)
	phpClassPat = regexp.MustCompile(`(?m)^\s*(?:abstract|final|readonly)?\s*(class|interface|trait|enum)\s+([A-Za-z_]\w*)`)
	phpSkipPat  = regexp.MustCompile(`(?i)^\s*(namespace|use|require|include|declare|strict_types)\s`)
	phpComment  = regexp.MustCompile(`^\s*(//|#|/\*)`)
)

func PHPChunker(content string) []Chunk {
	return chunkDecls(content, findPHPDecls)
}

func findPHPDecls(lines []string) []decl {
	var decls []decl
	i := 0
	for i < len(lines) {
		raw := lines[i]
		trimmed := strings.TrimSpace(raw)

		if trimmed == "" || phpComment.MatchString(trimmed) {
			i++
			continue
		}

		if phpSkipPat.MatchString(trimmed) {
			i++
			continue
		}

		if strings.HasPrefix(trimmed, "<?") || strings.HasPrefix(trimmed, "?>") {
			i++
			continue
		}

		var name, kind string
		found := false
		col := 0

		if m := phpClassPat.FindStringSubmatch(trimmed); m != nil {
			name, kind = m[2], strings.ToLower(m[1])
			found = true
			col = strings.Index(raw, name)
		} else if m := phpFnPat.FindStringSubmatch(trimmed); m != nil {
			name, kind = m[1], "function"
			found = true
			col = strings.Index(raw, name)
		}

		if found {
			if col < 0 {
				col = 0
			}

			endLine := declEnd(lines, i)
			decls = append(decls, decl{
				startLine: i, endLine: endLine, line: i,
				col: col, name: name, kind: kind,
			})
			i = endLine + 1
			continue
		}
		i++
	}
	return decls
}
