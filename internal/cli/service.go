package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/cryskram/relith/internal/config"
)

const serviceName = "relith.service"

var serviceCmd = &cobra.Command{
	Use:   "service",
	Short: "Keep the daemon running in the background (Linux with systemd)",
	Long: `Runs relithd as a systemd service of your user: it starts when you log in,
indexes files as they change, and serves the dashboard.

  relith service install    Start it now and at every login; run again after an upgrade
  relith service status     Show whether it runs
  relith service uninstall  Stop and remove it

Its log: journalctl --user -u relith`,
}

func init() {
	for _, c := range []*cobra.Command{
		{Use: "install", Short: "Start the daemon now and at every login", RunE: func(*cobra.Command, []string) error { return installService() }},
		{Use: "status", Short: "Show whether the daemon runs", RunE: func(*cobra.Command, []string) error {
			// systemctl exits with an error for a service that is stopped.
			out, _ := systemctl("is-active", serviceName)
			fmt.Println("relith service:", out)
			return nil
		}},
		{Use: "uninstall", Short: "Stop the daemon and do not start it again", RunE: func(*cobra.Command, []string) error { return uninstallService() }},
	} {
		c.Args = cobra.NoArgs
		c.PreRunE = func(*cobra.Command, []string) error {
			if _, err := exec.LookPath("systemctl"); err != nil || runtime.GOOS != "linux" {
				return errors.New("this needs systemd; elsewhere, have relithd started at login")
			}
			return nil
		}
		serviceCmd.AddCommand(c)
	}
	rootCmd.AddCommand(serviceCmd)
}

func systemctl(args ...string) (string, error) {
	out, err := exec.Command("systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, text)
	}
	return text, nil
}

func unitPath() (string, error) {
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, "systemd", "user", serviceName), err
}

func installService() error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find binary path: %w", err)
	}
	daemonBin := filepath.Join(filepath.Dir(self), "relithd")
	if _, err := os.Stat(daemonBin); err != nil {
		return fmt.Errorf("relithd must be installed next to relith: %w", err)
	}
	path, err := unitPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(serviceUnit(daemonBin, gitDir())), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", serviceName}, {"restart", serviceName}} {
		if _, err := systemctl(args...); err != nil {
			return err
		}
	}
	// systemd reports success before the daemon has opened its port.
	time.Sleep(2 * time.Second)
	if state, err := systemctl("is-active", serviceName); err != nil {
		return fmt.Errorf("the daemon does not stay up (%s); is relith serve still running? See journalctl --user -u relith", state)
	}
	fmt.Println("Relith now runs in the background and starts at login.")
	if cfg, err := config.Load(); err == nil && cfg.Daemon.Socket == "" {
		fmt.Printf("Dashboard: http://%s:%d\n", cfg.Daemon.TCPHost, cfg.Daemon.TCPPort)
	}
	return nil
}

// gitDir returns where git is. Services do not get the PATH of a shell.
func gitDir() string {
	path, err := exec.LookPath("git")
	if err != nil {
		return "/usr/bin"
	}
	return filepath.Dir(path)
}

func serviceUnit(daemonBin, gitDir string) string {
	// systemd expands % and, in commands, $.
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%")
	return `[Unit]
Description=Relith: keeps the code index up to date

[Service]
ExecStart="` + strings.ReplaceAll(escape.Replace(daemonBin), "$", "$$") + `"
Environment="PATH=` + escape.Replace(gitDir) + `:/usr/local/bin:/usr/bin:/bin"
Restart=on-failure
RestartSec=5
Nice=10

[Install]
WantedBy=default.target
`
}

func uninstallService() error {
	path, err := unitPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		fmt.Println("The Relith service is not installed.")
		return nil
	}
	if _, err := systemctl("disable", "--now", serviceName); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	if _, err := systemctl("daemon-reload"); err != nil {
		return err
	}
	fmt.Println("The Relith service is stopped and removed. The index stays.")
	return nil
}
