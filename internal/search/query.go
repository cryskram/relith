package search

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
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
	return `"` + strings.ReplaceAll(term, `"`, `""`) + `"`
}

// Pass is one attempt at finding what a query asks for.
type Pass struct {
	Match   string // FTS5 match expression
	Words   string // the words it looks for
	Partial bool   // it does not require every word that is not a filler word
	Query   string // the query it stands for, if words were corrected
}

// EachPass calls try with one attempt after the other until one says that
// enough was found: first every word, then all but filler words, then any of
// the main words. Uppercase boolean operators, balanced quoted phrases, prefix
// wildcards, unary signs and an `fts:` prefix select FTS5 syntax, which is only
// tried as written, or as plain text if it turns out to be invalid. Code search
// and saved notes share these rules.
func EachPass(query string, try func(Pass) (enough bool, err error)) error {
	return eachPass(query, nil, try)
}

// eachPass also tries the match expression that inside returns for the main
// words, unless it is empty, before it settles for some of the words.
func eachPass(query string, inside func(words []string) (string, error), try func(Pass) (enough bool, err error)) error {
	match := buildMatchQuery(query)
	if match == "" {
		return nil
	}
	enough, err := try(Pass{Match: match, Words: query})
	if err != nil && !isRawQuery(query) {
		if plain := plainMatchQuery(query); plain != match {
			_, err = try(Pass{Match: plain, Words: query})
			return err
		}
	}
	if err != nil || enough || !isPlainQuery(query) {
		return err
	}
	words, all := partialWords(query)
	if len(words) > 0 { // a single word is the same as the whole query
		enough, err := try(Pass{Match: joinWords(words, " AND "), Words: strings.Join(words, " "), Partial: !all})
		if err != nil || enough {
			return err
		}
	}
	if inside != nil {
		main := words
		if len(main) == 0 {
			main = usefulTerms(query)
		}
		match, err := inside(main)
		if err != nil {
			return err
		}
		if match != "" {
			enough, err := try(Pass{Match: match, Words: strings.Join(main, " "), Partial: !all})
			if err != nil || enough {
				return err
			}
		}
	}
	if len(words) > 1 {
		_, err = try(Pass{Match: joinWords(words, " OR "), Words: strings.Join(words, " "), Partial: true})
	}
	return err
}

func buildMatchQuery(input string) string {
	input = strings.TrimSpace(input)
	if isRawQuery(input) {
		return strings.TrimSpace(input[len(rawPrefix):])
	}
	if hasFTS5Operators(input) {
		return input
	}
	return plainMatchQuery(input)
}

func isPlainQuery(input string) bool {
	return !isRawQuery(input) && !hasFTS5Operators(input)
}

// fillerWords carry the grammar of a question, not its subject.
var fillerWords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true,
	"as": true, "at": true, "be": true, "by": true, "can": true, "do": true,
	"does": true, "for": true, "from": true, "how": true, "i": true,
	"if": true, "in": true, "into": true, "is": true, "it": true, "its": true,
	"me": true, "of": true, "on": true, "or": true, "please": true, "show": true,
	"that": true, "the": true, "there": true, "this": true, "to": true, "we": true,
	"what": true, "when": true, "where": true, "which": true, "who": true,
	"why": true, "with": true, "you": true,
}

// maxPartialWords bounds the time for ranking chunks that contain any of the
// words, which grows with the number of words and of chunks they occur in.
const maxPartialWords = 4

// partialWords returns the words worth finding on their own: all but fillers and
// single characters, unless nothing else is left. Of many words it keeps the
// longest, which are usually the rarest, and reports whether these are all. It
// returns none if the query is a single word, which has no parts.
func partialWords(query string) (words []string, complete bool) {
	var all, useful []string
	for _, word := range excerptTerms(query) {
		if strings.Trim(word, "_") == "" || slices.Contains(all, word) {
			continue
		}
		all = append(all, word)
		if !fillerWords[word] && utf8.RuneCountInString(word) > 1 {
			useful = append(useful, word)
		}
	}
	if len(all) < 2 {
		return nil, true
	}
	if len(useful) == 0 {
		useful = all
	}
	slices.SortStableFunc(useful, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	return useful[:min(len(useful), maxPartialWords)], len(useful) <= maxPartialWords
}

func joinWords(words []string, operator string) string {
	parts := make([]string, len(words))
	for i, word := range words {
		parts[i] = escapeFTS5Term(word) + "*"
	}
	return strings.Join(parts, operator)
}

const rawPrefix = "fts:"

func isRawQuery(input string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(input)), rawPrefix)
}

// plainMatchQuery requires every word, prefix-expanded so that plain words also
// match longer identifiers (e.g. "sqlite" matches "sqlite3_init").
func plainMatchQuery(input string) string {
	var parts []string
	for _, term := range strings.Fields(input) {
		parts = append(parts, escapeFTS5Term(term)+"*")
	}
	return strings.Join(parts, " ")
}
