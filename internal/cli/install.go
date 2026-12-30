package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/spf13/cobra"
)

var installCmd = &cobra.Command{
	Use:   "install",
	Short: "Register the relith MCP server with AI coding agents",
	Long: `Registers relith's MCP server with the AI coding agents found on this machine.

Supported agents:
  - opencode  ~/.config/opencode/opencode.json(c)
  - cursor    ~/.cursor/mcp.json
  - code      Claude Code, through 'claude mcp add --scope user', and hooks in
              ~/.claude/settings.json that show saved notes and ask for new ones
  - codex     Codex CLI, through 'codex mcp add'
  - gemini    ~/.gemini/settings.json
  - windsurf  ~/.codeium/windsurf/mcp_config.json
  - copilot   ~/.copilot/mcp-config.json
  - kiro      ~/.kiro/settings/mcp.json
  - pi        ~/.pi/agent/mcp.json

Examples:
  relith install               Configure every agent that is installed
  relith install --agent=code  Configure Claude Code only`,
	RunE: func(cmd *cobra.Command, args []string) error {
		relithBin, err := os.Executable()
		if err != nil {
			return fmt.Errorf("find binary path: %w", err)
		}
		mcpBin := filepath.Join(filepath.Dir(relithBin), "relithmcp")
		if runtime.GOOS == "windows" {
			mcpBin += ".exe"
		}
		if _, err := os.Stat(mcpBin); err != nil {
			return fmt.Errorf("relithmcp must be installed next to relith: %w", err)
		}

		name, _ := cmd.Flags().GetString("agent")
		if err := forEachAgent(name, func(a agent) error { return a.install(mcpBin) }); err != nil {
			return err
		}
		fmt.Println("Restart your agent for the changes to take effect.")
		return nil
	},
}

func init() {
	installCmd.Flags().String("agent", "", "Only this agent: "+agentNames())
	rootCmd.AddCommand(installCmd)
}
