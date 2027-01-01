package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cryskram/relith/internal/git"
	"github.com/cryskram/relith/internal/indexer"
	"github.com/cryskram/relith/internal/search"
)

// The dashboard draws every line of code. From afar it needs only the shape of
// the text, its ink: one byte for a cell of two lines by a sixteenth of the
// width of a column.
const (
	wallColumns = 100  // characters drawn of a line
	wallCells   = 16   // cells across
	wallLines   = 5000 // lines drawn of a file
	maxFileSize = 10 << 20
)

// wall keeps what is slow to compute: the ink of files, by content, and the
// history of repositories, by commit.
type wall struct {
	mu      sync.Mutex
	ink     map[int64]fileInk
	history map[int64]repoHistory
}

type fileInk struct {
	hash  string
	lines int
	cells []byte
}

type repoHistory struct {
	head  string
	times map[string][]int64
}

// drawInk returns how many lines of a file are drawn, and their ink.
func drawInk(content string) (lines int, cells []byte) {
	for line := range strings.Lines(content) {
		if lines == wallLines {
			break
		}
		if lines%2 == 0 {
			cells = append(cells, make([]byte, wallCells)...)
		}
		row := cells[len(cells)-wallCells:]
		strength := 30
		text := strings.TrimLeft(line, " \t")
		for _, comment := range []string{"//", "#", "*", "/*", "<!--", "--"} {
			if strings.HasPrefix(text, comment) {
				strength = 13
			}
		}
		column := 0
		for _, r := range line {
			if column >= wallColumns {
				break
			}
			switch r {
			case '\t':
				column += 4
				continue
			case ' ', '\r', '\n':
			default:
				cell := &row[column*wallCells/wallColumns]
				*cell = byte(min(255, int(*cell)+strength))
			}
			column++
		}
		lines++
	}
	return lines, cells
}

type wallRepo struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Status string `json:"status"`
}

// wallFile is [id, position of the repository, path, language, lines, times,
// hash].
// Arrays rather than objects: there are tens of thousands.
type wallFile [7]any

// drawWall returns all files, or those named by the files parameter: the length of
// a JSON header, the header, then the ink of the files in the same order.
func (h *handlers) drawWall(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	only := map[int64]bool{}
	for _, id := range strings.FieldsFunc(r.URL.Query().Get("files"), func(c rune) bool { return c == ',' }) {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid file id: "+id)
			return
		}
		only[n] = true
	}
	repos, files, err := h.indexedFiles(ctx, only)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list files: "+err.Error())
		return
	}

	inks := make([]fileInk, len(files))
	times := make([]map[string][]int64, len(repos))
	dirty := make([]map[string]bool, len(repos))
	shown := make([]bool, len(repos))
	for _, f := range files {
		shown[f.repo] = true
	}
	h.wall.mu.Lock()
	parallel(len(files), func(i int) {
		f := files[i]
		if known := h.wall.ink[f.id]; known.hash == f.hash {
			inks[i] = known
			return
		}
		// A file may be away for a moment, during a checkout for example. It has
		// no lines and no hash then, so that it is read again.
		content, err := indexer.ReadFileContent(filepath.Join(repos[f.repo].Path, f.path), maxFileSize)
		if err != nil {
			return
		}
		inks[i].hash = f.hash
		inks[i].lines, inks[i].cells = drawInk(content)
	})
	parallel(len(repos), func(i int) {
		if !shown[i] {
			return
		}
		// Without git, the time of the file is all there is.
		head, err := git.Head(ctx, repos[i].Path)
		if err != nil {
			return
		}
		times[i] = h.wall.history[repos[i].ID].times
		if h.wall.history[repos[i].ID].head != head {
			times[i], _ = git.ChangeTimes(ctx, repos[i].Path)
		}
		dirty[i], _ = git.ModifiedFiles(ctx, repos[i].Path)
		repos[i].head = head
	})
	if ctx.Err() != nil {
		h.wall.mu.Unlock()
		return // incomplete
	}
	if len(only) == 0 {
		h.wall.ink = make(map[int64]fileInk, len(files)) // forgets deleted files
		h.wall.history = map[int64]repoHistory{}
	}
	header := struct {
		Repos []wallRepo `json:"repos"`
		Files []wallFile `json:"files"`
	}{make([]wallRepo, len(repos)), make([]wallFile, len(files))}
	for i, repo := range repos {
		header.Repos[i] = repo.wallRepo
		if shown[i] {
			h.wall.history[repo.ID] = repoHistory{repo.head, times[i]}
		}
	}
	for i, f := range files {
		h.wall.ink[f.id] = inks[i]
		changed := times[f.repo][f.path]
		if len(changed) == 0 || dirty[f.repo][f.path] {
			changed = append([]int64{f.modified}, changed...)
		}
		header.Files[i] = wallFile{f.id, f.repo, f.path, f.language, inks[i].lines, changed, inks[i].hash}
	}
	h.wall.mu.Unlock()

	body, err := json.Marshal(header)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "encode: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_ = binary.Write(w, binary.LittleEndian, uint32(len(body)))
	_, _ = w.Write(body)
	for _, ink := range inks {
		_, _ = w.Write(ink.cells)
	}
}

