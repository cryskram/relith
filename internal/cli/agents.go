package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type agent struct {
	name      string
	installed func() bool
	install   func(mcpBin string) error
	uninstall func() error
}

// forEachAgent applies do to the named agent, or to every installed one.
func forEachAgent(name string, do func(agent) error) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("home dir: %w", err)
	}
	if name == "claude" {
		name = "code"
	}

	var errs []error
	matched := 0
	for _, a := range agents(home) {
		if name != a.name && (name != "" || !a.installed()) {
			continue
		}
		matched++
		if err := do(a); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a.name, err))
			continue
		}
		fmt.Printf("  %s: done\n", a.name)
	}
	if matched == 0 {
		if name != "" {
			return fmt.Errorf("unknown agent %q (supported: opencode, cursor, code)", name)
		}
		return errors.New("no supported agent found; pass --agent=opencode, cursor, or code to choose one")
	}
	return errors.Join(errs...)
}

func agents(home string) []agent {
	cursorConfig := filepath.Join(home, ".cursor", "mcp.json")
	opencodeDir := filepath.Join(home, ".config", "opencode")
	// Releases up to v0.7 wrote here, where Claude Code does not look.
	oldClaudeConfig := filepath.Join(home, ".config", "claude", "mcp.json")

	return []agent{
		{
			name:      "opencode",
			installed: func() bool { return exists(opencodeDir) || onPath("opencode") },
			install: func(mcpBin string) error {
				server := map[string]any{"type": "local", "command": []string{mcpBin}}
				return editJSON(opencodeConfig(opencodeDir), "mcp.servers", server, func(config map[string]any) {
					removeServer(config, "tools", "mcpServers") // written by releases up to v0.7
					mcp := object(config, "mcp")
					if _, current := mcp["servers"]; current || len(mcp) == 0 {
						mcp = object(mcp, "servers")
					}
					mcp["relith"] = server
				})
			},
			uninstall: func() error {
				return editExistingJSON(opencodeConfig(opencodeDir), func(config map[string]any) {
					removeServer(config, "tools", "mcpServers")
					removeServer(config, "mcp", "servers")
					removeServer(config, "mcp")
				})
			},
		},
		{
			name:      "cursor",
			installed: func() bool { return exists(filepath.Dir(cursorConfig)) },
			install: func(mcpBin string) error {
				server := map[string]any{"command": mcpBin, "args": []string{}}
				return editJSON(cursorConfig, "mcpServers", server, func(config map[string]any) {
					object(config, "mcpServers")["relith"] = server
				})
			},
			uninstall: func() error {
				return editExistingJSON(cursorConfig, func(config map[string]any) { removeServer(config, "mcpServers") })
			},
		},
		{
			name:      "code",
			installed: func() bool { return onPath("claude") },
			install: func(mcpBin string) error {
				// add refuses to replace an entry, which may point to an old path.
				_ = runClaude("mcp", "remove", "--scope", "user", "relith")
				if err := runClaude("mcp", "add", "--scope", "user", "relith", "--", mcpBin); err != nil {
					return err
				}
				return editExistingJSON(oldClaudeConfig, func(config map[string]any) { removeServer(config, "mcpServers") })
			},
			uninstall: func() error {
				err := runClaude("mcp", "remove", "--scope", "user", "relith")
				if err != nil && strings.Contains(err.Error(), "No MCP server named") {
					err = nil
				}
				return errors.Join(err, editExistingJSON(oldClaudeConfig, func(config map[string]any) { removeServer(config, "mcpServers") }))
			},
		},
	}
}

func opencodeConfig(dir string) string {
	if path := filepath.Join(dir, "opencode.jsonc"); exists(path) {
		return path
	}
	return filepath.Join(dir, "opencode.json")
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func onPath(command string) bool {
	_, err := exec.LookPath(command)
	return err == nil
}

func runClaude(args ...string) error {
	out, err := exec.Command("claude", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("claude %s: %w: %s", strings.Join(args, " "), err, bytes.TrimSpace(out))
	}
	return nil
}

// object returns the JSON object stored under key, creating it if needed.
func object(parent map[string]any, key string) map[string]any {
	child, ok := parent[key].(map[string]any)
	if !ok {
		child = map[string]any{}
		parent[key] = child
	}
	return child
}

// removeServer deletes the relith entry from the object at path, along with
// objects that become empty.
func removeServer(config map[string]any, path ...string) {
	child, ok := config[path[0]].(map[string]any)
	if !ok {
		return
	}
	if len(path) > 1 {
		removeServer(child, path[1:]...)
	} else {
		delete(child, "relith")
	}
	if len(child) == 0 {
		delete(config, path[0])
	}
}

// editJSON applies edit to a config file, creating it if needed. A file that is
// not plain JSON, such as one with comments, is left alone: rewriting it would
// lose them. The error then says what to add under key by hand.
func editJSON(path, key string, server any, edit func(config map[string]any)) error {
	config, err := readJSON(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		config = map[string]any{}
	case err != nil:
		entry, marshalErr := marshalJSON(map[string]any{"relith": server})
		if marshalErr != nil {
			return marshalErr
		}
		return fmt.Errorf("%w\nThe file was not changed. Add this under %q yourself:\n%s", err, key, entry)
	}
	edit(config)
	return writeJSON(path, config)
}

func editExistingJSON(path string, edit func(config map[string]any)) error {
	config, err := readJSON(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w\nThe file was not changed. Remove the relith entry yourself if there is one", err)
	}
	before, err := marshalJSON(config)
	if err != nil {
		return err
	}
	edit(config)
	after, err := marshalJSON(config)
	if err != nil || bytes.Equal(before, after) {
		return err
	}
	return writeJSON(path, config)
}

func readJSON(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	config := map[string]any{}
	if len(bytes.TrimSpace(data)) == 0 {
		return config, nil
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if config == nil {
		config = map[string]any{}
	}
	return config, nil
}

func writeJSON(path string, config map[string]any) error {
	data, err := marshalJSON(config)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	return os.WriteFile(path, data, 0644)
}

// marshalJSON indents and, unlike json.Marshal, leaves & and < readable.
func marshalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(v)
	return buf.Bytes(), err
}
