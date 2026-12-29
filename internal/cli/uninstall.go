package cli

import "github.com/spf13/cobra"

var uninstallCmd = &cobra.Command{
	Use:   "uninstall",
	Short: "Remove the relith MCP server from AI coding agents",
	Long: `Removes the relith MCP server from the agents supported by 'relith install'.

Examples:
  relith uninstall               Remove from every agent that is installed
  relith uninstall --agent=code  Remove from Claude Code only`,
	RunE: func(cmd *cobra.Command, args []string) error {
		name, _ := cmd.Flags().GetString("agent")
		return forEachAgent(name, func(a agent) error { return a.uninstall() })
	},
}

func init() {
	uninstallCmd.Flags().String("agent", "", "Only this agent: opencode, cursor, code")
	rootCmd.AddCommand(uninstallCmd)
}
