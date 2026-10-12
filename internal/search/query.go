package search

import (
	"strings"
	"unicode"
)

// fts5KeywordOperators are explicit, uppercase FTS5 boolean operators. Requiring
// uppercase distinguishes query syntax from ordinary prose such as "foo and bar".
var fts5KeywordOperators = map[string]bool{
	"AND":  true,
	"OR":   true,
	"NOT":  true,
	"NEAR": true,
}

func hasFTS5Operators(input string) bool {
	for _, tok := range strings.FieldsFunc(input, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	}) {
		if fts5KeywordOperators[tok] {
			return true
		}
	}
	if quotes := strings.Count(input, `"`); quotes > 0 && quotes%2 == 0 {
		return true
	}
	if hasPrefixWildcard(input) || hasUnaryPrefix(input, '-') || hasUnaryPrefix(input, '+') {
		return true
	}
	return false
}

func hasPrefixWildcard(input string) bool {
	for i := 1; i < len(input); i++ {
		if input[i] != '*' {
			continue
		}
		previous := rune(input[i-1])
		nextIsBoundary := i+1 == len(input) || unicode.IsSpace(rune(input[i+1])) || input[i+1] == ')'
		if nextIsBoundary && (unicode.IsLetter(previous) || unicode.IsDigit(previous) || previous == '_' || previous == '"') {
			return true
		}
	}
	return false
}

func hasUnaryPrefix(input string, operator byte) bool {
	for i := 0; i+1 < len(input); i++ {
		if input[i] != operator {
			continue
		}
		if i == 0 || unicode.IsSpace(rune(input[i-1])) {
			if !unicode.IsSpace(rune(input[i+1])) {
				return true
			}
		}
	}
	return false
}

func escapeFTS5Term(term string) string {
	escaped := strings.NewReplacer(
		`"`, `""`,
		`(`, `(`,
		`)`, `)`,
	).Replace(term)
	return `"` + escaped + `"`
}

// BuildMatchQuery prepares plain-language input for FTS5. Uppercase boolean
// operators, balanced quoted phrases, prefix wildcards, unary signs, and an
// explicit `fts:` prefix select raw FTS syntax; ordinary code punctuation is
// escaped as plain text. It is shared with other local full-text indexes.
func BuildMatchQuery(input string) string {
	return buildMatchQuery(input)
}

func buildMatchQuery(input string) string {
	input = strings.TrimSpace(input)
	if input == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(input), "fts:") {
		return strings.TrimSpace(input[4:])
	}

	if hasFTS5Operators(input) {
		return input
	}

	terms := strings.Fields(input)
	if len(terms) == 0 {
		return ""
	}

	// No operators: every term is an FTS5 AND term, prefix-expanded so that
	// plain words also match longer identifiers (e.g. "sqlite" matches
	// "sqlite3_init").
	var parts []string
	for _, t := range terms {
		parts = append(parts, escapeFTS5Term(t)+"*")
	}
	return strings.Join(parts, " ")
}
