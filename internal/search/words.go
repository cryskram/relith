package search

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// dictionary holds the words people can have meant: those in the names, paths
// and documentation that are indexed. All are in lower case.
type dictionary struct {
	words   map[string]int      // how often names and documents use them
	joined  map[string]int      // the same for names of several words, such as getusername
	inside  map[string][]string // names by a word inside them that they do not start with
	symbols []string            // names of symbols as they are written, most used first
	loaded  time.Time
}

const (
	// dictionaryAge is how long a dictionary is used. It may miss new words, but
	// those are found without it.
	dictionaryAge = 10 * time.Minute
	// maxInside bounds how many names a word stands for.
	maxInside = 40
	// maxWordRunes leaves out names nobody types.
	maxWordRunes = 60
)

// dictionary reads the words of the index, which takes a few hundred
// milliseconds. It is only needed if a search finds too little.
func (s *Searcher) dictionary(ctx context.Context) (*dictionary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.known != nil && time.Since(s.known.loaded) < dictionaryAge {
		return s.known, nil
	}
	d := &dictionary{words: map[string]int{}, joined: map[string]int{}, inside: map[string][]string{}, loaded: time.Now()}
	uses, symbols := map[string]int{}, map[string]bool{}
	for _, source := range []struct {
		query string
		add   func(text string, n int)
	}{
		{`SELECT name, COUNT(*) FROM symbols GROUP BY name`, func(name string, n int) { uses[name] += n; symbols[name] = true }},
		{`SELECT name, COUNT(*) FROM refs GROUP BY name`, func(name string, n int) { uses[name] += n }},
		{`SELECT path, 1 FROM documents`, d.addText},
		{`SELECT c.content, 1 FROM documents d JOIN chunks c ON c.doc_id = d.id WHERE d.language IN ('Markdown', 'YAML')`, d.addText},
	} {
		if err := s.eachText(ctx, source.query, source.add); err != nil {
			return nil, fmt.Errorf("read words: %w", err)
		}
	}
	names := make([]string, 0, len(uses))
	for name, n := range uses {
		if utf8.RuneCountInString(name) <= maxWordRunes {
			names = append(names, name)
			d.addText(name, n)
		}
	}
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(cmp.Compare(uses[b], uses[a]), strings.Compare(a, b)) })
	for _, name := range names {
		if symbols[name] {
			d.symbols = append(d.symbols, name)
		}
		for _, token := range tokens(name) {
			lower := strings.ToLower(token)
			for i, part := range parts(token) {
				if list := d.inside[part]; i > 0 && len(list) < maxInside && !slices.Contains(list, lower) {
					d.inside[part] = append(list, lower)
				}
			}
		}
	}
	s.known = d
	return d, nil
}

func (s *Searcher) eachText(ctx context.Context, query string, add func(string, int)) error {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var text string
		var n int
		if err := rows.Scan(&text, &n); err != nil {
			return err
		}
		add(text, n)
	}
	return rows.Err()
}

func (d *dictionary) addText(text string, n int) {
	for _, token := range tokens(text) {
		words := parts(token)
		if len(words) > 1 {
			d.joined[strings.ToLower(token)] += n
		}
		for _, word := range words {
			d.words[word] += n
		}
	}
}

func (d *dictionary) has(word string) bool { return d.words[word] > 0 || d.joined[word] > 0 }

