package cli

import "github.com/spf13/cobra"

var rootCmd = &cobra.Command{
	Use:   "relith",
	Short: "Relith - One context. Every AI.",
	Long:  `Relith is a local-first context engine that indexes repositories and exposes them through a unified interface for AI assistants.`,
	// main prints the error; a usage text would bury it.
	SilenceErrors: true,
	SilenceUsage:  true,
}

func Execute() error {
	return rootCmd.Execute()
}
