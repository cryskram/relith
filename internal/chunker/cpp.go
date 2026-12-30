package chunker

import (
	"regexp"
	"strings"
)

var (
	// C, C++
	cppClassPat       = regexp.MustCompile(`(?m)^\s*(?:typedef\s+)?(?:class|struct|union|enum\s+class|enum\s+struct)\s+([A-Za-z_]\w*)`)
	cppInterfacePat   = regexp.MustCompile(`(?m)^\s*(?:public\s+)?interface\s+([A-Za-z_]\w*)`)
	cppNamespacePat   = regexp.MustCompile(`(?m)^\s*namespace\s+([A-Za-z_]\w*(?:::\w+)*)`)
	cppFnPat          = regexp.MustCompile(`(?m)^\s*(?:virtual|static|inline|constexpr|extern|template\s*<[^>]*>\s*)?(?:\w+(?:<[^>]*>)?(?:\s*\*+|\s*&)?\s+)+(?:operator\s*)?(?:~)?([A-Za-z_]\w*)\s*\(`)
	cppControlFlowPat = regexp.MustCompile(`^(?:(?:if|for|while|switch|catch|do)\s*\(|(?:else|return|throw|new|delete|goto|await|yield|select|co_await|co_return|co_yield)\b)`)
	cppIfDefPat       = regexp.MustCompile(`^\s*#\s*(?:include|define|if|ifdef|ifndef|endif|pragma|undef|error|warning|line|region|endregion)`)
	cppAccessPat      = regexp.MustCompile(`^\s*(public|private|protected)\s*:`)
	cppAnnotation     = regexp.MustCompile(`^\[.*\]`)
	// C#
	csharpRecordPat   = regexp.MustCompile(`(?m)^\s*(?:public|private|protected|internal|sealed|abstract|readonly|record)?\s*(?:record|record\s+class|record\s+struct)\s+([A-Za-z_]\w*)`)
	csharpEventPat    = regexp.MustCompile(`(?m)^\s*(?:public|private|protected|internal)\s+event\s+\w+\s+([A-Za-z_]\w*)`)
	csharpDelegatePat = regexp.MustCompile(`(?m)^\s*(?:public|private|protected|internal)\s+delegate\s+\w+\s+([A-Za-z_]\w*)\s*\(`)
	// Kotlin
	kotlinFunPat   = regexp.MustCompile(`(?m)^\s*(?:public|private|protected|internal|override|suspend|inline|operator|infix|tailrec|external)?\s*(?:fun\s+([A-Za-z_]\w*))\s*\(`)
	kotlinClassPat = regexp.MustCompile(`(?m)^\s*(?:public|private|protected|internal|abstract|open|sealed|data|value)?\s*(?:class|object|companion\s+object|enum\s+class|sealed\s+class|data\s+class|value\s+class|annotation\s+class)\s+([A-Za-z_]\w*)`)
	kotlinIfPat    = regexp.MustCompile(`(?m)^\s*(?:public|private|protected|internal)?\s*(?:interface|annotation)\s+([A-Za-z_]\w*)`)
	// Swift
	swiftFuncPat  = regexp.MustCompile(`(?m)^\s*(?:public|private|internal|fileprivate|open|static|class|override|mutating|nonmutating|discardableResult)?\s*(?:func\s+([A-Za-z_]\w*))\s*\(`)
	swiftClassPat = regexp.MustCompile(`(?m)^\s*(?:public|private|internal|fileprivate|open|final)?\s*(?:class|struct|enum|protocol|extension)\s+([A-Za-z_]\w*)`)
	// generic skip
	cppUsingPat = regexp.MustCompile(`(?i)^\s*(using\s|import\s)`)
)

func CppChunker(content string) []Chunk {
	return chunkDecls(content, findCppDecls)
}

func findCppDecls(lines []string) []decl {
	var decls []decl
	inTemplate := false
	i := 0
	for i < len(lines) {
		raw := lines[i]
		trimmed := strings.TrimSpace(raw)

		if trimmed == "" {
			i++
			continue
		}

		if cppIfDefPat.MatchString(trimmed) {
			i++
			continue
		}

		if cppAccessPat.MatchString(trimmed) {
			i++
			continue
		}

		if cppAnnotation.MatchString(trimmed) {
			i++
			continue
		}

		if cppUsingPat.MatchString(trimmed) {
			i++
			continue
		}

		if strings.HasPrefix(trimmed, "template") {
			inTemplate = true
			i++
			continue
		}

		var name, kind string
		found := false
		col := 0

		if m := csharpRecordPat.FindStringSubmatch(trimmed); m != nil {
			name, kind = m[1], "record"
			found = true
			col = strings.Index(raw, name)
		} else if m := csharpDelegatePat.FindStringSubmatch(trimmed); m != nil {
			name, kind = m[1], "delegate"
			found = true
			col = strings.Index(raw, name)
		} else if m := csharpEventPat.FindStringSubmatch(trimmed); m != nil {
			name, kind = m[1], "event"
			found = true
			col = strings.Index(raw, name)
		} else if m := kotlinClassPat.FindStringSubmatch(trimmed); m != nil {
			name, kind = m[1], "class"
			found = true
			col = strings.Index(raw, name)
		} else if m := kotlinFunPat.FindStringSubmatch(trimmed); m != nil {
			name, kind = m[1], "function"
			found = true
			col = strings.Index(raw, name)
		} else if m := kotlinIfPat.FindStringSubmatch(trimmed); m != nil {
			name, kind = m[1], "interface"
			found = true
			col = strings.Index(raw, name)
		} else if m := swiftFuncPat.FindStringSubmatch(trimmed); m != nil {
			name, kind = m[1], "function"
			found = true
			col = strings.Index(raw, name)
		} else if m := swiftClassPat.FindStringSubmatch(trimmed); m != nil {
			name, kind = m[1], "class"
			found = true
			col = strings.Index(raw, name)
		} else if m := cppClassPat.FindStringSubmatch(trimmed); m != nil {
			name, kind = m[1], "class"
			found = true
			col = strings.Index(raw, name)
		} else if m := cppInterfacePat.FindStringSubmatch(trimmed); m != nil {
			name, kind = m[1], "interface"
			found = true
			col = strings.Index(raw, name)
		} else if m := cppNamespacePat.FindStringSubmatch(trimmed); m != nil {
			name, kind = m[1], "module"
			found = true
			col = strings.Index(raw, name)
		} else if m := cppFnPat.FindStringSubmatch(trimmed); m != nil && !cppControlFlowPat.MatchString(trimmed) {
			name, kind = m[1], "function"
			found = true
			col = strings.Index(raw, name)
		}

		if found {
			if col < 0 {
				col = 0
			}

			startLine := i
			if inTemplate && i > 0 {
				startLine = i - 1
			}
			endLine := declEnd(lines, i)
			decls = append(decls, decl{
				startLine: startLine, endLine: endLine, line: i,
				col: col, name: name, kind: kind,
			})
			inTemplate = false
			i = endLine + 1
			continue
		}

		inTemplate = false
		i++
	}
	return decls
}