// tokens cuts text where the full-text index does.
func tokens(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// parts returns the words that a token in camel case consists of.
func parts(token string) []string {
	var found []string
	runes := []rune(token)
	start := 0
	for i := 1; i <= len(runes); i++ {
		if i < len(runes) && (!unicode.IsUpper(runes[i]) ||
			unicode.IsUpper(runes[i-1]) && (i+1 == len(runes) || !unicode.IsLower(runes[i+1]))) {
			continue
		}
		found = append(found, strings.ToLower(string(runes[start:i])))
		start = i
	}
	return found
}

// maxEdits is how many typing errors a word of n letters may have. Short words
// have too many neighbours.
func maxEdits(n int) int {
	switch {
	case n < 4:
		return 0
	case n < 10:
		return 1
	case n < 16:
		return 2
	}
	return 3
}

// distance counts the letters to add, remove, replace or swap with the next one
// to turn a into b, or returns limit+1 if there are more than limit.
func distance(a, b []rune, limit int) int {
	if max(len(a)-len(b), len(b)-len(a)) > limit {
		return limit + 1
	}
	var rows [3][maxWordRunes*2 + 1]int
	if len(b) >= len(rows[0]) {
		return limit + 1
	}
	before, last, row := &rows[0], &rows[1], &rows[2]
	for j := range len(b) + 1 {
		last[j] = j
	}
	for i := range a {
		row[0] = i + 1
		least := row[0]
		for j := range b {
			change := 1
			if a[i] == b[j] {
				change = 0
			}
			n := min(last[j]+change, last[j+1]+1, row[j]+1)
			if i > 0 && j > 0 && a[i] == b[j-1] && a[i-1] == b[j] {
				n = min(n, before[j-1]+1)
			}
			row[j+1] = n
			least = min(least, n)
		}
		if least > limit {
			return limit + 1
		}
		before, last, row = last, row, before
	}
	return min(last[len(b)], limit+1)
}

// meant returns what a word that is not in the index probably stands for: a word
// with one typing error, two words written as one, or a word with more errors.
func (d *dictionary) meant(word string) string {
	near, edits := d.nearest(word, 0)
	if edits == 1 {
		return near
	}
	best := 0
	split := ""
	for i := range word {
		if i < 3 || len(word)-i < 3 {
			continue
		}
		if uses := min(d.words[word[:i]], d.words[word[i:]]); uses > best {
			best, split = uses, word[:i]+" "+word[i:]
		}
	}
	return cmp.Or(split, near)
}

// nearest returns the word that differs least from the given one, and by how
// many typing errors, among those used more than a number of times. The first
// letter is seldom wrong, so it has to be the same. Of several it takes the one
// used most, and rather a word than a name of several words.
func (d *dictionary) nearest(word string, moreThan int) (near string, edits int) {
	runes := []rune(word)
	edits = maxEdits(len(runes))
	if edits == 0 {
		return "", 0
	}
	for _, known := range []map[string]int{d.words, d.joined} {
		best := math.MaxInt // none of the second kind replaces an equally close one of the first
		if near == "" {
			best = 0
		}
		for other, uses := range known {
			if uses <= moreThan || other == word || max(len(other)-len(word), len(word)-len(other)) > 2*edits {
				continue
			}
			letters := []rune(other)
			if letters[0] != runes[0] {
				continue
			}
			n := distance(runes, letters, edits)
			if n < edits || n == edits && (uses > best || uses == best && other < near) {
				near, edits, best = other, n, uses
			}
		}
	}
	return near, edits
}

// respell passes the words of a query that can be misspelled to fix and puts in
// what it returns, unless that is empty. Other text stays as it is.
func respell(query string, fix func(word string) string) string {
	var sb strings.Builder
	for query != "" {
		n := strings.IndexFunc(query, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		if n < 0 {
			n = len(query)
		}
		if n == 0 {
			_, n = utf8.DecodeRuneInString(query)
			sb.WriteString(query[:n])
		} else {
			word := strings.ToLower(query[:n])
			fixed := ""
			if !fillerWords[word] && maxEdits(utf8.RuneCountInString(word)) > 0 && !strings.ContainsFunc(word, unicode.IsDigit) {
				fixed = fix(word)
			}
			sb.WriteString(cmp.Or(fixed, query[:n]))
		}
		query = query[n:]
	}
	return sb.String()
}

// occurs counts the chunks with words that start with the given one, up to limit.
func (s *Searcher) occurs(ctx context.Context, word string, limit int) (n int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT 1 FROM chunks_fts WHERE chunks_fts MATCH ? LIMIT ?)`,
		escapeFTS5Term(word)+"*", limit).Scan(&n)
	return n, err
}

// Count returns how often a word is found, or limit if that is less.
type Count func(ctx context.Context, word string, limit int) (int, error)

// Correct replaces the words of a plain query that are found nowhere by what was
// probably meant. Without a count, words are looked up in the full-text index,
// which knows them by their stem.
func (s *Searcher) Correct(ctx context.Context, query string, count Count) (corrected string, err error) {
	stems := count == nil
	if stems {
		count = s.occurs
	}
	corrected = respell(query, func(word string) string {
		n, failed := count(ctx, word, 1)
		if failed != nil || n > 0 {
			return ""
		}
		d, failed := s.dictionary(ctx)
		if failed != nil {
			err = failed
			return ""
		}
		if d.has(word) || stems && d.has(strings.TrimSuffix(word, "s")) {
			return ""
		}
		return d.meant(word)
	})
	return corrected, err
}

const (
	// rare is the number of chunks below which a word may be a typing error that
	// somebody else made as well.
	rare = 10
	// farMore is how many times as many chunks the right word has then.
	farMore = 10
)

// Suggest returns query with its rare words replaced by similar ones that are
// far more common, or "" if there are none. See Correct for count.
func (s *Searcher) Suggest(ctx context.Context, query string, count Count) string {
	if !isPlainQuery(query) {
		return ""
	}
	if count == nil {
		count = s.occurs
	}
	suggested := respell(query, func(word string) string {
		n, err := count(ctx, word, rare)
		if err != nil || n == 0 || n >= rare {
			return ""
		}
		d, err := s.dictionary(ctx)
		if err != nil {
			return ""
		}
		near, _ := d.nearest(word, d.words[word]+d.joined[word])
		if near == "" {
			return ""
		}
		if common, err := count(ctx, near, farMore*n); err != nil || common < farMore*n {
			return ""
		}
		return near
	})
	if suggested == query {
		return ""
	}
	return suggested
}

// matchInside requires every word, also in the middle of a name: the full-text
// index knows getUserName as one word. It returns "" if no name has one inside.
func (d *dictionary) matchInside(words []string) string {
	found := false
	groups := make([]string, len(words))
	for i, word := range words {
		options := []string{escapeFTS5Term(word) + "*"}
		names := d.inside[word]
		if len(names) == 0 {
			names = d.inside[strings.TrimSuffix(word, "s")]
		}
		for _, name := range names {
			found = true
			options = append(options, escapeFTS5Term(name))
		}
		groups[i] = "(" + strings.Join(options, " OR ") + ")"
	}
	if !found {
		return ""
	}
	return strings.Join(groups, " AND ")
}

const maxNearNames = 10

// NearNames returns symbols that somebody may have meant by a name that does not
// exist: the same words written differently, with typing errors, or in another
// order, the most likely first.
func (s *Searcher) NearNames(ctx context.Context, name string) []string {
	d, err := s.dictionary(ctx)
	if err != nil {
		s.logger.Warn("find similar names", "err", err)
		return nil
	}
	wanted, words := flat(name)
	type match struct {
		name  string
		score int
	}
	var found []match
	edits := maxEdits(len(wanted))
	for _, symbol := range d.symbols {
		letters, own := flat(symbol)
		score := distance(wanted, letters, edits)
		if score > edits {
			if len(words) < 2 || len(own) > len(words)+2 || slices.ContainsFunc(words, func(w string) bool { return !slices.Contains(own, w) }) {
				continue
			}
			score = edits + 1 + len(own) - len(words)
		}
		found = append(found, match{symbol, score})
	}
	slices.SortStableFunc(found, func(a, b match) int { return cmp.Compare(a.score, b.score) })
	var names []string
	for _, m := range found[:min(len(found), maxNearNames)] {
		names = append(names, m.name)
	}
	return names
}

// flat returns the letters of a name without separators and case, and its words.
func flat(name string) ([]rune, []string) {
	var words []string
	for _, token := range tokens(name) {
		words = append(words, parts(token)...)
	}
	return []rune(strings.Join(words, "")), words
}

// Nearest returns the option that differs from text by a few typing errors or
// letter case, or "" if there is none or several are equally close.
func Nearest(text string, options []string) string {
	wanted := []rune(strings.ToLower(text))
	best, near := math.MaxInt, ""
	limit := maxEdits(len(wanted))
	for _, option := range options {
		n := distance(wanted, []rune(strings.ToLower(option)), limit)
		switch {
		case n > limit || n > best:
		case n == best:
			near = ""
		default:
			best, near = n, option
		}
	}
	return near
}
