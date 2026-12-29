package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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

func (h *handlers) graph(w http.ResponseWriter, r *http.Request) {
	repoName := r.URL.Query().Get("repo")

	repos, err := h.queries.ListRepos(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list repos: "+err.Error())
		return
	}

	if repoName != "" {
		repos = slices.DeleteFunc(repos, func(repo db.Repository) bool { return repo.Name != repoName })
		if len(repos) == 0 {
			writeError(w, http.StatusNotFound, "repo not found: "+repoName)
			return
		}
	}

	nodes, edges, err := h.buildGraph(r.Context(), repos)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "graph: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nodes": nodes,
		"edges": edges,
	})
}

type graphNode struct {
	ID     int64  `json:"id"`
	Label  string `json:"label"`
	Path   string `json:"path"`
	Group  string `json:"group"`
	RepoID int64  `json:"repo_id"`
	Size   int    `json:"size"`
}

type graphEdge struct {
	Source int64 `json:"source"`
	Target int64 `json:"target"`
	Weight int64 `json:"weight"`
}

// maxGraphFiles keeps the browser's force layout responsive.
const maxGraphFiles = 300

// buildGraph returns the best-connected files, each linked to a node for its
// repository. Repository nodes use negative ids.
func (h *handlers) buildGraph(ctx context.Context, repos []db.Repository) ([]graphNode, []graphEdge, error) {
	edgesByRepo := map[int64][]db.GetGraphEdgesFromTableRow{}
	degree := map[int64]int{}
	for _, repo := range repos {
		edges, err := h.queries.GetGraphEdgesFromTable(ctx, repo.ID)
		if err != nil {
			return nil, nil, fmt.Errorf("graph edges for repo %s: %w", repo.Name, err)
		}
		edgesByRepo[repo.ID] = edges
		for _, e := range edges {
			degree[e.SourceID]++
			degree[e.TargetID]++
		}
	}
	ranked := slices.SortedFunc(maps.Keys(degree), func(a, b int64) int {
		return cmp.Or(cmp.Compare(degree[b], degree[a]), cmp.Compare(a, b))
	})
	kept := map[int64]bool{}
	for _, id := range ranked[:min(len(ranked), maxGraphFiles)] {
		kept[id] = true
	}

	nodes, links := []graphNode{}, []graphEdge{}
	for _, repo := range repos {
		added := map[int64]bool{}
		addFile := func(id int64, path string) {
			if added[id] {
				return
			}
			added[id] = true
			nodes = append(nodes, graphNode{
				ID: id, Label: compactGraphPath(path), Path: path, Group: "file", RepoID: repo.ID, Size: degree[id],
			})
			links = append(links, graphEdge{Source: id, Target: -repo.ID, Weight: 1})
		}
		for _, e := range edgesByRepo[repo.ID] {
			if !kept[e.SourceID] || !kept[e.TargetID] {
				continue
			}
			addFile(e.SourceID, e.SourcePath)
			addFile(e.TargetID, e.TargetPath)
			links = append(links, graphEdge{Source: e.SourceID, Target: e.TargetID, Weight: e.Weight})
		}
		if len(added) > 0 {
			nodes = append(nodes, graphNode{ID: -repo.ID, Label: repo.Name, Path: repo.Path, Group: "repo", RepoID: repo.ID, Size: 3})
		}
	}
	return nodes, links, nil
}

func compactGraphPath(path string) string {
	parts := strings.FieldsFunc(path, func(r rune) bool {
		return r == '/' || r == '\\'
	})
	if len(parts) <= 2 {
		return path
	}
	return strings.Join(parts[len(parts)-2:], "/")
}

func (h *handlers) listRepos(w http.ResponseWriter, r *http.Request) {
	repos, err := h.queries.ListRepos(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list repos: "+err.Error())
		return
	}
	if repos == nil {
		repos = []db.Repository{}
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
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid repo id")
		return
	}
	repo, err := h.queries.GetRepo(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "repo not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "get repo: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, repo)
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
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid repo id")
		return
	}

	repo, err := h.queries.GetRepo(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "repo not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "get repo: "+err.Error())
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
	filePath := r.URL.Query().Get("path")
	if repoName == "" || filePath == "" {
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
	repo := repos[i]

	doc, err := h.queries.GetDocumentByPath(r.Context(), db.GetDocumentByPathParams{
		RepoID: repo.ID,
		Path:   filePath,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "file not found: "+filePath)
			return
		}
		writeError(w, http.StatusInternalServerError, "get document: "+err.Error())
		return
	}

	fullPath := filepath.Join(repo.Path, doc.Path)
	content, err := indexer.ReadFileContent(fullPath, 10*1024*1024)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read file: "+err.Error())
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(content))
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