type indexedRepo struct {
	wallRepo
	head string
}

type indexedFile struct {
	id             int64
	repo           int // position
	path, language string
	hash           string
	modified       int64
}

// indexedFiles lists files by repository and path, all if only is empty.
func (h *handlers) indexedFiles(ctx context.Context, only map[int64]bool) ([]indexedRepo, []indexedFile, error) {
	list, err := h.queries.ListRepos(ctx)
	if err != nil {
		return nil, nil, err
	}
	repos := make([]indexedRepo, len(list))
	position := map[int64]int{}
	for i, repo := range list {
		repos[i].wallRepo = wallRepo{repo.ID, repo.Name, repo.Path, repo.Status}
		position[repo.ID] = i
	}
	rows, err := h.queries.ListFiles(ctx)
	if err != nil {
		return nil, nil, err
	}
	files := make([]indexedFile, 0, len(rows))
	for _, row := range rows {
		// A repository may have been added between the two queries.
		if repo, ok := position[row.RepoID]; ok && (len(only) == 0 || only[row.ID]) {
			files = append(files, indexedFile{row.ID, repo, row.Path, row.Language, row.Hash, row.ModTime.Unix()})
		}
	}
	return repos, files, nil
}

// parallel calls do for every number below n, some at a time.
func parallel(n int, do func(i int)) {
	next := make(chan int)
	var wg sync.WaitGroup
	for range max(2, runtime.GOMAXPROCS(0)/2) {
		wg.Go(func() {
			for i := range next {
				do(i)
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}

// changes tells which files were indexed since shortly before a time that an
// earlier answer gave, and how many there are, which shows whether some were deleted. It reads
// the database, so it also knows what other processes have indexed.
func (h *handlers) changes(w http.ResponseWriter, r *http.Request) {
	since := r.URL.Query().Get("since")
	if _, err := time.Parse(time.DateTime, since); since != "" && err != nil {
		writeError(w, http.StatusBadRequest, "since must be a time from an earlier answer")
		return
	}
	var answer struct {
		Time  string   `json:"time"`
		Files int64    `json:"files"`
		Repos int64    `json:"repos"`
		New   [][3]any `json:"new"` // [id, hash, path]
	}
	answer.New = [][3]any{}
	err := h.database.QueryRowContext(r.Context(),
		`SELECT strftime('%Y-%m-%d %H:%M:%S', 'now'), (SELECT COUNT(*) FROM documents), (SELECT COUNT(*) FROM repositories)`).
		Scan(&answer.Time, &answer.Files, &answer.Repos)
	if err == nil && since != "" {
		err = h.changedFiles(r.Context(), since, &answer.New)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "changes: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

func (h *handlers) changedFiles(ctx context.Context, since string, files *[][3]any) error {
	// A file gets its time when it is written, but others see it only when the
	// transaction ends, so a minute is repeated. Hashes tell what is known.
	rows, err := h.database.QueryContext(ctx, `SELECT id, hash, path FROM documents WHERE updated_at >= datetime(?, '-60 seconds')`, since)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var hash, path string
		if err := rows.Scan(&id, &hash, &path); err != nil {
			return err
		}
		*files = append(*files, [3]any{id, hash, path})
	}
	return rows.Err()
}

const (
	maxLineHits = 60000
	fewLines    = 10 // so few may have a typing error themselves
)

// lines finds every line that contains the text, in any case. If there is none,
// it corrects misspelled words and finds the lines with any of the words, in files
// that have them all. It reads the files, because the full-text index only knows
// how words begin.
func (h *handlers) lines(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	text := strings.ToLower(r.URL.Query().Get("q"))
	if len(text) < 2 {
		writeError(w, http.StatusBadRequest, "q must have at least two characters")
		return
	}
	repos, files, err := h.indexedFiles(ctx, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list files: "+err.Error())
		return
	}
	words, instead, suggestion := []string{text}, "", ""
	total, hits := findLines(ctx, repos, files, words)
	counts := map[string]int{text: total}
	count := func(ctx context.Context, word string, _ int) (int, error) {
		if _, ok := counts[word]; !ok {
			counts[word], _ = findLines(ctx, repos, files, []string{word})
		}
		return counts[word], nil
	}
	switch {
	case total == 0:
		corrected, err := h.searcher.Correct(ctx, text, count)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "correct: "+err.Error())
			return
		}
		if corrected != text {
			instead = corrected
		}
		// Single characters would light up everything.
		main := slices.DeleteFunc(search.MainWords(corrected), func(word string) bool { return len(word) < 2 })
		if len(main) > 0 && !slices.Equal(main, words) {
			words = main
			total, hits = findLines(ctx, repos, files, words)
		}
	case total < fewLines:
		suggestion = h.searcher.Suggest(ctx, text, count)
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "hits": hits, "words": words, "instead": instead, "suggestion": suggestion})
}

// findLines returns the lines with any of the words as file and line, counted
// from 0, in files that contain all of them.
func findLines(ctx context.Context, repos []indexedRepo, files []indexedFile, words []string) (total int, hits [][2]int64) {
	found := make([][]int, len(files))
	parallel(len(files), func(i int) {
		if ctx.Err() != nil {
			return
		}
		raw, err := indexer.ReadFileContent(filepath.Join(repos[files[i].repo].Path, files[i].path), maxFileSize)
		if err != nil {
			return
		}
		content := lower([]byte(raw))
		var all []int
		for _, word := range words {
			lines := linesWith(content, []byte(word))
			if len(lines) == 0 {
				return
			}
			all = append(all, lines...)
		}
		slices.Sort(all)
		found[i] = slices.Compact(all)
	})
	hits = [][2]int64{}
	for i, lines := range found {
		total += len(lines)
		for _, line := range lines[:min(len(lines), maxLineHits-len(hits))] {
			hits = append(hits, [2]int64{files[i].id, int64(line)})
		}
	}
	return total, hits
}

// lower changes A to Z in place. Other letters keep their case: bytes.ToLower
// takes most of the time of a search.
func lower(text []byte) []byte {
	for i, c := range text {
		if 'A' <= c && c <= 'Z' {
			text[i] = c + 'a' - 'A'
		}
	}
	return text
}

func linesWith(content, text []byte) []int {
	var lines []int
	line := 0
	for {
		at := bytes.Index(content, text)
		if at < 0 {
			return lines
		}
		line += bytes.Count(content[:at], []byte("\n"))
		lines = append(lines, line)
		end := bytes.IndexByte(content[at:], '\n')
		if end < 0 {
			return lines
		}
		content = content[at+end+1:]
		line++
	}
}

// connections returns the links between repositories as [file, line, file, line,
// name]: what the first uses, the second provides.
func (h *handlers) connections(w http.ResponseWriter, r *http.Request) {
	links, err := indexer.CrossLinks(r.Context(), h.database)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "connections: "+err.Error())
		return
	}
	result := make([][5]any, len(links))
	for i, l := range links {
		result[i] = [5]any{l.From.DocID, l.From.Line, l.To.DocID, l.To.Line, strings.TrimSpace(l.To.Method + " " + l.To.Name)}
	}
	writeJSON(w, http.StatusOK, result)
}
