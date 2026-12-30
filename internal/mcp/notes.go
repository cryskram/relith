package mcp

import (
	"context"
	"fmt"
	"strings"
)

const maxNoteRunes = 200

// notes returns one line for each saved note that matters to an answer about
// query showing the given documents. The answer is worth more than its notes,
// so a failure is only logged.
func (s *Server) notes(ctx context.Context, query string, docIDs ...int64) []string {
	entries, err := s.contextStore.Relevant(ctx, query, docIDs)
	if err != nil && query != "" {
		// Code is often not a valid full-text query. Notes on the files remain.
		entries, err = s.contextStore.Relevant(ctx, "", docIDs)
	}
	if err != nil {
		s.logger.Warn("find notes", "err", err)
		return nil
	}

	var lines []string
	for _, e := range entries {
		line := fmt.Sprintf("[%s] #%d %s: %s", e.RepoName, e.ID, e.Kind, e.Title)
		if e.Path != "" {
			line += " (" + e.Path + ")"
		}
		line += " - " + truncateBundleText(strings.Join(strings.Fields(e.Content), " "), maxNoteRunes)
		if e.Stale != "" {
			line += " [" + e.Stale + "]"
		}
		lines = append(lines, line)
	}
	return lines
}

// notesText is empty without notes, so that other answers do not grow.
func notesText(notes []string) string {
	if len(notes) == 0 {
		return ""
	}
	return "\nNotes saved by agents:\n- " + strings.Join(notes, "\n- ") + "\n"
}
