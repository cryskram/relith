package cli

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
)

func claudeSettings(home string) string {
	return filepath.Join(cmp.Or(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude")), "settings.json")
}

// claudeHooks lists the events of Claude Code to answer, with the tools they
// are limited to.
var claudeHooks = []struct{ event, matcher, name string }{
	{"SessionStart", "", "session-start"},
	{"PostToolUse", "Read|Edit|MultiEdit|Write", "file"},
	{"Stop", "", "stop"},
}

// relithHook matches the commands that installHooks writes, wherever relith was
// at that time.
var relithHook = regexp.MustCompile(`relith(\.exe)?" hook (session-start|file|stop)$`)

func installHooks(settings, mcpBin string) error {
	relithBin := filepath.Join(filepath.Dir(mcpBin), "relith"+filepath.Ext(mcpBin))
	config, err := readJSON(settings)
	if errors.Is(err, os.ErrNotExist) {
		config, err = map[string]any{}, nil
	}
	if err != nil {
		return err // left alone, as it cannot be read as plain JSON
	}
	removeHooks(config)
	hooks := object(config, "hooks")
	for _, h := range claudeHooks {
		group := map[string]any{"hooks": []any{map[string]any{
			"type": "command", "command": `"` + relithBin + `" hook ` + h.name, "timeout": 10,
		}}}
		if h.matcher != "" {
			group["matcher"] = h.matcher
		}
		groups, _ := hooks[h.event].([]any)
		hooks[h.event] = append(groups, group)
	}
	return writeJSON(settings, config)
}

// removeHooks takes out the hooks of relith, and lists that become empty.
func removeHooks(config map[string]any) {
	hooks, ok := config["hooks"].(map[string]any)
	if !ok {
		return
	}
	for _, h := range claudeHooks {
		groups, ok := hooks[h.event].([]any)
		if !ok {
			continue
		}
		groups = slices.DeleteFunc(groups, func(group any) bool {
			g, _ := group.(map[string]any)
			commands, _ := g["hooks"].([]any)
			left := slices.DeleteFunc(commands, func(command any) bool {
				c, _ := command.(map[string]any)
				text, _ := c["command"].(string)
				return relithHook.MatchString(text)
			})
			if len(left) < len(commands) {
				g["hooks"] = left
				return len(left) == 0
			}
			return false
		})
		if hooks[h.event] = groups; len(groups) == 0 {
			delete(hooks, h.event)
		}
	}
	if len(hooks) == 0 {
		delete(config, "hooks")
	}
}
