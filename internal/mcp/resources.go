package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// reposURI lists all repositories; reposURI/<id> is a single one.
const reposURI = "relith://repos"

func (s *Server) handleResourceRepo(ctx context.Context, uri string) ([]ResourceContents, error) {
	var value any
	var err error
	if id := strings.Trim(strings.TrimPrefix(uri, reposURI), "/"); id == "" {
		value, err = s.queries.ListRepos(ctx)
	} else {
		repoID, parseErr := strconv.ParseInt(id, 10, 64)
		if parseErr != nil {
			return nil, fmt.Errorf("invalid repository id in %s", uri)
		}
		value, err = s.queries.GetRepo(ctx, repoID)
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", uri, err)
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return []ResourceContents{{URI: uri, MimeType: "application/json", Text: string(data)}}, nil
}
