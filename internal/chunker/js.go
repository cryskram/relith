package chunker

import (
	"regexp"
	"strings"
)

const (
	jsModifiers = `(?:export\s+)?(?:default\s+)?(?:declare\s+)?(?:abstract\s+)?`
	rustVis     = `(?:pub(?:\([^)]*\))?\s+)?`
)

var (
	jsFuncPat       = regexp.MustCompile(`^` + jsModifiers + `(?:async\s+)?function\s*\*?\s*([A-Za-z_$][\w$]*)`)
	jsClassPat      = regexp.MustCompile(`^` + jsModifiers + `class\s+([A-Za-z_$][\w$]*)`)
	jsMethodPat     = regexp.MustCompile(`^(?:(?:public|private|protected|static|async|override|get|set)\s+)*\*?([A-Za-z_$][\w$]*)\s*(?:<[^>]*>)?\([^)]*\)\s*(?::[^=]+)?\{`)
	jsArrowPatFull  = regexp.MustCompile(`^` + jsModifiers + `(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*=\s*(?:async\s*)?\(`)
	jsArrowPatShort = regexp.MustCompile(`^` + jsModifiers + `(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*=\s*(?:async\s+)?[A-Za-z_$][\w$]*\s*=>`)
	tsTypePat       = regexp.MustCompile(`^` + jsModifiers + `(?:const\s+)?(interface|enum|type)\s+([A-Za-z_$][\w$]*)`)
	jsCallback      = regexp.MustCompile(`\bfunction\b`) // in a match of jsMethodPat: a call that is passed a function
	jsCommentRe     = regexp.MustCompile(`^(//|/\*|\*)`)
	jsKeywords      = map[string]bool{
		"if": true, "for": true, "while": true, "switch": true, "catch": true, "function": true, "return": true,
	}

	rustFnPat   = regexp.MustCompile(`^` + rustVis + `(?:const\s+)?(?:async\s+)?(?:unsafe\s+)?(?:extern\s+"[^"]*"\s+)?fn\s+([A-Za-z_]\w*)`)
	rustImplPat = regexp.MustCompile(`^(?:unsafe\s+)?impl\s*(?:<[^{]*?>\s+)?([A-Za-z_]\w*)`)
	rustTypePat = regexp.MustCompile(`^` + rustVis + `(?:unsafe\s+)?(trait|struct|enum|type)\s+([A-Za-z_]\w*)`)
)

func matchJSDecl(line string) (name, kind string) {
	if m := jsFuncPat.FindStringSubmatch(line); m != nil {
		return m[1], "function"
	}
	if m := jsClassPat.FindStringSubmatch(line); m != nil {
		return m[1], "class"
	}
	if m := tsTypePat.FindStringSubmatch(line); m != nil {
		return m[2], m[1]
	}
	if m := jsArrowPatFull.FindStringSubmatch(line); m != nil {
		return m[1], "function"
	}
	if m := jsArrowPatShort.FindStringSubmatch(line); m != nil {
		return m[1], "function"
	}
	if m := jsMethodPat.FindStringSubmatch(line); len(m) > 1 && !jsKeywords[m[1]] && !jsCallback.MatchString(m[0]) {
		return m[1], "function"
	}
	return "", ""
}

func matchRustDecl(line string) (name, kind string) {
	if m := rustFnPat.FindStringSubmatch(line); m != nil {
		return m[1], "function"
	}
	if m := rustTypePat.FindStringSubmatch(line); m != nil {
		return m[2], m[1]
	}
	if m := rustImplPat.FindStringSubmatch(line); m != nil {
		return m[1], "impl"
	}
	return "", ""
}

// findDecls scans top-level lines with match, skipping over each declaration's
// body once found.
func findDecls(lines []string, match func(line string) (name, kind string)) []decl {
	var decls []decl
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || jsCommentRe.MatchString(trimmed) {
			continue
		}
		name, kind := match(trimmed)
		if name == "" {
			continue
		}
		end := declEnd(lines, i)
		decls = append(decls, decl{
			startLine: i, endLine: end, line: i,
			col: strings.Index(lines[i], name), name: name, kind: kind,
		})
		i = end
	}
	return decls
}

func JSChunker(content string) []Chunk {
	return chunkDecls(content, func(lines []string) []decl { return findDecls(lines, matchJSDecl) })
}

func RustChunker(content string) []Chunk {
	return chunkDecls(content, func(lines []string) []decl { return findDecls(lines, matchRustDecl) })
}
