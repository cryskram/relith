package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/cryskram/relith/internal/db"
	"github.com/cryskram/relith/internal/indexer"
	"github.com/cryskram/relith/internal/reasoning"
	"github.com/cryskram/relith/internal/search"
)

type handlers struct {
	database *sql.DB
	queries  *db.Queries
	indexer  *indexer.Indexer
	searcher *search.Searcher
	reasoner *reasoning.Engine
}

func (h *handlers) reason(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("q")
	repo := r.URL.Query().Get("repo")
	maxResults, _ := strconv.Atoi(r.URL.Query().Get("max_results"))
	bundle, err := h.reasoner.Trace(r.Context(), reasoning.TraceRequest{Query: query, RepoName: repo, MaxResults: maxResults})
	if err != nil {
		writeError(w, http.StatusBadRequest, "reason: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, bundle)
}

func (h *handlers) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *handlers) stats(w http.ResponseWriter, r *http.Request) {
	stats, err := h.queries.GetStats(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "stats: "+err.Error())
		return
	}

	const mb = 1024 * 1024
	writeJSON(w, http.StatusOK, struct {
		db.GetStatsRow
		RawMB   float64 `json:"raw_mb"`
		ChunkMB float64 `json:"chunk_mb"`
	}{stats, float64(stats.TotalRawBytes) / mb, float64(stats.TotalChunkBytes) / mb})
}

func (h *handlers) listRepos(w http.ResponseWriter, r *http.Request) {
	repos, err := h.queries.ListRepos(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list repos: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, repos)
}

