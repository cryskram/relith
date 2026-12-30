package chunker

import (
	"regexp"
	"strings"
)

// javaParams matches up to the first parameter, or the end of an unfinished line.
const javaParams = `\(\s*(?:\)|$|@|(?:final\s+)?[A-Za-z_][\w.]*(?:<.+>)?(?:\[\])*(?:\.\.\.)?\s+[A-Za-z_])`

var (
	javaClassPat      = regexp.MustCompile(`(?m)^\s*(?:public|private|protected|static|abstract|final|sealed|non-sealed|strictfp)\s+(?:class|@interface|interface|enum|record)\s+([A-Za-z_]\w*)`)
	javaInnerClassPat = regexp.MustCompile(`(?m)^\s*(class|@interface|interface|enum|record)\s+([A-Za-z_]\w*)`)
	javaMethodPrefix  = regexp.MustCompile(`(?m)^\s*(?:public|private|protected|static|abstract|final|synchronized|native|strictfp)\s`)
	// A method without a modifier looks much like a statement. What tells them apart
	// is the first parameter, which has a type and a name, and the leading keyword.
	javaPlainMethod = regexp.MustCompile(`^(?:default\s+)?(?:<.+>\s*)?[A-Za-z_][\w.]*(?:<.+>)?(?:\[\])*\s+([a-z_]\w*)\s*` + javaParams)
	// The lower-case letter tells a constructor from an enum constant.
	javaPlainCtor  = regexp.MustCompile(`^([A-Z]\w*[a-z]\w*)\s*` + javaParams + `(?:.*[{(,)])?$`)
	javaStatement  = regexp.MustCompile(`^(?:return|new|throw|else|assert|case|yield|do|try|if|for|while|switch|catch|synchronized)\b`)
	javaAnnotation = regexp.MustCompile(`^\s*@\w+`)
	javaSkipPat    = regexp.MustCompile(`(?i)^\s*(package|import)\s`)
	javaIdent      = regexp.MustCompile(`^[A-Za-z_]\w*$`)
	javaKeywords   = map[string]bool{
		"if": true, "for": true, "while": true, "switch": true, "catch": true,
		"new": true, "return": true, "throw": true, "assert": true,
		"class": true, "interface": true, "enum": true, "record": true,
	}
)

func JavaChunker(content string) []Chunk {
	return chunkDecls(content, findJavaDecls)
}

func findJavaDecls(lines []string) []decl {
	var decls []decl
	annotationLine := -1
	i := 0
	for i < len(lines) {
		raw := lines[i]
		trimmed := strings.TrimSpace(raw)

		if trimmed == "" {
			i++
			continue
		}

		if javaAnnotation.MatchString(trimmed) {
			if annotationLine < 0 {
				annotationLine = i
			}
			i++
			continue
		}

		if javaSkipPat.MatchString(trimmed) {
			annotationLine = -1
			i++
			continue
		}

		var name, kind string
		found := false
		col := 0

		if m := javaClassPat.FindStringSubmatch(trimmed); m != nil {
			name, kind = m[1], "class"
			found = true
		} else if m := javaInnerClassPat.FindStringSubmatch(trimmed); m != nil {
			name, kind = m[2], strings.ToLower(m[1])
			if strings.HasPrefix(kind, "@") {
				kind = "annotation"
			}
			found = true
		} else if n, ok := extractJavaMethod(trimmed); ok {
			name, kind = n, "function"
			found = true
		}

		if m := javaPlainCtor.FindStringSubmatch(trimmed); !found && m != nil {
			name, kind = m[1], "function"
			found = true
		}

		if !found && javaMethodPrefix.MatchString(trimmed) {
			// Constructor: ClassName(args) { ... } with no return type
			if n, ok := extractJavaConstructor(trimmed); ok {
				name, kind = n, "function"
				found = true
			}
		}

		if found {
			declLine := i
			if annotationLine >= 0 {
				declLine = annotationLine
			}

			col = strings.Index(raw, name)
			if col < 0 {
				col = 0
			}

			endLine := declEnd(lines, i)
			decls = append(decls, decl{
				startLine: declLine, endLine: endLine, line: i,
				col: col, name: name, kind: kind,
			})

			i = endLine + 1
			annotationLine = -1
			continue
		}

		annotationLine = -1
		i++
	}
	return decls
}

func extractJavaMethod(trimmed string) (string, bool) {
	if m := javaPlainMethod.FindStringSubmatch(trimmed); m != nil && !javaStatement.MatchString(trimmed) {
		return m[1], true
	}
	if !javaMethodPrefix.MatchString(trimmed) {
		return "", false
	}

	parenIdx := strings.Index(trimmed, "(")
	if parenIdx < 0 {
		return "", false
	}

	if strings.Contains(trimmed, "=") && parenIdx > strings.Index(trimmed, "=") {
		return "", false
	}

	beforeParen := strings.TrimSpace(trimmed[:parenIdx])
	parts := strings.Fields(beforeParen)
	if len(parts) < 2 {
		return "", false
	}

	name := parts[len(parts)-1]

	if !javaIdent.MatchString(name) {
		return "", false
	}

	if javaKeywords[name] {
		return "", false
	}

	if name == strings.ToUpper(name[:1])+name[1:] {
		return "", false
	}

	return name, true
}

func extractJavaConstructor(trimmed string) (string, bool) {
	parenIdx := strings.Index(trimmed, "(")
	if parenIdx < 0 {
		return "", false
	}

	beforeParen := strings.TrimSpace(trimmed[:parenIdx])
	parts := strings.Fields(beforeParen)
	if len(parts) == 0 || strings.Contains(beforeParen, "=") {
		return "", false
	}

	name := parts[len(parts)-1]
	if name[0] < 'A' || name[0] > 'Z' {
		return "", false
	}

	if strings.Contains(trimmed, "void") {
		return "", false
	}

	return name, true
}
