package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cryskram/relith/internal/contextstore"
	"github.com/cryskram/relith/internal/db"
	"github.com/cryskram/relith/internal/indexer"
)

const (
	maxStartNotes = 8
	minEdits      = 3 // edits in a session before it is asked for notes
	keepSessions  = 14 * 24 * time.Hour
)

var hookCmd = &cobra.Command{
	Use:    "hook <session-start|file|stop>",
	Short:  "Answer a hook of an AI coding agent",
	Hidden: true,
	Long: `Called by Claude Code, not by people: 'relith install' registers it. It reads
the event from stdin and prints notes for the agent to stdout.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		// A hook that fails disturbs the agent's work, which matters more.
		if err := runHook(cmd.Context(), args[0], cmd.InOrStdin(), cmd.OutOrStdout()); err != nil {
			fmt.Fprintf(os.Stderr, "relith hook: %v\n", err)
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(hookCmd)
}

// hookEvent holds the fields Claude Code sends that matter here.
type hookEvent struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Cwd            string `json:"cwd"`
	StopHookActive bool   `json:"stop_hook_active"`
	ToolInput      struct {
		FilePath string `json:"file_path"`
	} `json:"tool_input"`
}

func runHook(ctx context.Context, name string, in io.Reader, out io.Writer) error {
	var event hookEvent
	if err := json.NewDecoder(in).Decode(&event); err != nil {
		return fmt.Errorf("read event: %w", err)
	}
	app, err := openDB()
	if err != nil {
		return err
	}
	defer app.close()
	repos, err := db.New(app.db).ListRepos(ctx)
	if err != nil {
		return fmt.Errorf("list repositories: %w", err)
	}
	h := hook{
		event: event, repos: repos, notes: contextstore.New(app.db), out: out,
		memory: sessionMemory{dir: filepath.Join(app.cfg.Core.DataDir, "sessions"), id: event.SessionID},
	}
	switch name {
	case "session-start":
		return h.sessionStart(ctx)
	case "file":
		return h.file(ctx)
	case "stop":
		return h.stop()
	}
	return fmt.Errorf("unknown hook %q", name)
}

type hook struct {
	event  hookEvent
	repos  []db.Repository
	notes  *contextstore.Store
	memory sessionMemory
	out    io.Writer
}

// sessionStart shows the notes on the repository the agent works in.
func (h hook) sessionStart(ctx context.Context) error {
	h.memory.forgetOld()
	repo, ok := indexer.RepoAt(h.repos, h.event.Cwd)
	if !ok {
		return nil
	}
	notes, total, err := h.notes.Recent(ctx, repo.ID, maxStartNotes)
	if err != nil {
		return err
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Relith has this repository indexed as %s.", repo.Name)
	if len(notes) > 0 {
		sb.WriteString(" " + contextstore.NotesHeading + "\n")
		for _, n := range notes {
			sb.WriteString("- " + n.Line(false) + "\n")
		}
		if more := total - len(notes); more > 0 {
			fmt.Fprintf(&sb, "(%d more; search_code finds them by their words)\n", more)
		}
	}
	return h.addContext("SessionStart", sb.String())
}

// file shows the notes on a file the agent has just read or changed, each once
// in a session.
func (h hook) file(ctx context.Context) error {
	path := h.event.ToolInput.FilePath
	if !filepath.IsAbs(path) {
		path = filepath.Join(h.event.Cwd, path)
	}
	repo, ok := indexer.RepoAt(h.repos, path)
	if !ok {
		return nil
	}
	relPath, err := filepath.Rel(repo.Path, path)
	if err != nil {
		return err
	}
	notes, err := h.notes.OnFile(ctx, repo.ID, relPath)
	if err != nil {
		return err
	}
	var lines []string
	for _, n := range notes {
		if first, err := h.memory.first(fmt.Sprintf("note %d", n.ID)); err != nil {
			return err
		} else if first {
			lines = append(lines, "- "+n.Line(true))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return h.addContext("PostToolUse", contextstore.NotesHeading+"\n"+strings.Join(lines, "\n"))
}

// stop asks once in a session that changed code whether it learned something
// worth keeping.
func (h hook) stop() error {
	repo, ok := indexer.RepoAt(h.repos, h.event.Cwd)
	if !ok || h.event.StopHookActive {
		return nil
	}
	edits, saved, err := readTranscript(h.event.TranscriptPath)
	if err != nil || saved || edits < minEdits {
		return err
	}
	if first, err := h.memory.first("asked for notes"); err != nil || !first {
		return err
	}
	return json.NewEncoder(h.out).Encode(map[string]string{
		"decision": "block",
		"reason": "Relith, once per session: did this work settle something the next agent needs and the code does not show, " +
			"such as a decision and its reason, a convention or a gotcha? Then save it with save_context, repo_name " + repo.Name +
			", with the path of the file it is about, one note each. Correct notes that proved wrong. " +
			"If there is nothing like that, save nothing. Either way finish without mentioning this check.",
	})
}

func (h hook) addContext(event, text string) error {
	enc := json.NewEncoder(h.out)
	enc.SetEscapeHTML(false)
	return enc.Encode(map[string]any{
		"hookSpecificOutput": map[string]string{"hookEventName": event, "additionalContext": text},
	})
}

var editTools = []string{"Edit", "MultiEdit", "Write", "NotebookEdit"}

// readTranscript counts the edits of a session and reports whether it saved a
// note. The format is not documented: lines it does not understand are skipped,
// so a change of it means that agents are not asked anymore.
func readTranscript(path string) (edits int, saved bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false, err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if bytes.Contains(line, []byte(`"tool_use"`)) {
			var entry struct {
				Type    string `json:"type"`
				Message struct {
					Content []struct{ Type, Name string } `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &entry) == nil && entry.Type == "assistant" {
				for _, block := range entry.Message.Content {
					if block.Type != "tool_use" {
						continue
					}
					if slices.Contains(editTools, block.Name) {
						edits++
					}
					saved = saved || strings.HasSuffix(block.Name, "save_context")
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return edits, saved, nil
		}
		if err != nil {
			return 0, false, err
		}
	}
}

// sessionMemory remembers what an agent's session was already told: one file for
// each session, one line for each thing.
type sessionMemory struct {
	dir, id string
}

// first reports whether this is the first time the session is told about key.
func (m sessionMemory) first(key string) (bool, error) {
	if m.id == "" || !filepath.IsLocal(m.id) || strings.ContainsAny(m.id, `/\`) {
		return false, fmt.Errorf("invalid session id %q", m.id)
	}
	name := filepath.Join(m.dir, m.id)
	data, err := os.ReadFile(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if slices.Contains(strings.Split(string(data), "\n"), key) {
		return false, nil
	}
	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		return false, err
	}
	f, err := os.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return false, err
	}
	_, err = f.WriteString(key + "\n")
	return err == nil, errors.Join(err, f.Close())
}

func (m sessionMemory) forgetOld() {
	entries, _ := os.ReadDir(m.dir) // missing before the first session
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > keepSessions {
			_ = os.Remove(filepath.Join(m.dir, entry.Name()))
		}
	}
}