func (h *handlers) createRepo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path      string `json:"path"`
		Name      string `json:"name"`
		RemoteURL string `json:"remote_url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if req.Path == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if info, err := os.Stat(req.Path); err != nil || !info.IsDir() || !filepath.IsAbs(req.Path) {
		writeError(w, http.StatusBadRequest, "path must be an existing absolute directory: "+req.Path)
		return
	}

	repo, err := h.queries.CreateRepo(r.Context(), db.CreateRepoParams{
		Path:      filepath.Clean(req.Path),
		Name:      req.Name,
		RemoteUrl: sql.NullString{String: req.RemoteURL, Valid: req.RemoteURL != ""},
	})
	if err != nil {
		writeError(w, http.StatusConflict, "create repo: "+err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, repo)
}

func (h *handlers) getRepo(w http.ResponseWriter, r *http.Request) {
	if repo, ok := h.repo(w, r); ok {
		writeJSON(w, http.StatusOK, repo)
	}
}

// repo loads the repository named by the id in the URL, or writes the error.
func (h *handlers) repo(w http.ResponseWriter, r *http.Request) (db.Repository, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid repo id")
		return db.Repository{}, false
	}
	repo, err := h.queries.GetRepo(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "repo not found")
		return repo, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "get repo: "+err.Error())
		return repo, false
	}
	return repo, true
}

func (h *handlers) deleteRepo(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid repo id")
		return
	}
	if err := indexer.DeleteRepoWithData(r.Context(), h.database, id); err != nil {
		writeError(w, http.StatusInternalServerError, "delete repo: "+err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handlers) indexRepo(w http.ResponseWriter, r *http.Request) {
	repo, ok := h.repo(w, r)
	if !ok {
		return
	}

	result, err := h.indexer.IndexRepo(r.Context(), repo.Path, repo.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "index: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"files_indexed": result.FilesIndexed,
		"files_skipped": result.FilesSkipped,
		"files_error":   result.FilesError,
		"total_chunks":  result.TotalChunks,
		"elapsed":       result.Elapsed.String(),
	})
}

func (h *handlers) content(w http.ResponseWriter, r *http.Request) {
	repoName := r.URL.Query().Get("repo")
	if repoName == "" || r.URL.Query().Get("path") == "" {
		writeError(w, http.StatusBadRequest, "repo and path query params are required")
		return
	}
	repos, err := h.queries.ListRepos(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list repos: "+err.Error())
		return
	}
	i := slices.IndexFunc(repos, func(repo db.Repository) bool { return repo.Name == repoName })
	if i < 0 {
		writeError(w, http.StatusNotFound, "repo not found: "+repoName)
		return
	}
	if doc, ok := h.document(w, r, repos[i].ID); ok {
		serveFile(w, repos[i], doc)
	}
}

func (h *handlers) repoContent(w http.ResponseWriter, r *http.Request) {
	repo, ok := h.repo(w, r)
	if !ok {
		return
	}
	if doc, ok := h.document(w, r, repo.ID); ok {
		serveFile(w, repo, doc)
	}
}

// document loads the indexed file named by the path parameter. Only paths in
// the index are served, so a request cannot reach other files.
func (h *handlers) document(w http.ResponseWriter, r *http.Request, repoID int64) (db.Document, bool) {
	path := r.URL.Query().Get("path")
	doc, err := h.queries.GetDocumentByPath(r.Context(), db.GetDocumentByPathParams{RepoID: repoID, Path: path})
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "file not found: "+path)
		return doc, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "get document: "+err.Error())
		return doc, false
	}
	return doc, true
}

func serveFile(w http.ResponseWriter, repo db.Repository, doc db.Document) {
	content, err := indexer.ReadFileContent(filepath.Join(repo.Path, doc.Path), 10*1024*1024)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read file: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(content))
}

type language struct {
	Name  string `json:"name"` // empty for files in no known language
	Files int64  `json:"files"`
	Bytes int64  `json:"bytes"`
}

type repoOverview struct {
	ID            int64      `json:"id"`
	Name          string     `json:"name"`
	Path          string     `json:"path"`
	Status        string     `json:"status"`
	LastIndexedAt *time.Time `json:"last_indexed_at"`
	Languages     []language `json:"languages"`
}

// overview returns what the dashboard draws: every repository with its
// languages, largest first.
func (h *handlers) overview(w http.ResponseWriter, r *http.Request) {
	repos, err := h.queries.ListRepos(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list repos: "+err.Error())
		return
	}
	rows, err := h.queries.ListRepoLanguages(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list languages: "+err.Error())
		return
	}
	languages := map[int64][]language{}
	for _, row := range rows {
		languages[row.RepoID] = append(languages[row.RepoID], language{row.Name, row.Files, row.Bytes})
	}
	result := make([]repoOverview, len(repos))
	for i, repo := range repos {
		result[i] = repoOverview{
			ID: repo.ID, Name: repo.Name, Path: repo.Path, Status: repo.Status,
			Languages: append([]language{}, languages[repo.ID]...),
		}
		if repo.LastIndexedAt.Valid {
			result[i].LastIndexedAt = &repo.LastIndexedAt.Time
		}
	}
	writeJSON(w, http.StatusOK, result)
}

// files returns every indexed file as [path, language, bytes, link], by
// repository id. link is the position of the file it is linked to most, or -1.
// Arrays rather than objects: the dashboard loads all of them at once.
func (h *handlers) files(w http.ResponseWriter, r *http.Request) {
	rows, err := h.queries.ListFiles(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list files: "+err.Error())
		return
	}
	links, err := h.queries.ListStrongestLinks(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list links: "+err.Error())
		return
	}
	files := map[int64][][4]any{}
	position := make(map[int64]int, len(rows))
	repoOf := make(map[int64]int64, len(rows))
	for _, row := range rows {
		position[row.ID] = len(files[row.RepoID])
		repoOf[row.ID] = row.RepoID
		files[row.RepoID] = append(files[row.RepoID], [4]any{row.Path, row.Language, row.Size, -1})
	}
	for _, link := range links {
		// The index may have changed between the two queries.
		repoID, ok := repoOf[link.SourceDocID]
		if target, known := position[link.TargetDocID]; ok && known {
			files[repoID][position[link.SourceDocID]][3] = target
		}
	}
	writeJSON(w, http.StatusOK, files)
}

func (h *handlers) hubs(w http.ResponseWriter, r *http.Request) {
	repo, ok := h.repo(w, r)
	if !ok {
		return
	}
	rows, err := h.queries.GetHubFiles(r.Context(), db.GetHubFilesParams{RepoID: repo.ID, MaxResults: 12})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "hub files: "+err.Error())
		return
	}
	type hub struct {
		Path  string `json:"path"`
		Links int64  `json:"links"`
	}
	result := make([]hub, len(rows))
	for i, row := range rows {
		result[i] = hub{row.Path, row.EdgeCount}
	}
	writeJSON(w, http.StatusOK, result)
}

// links returns the files one file uses and the files that use it.
func (h *handlers) links(w http.ResponseWriter, r *http.Request) {
	repo, ok := h.repo(w, r)
	if !ok {
		return
	}
	doc, ok := h.document(w, r, repo.ID)
	if !ok {
		return
	}
	rows, err := h.queries.GetDocumentNeighbors(r.Context(), db.GetDocumentNeighborsParams{DocID: doc.ID, MaxResults: 200})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "file links: "+err.Error())
		return
	}
	type link struct {
		Path string `json:"path"`
		Kind string `json:"kind"`
	}
	uses, usedBy := []link{}, []link{}
	for _, row := range rows {
		if row.SourceID == doc.ID {
			uses = append(uses, link{row.TargetPath, row.Kind})
		} else {
			usedBy = append(usedBy, link{row.SourcePath, row.Kind})
		}
	}
	writeJSON(w, http.StatusOK, map[string][]link{"uses": uses, "usedBy": usedBy})
}

func (h *handlers) search(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("q")
	if query == "" {
		writeError(w, http.StatusBadRequest, "query parameter 'q' is required")
		return
	}

	limitStr := r.URL.Query().Get("limit")
	limit := 0
	if limitStr != "" {
		limit, _ = strconv.Atoi(limitStr)
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	results, err := h.searcher.SearchWithFilters(ctx, query, limit, search.Filters{
		RepoName:   r.URL.Query().Get("repo"),
		Language:   r.URL.Query().Get("language"),
		PathPrefix: r.URL.Query().Get("path"),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "search: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, results)
}
