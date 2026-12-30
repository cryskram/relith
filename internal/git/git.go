package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// logFormat separates fields with 0x1f and commits with 0x1e.
const logFormat = "--pretty=format:%H%x1f%ai%x1f%an%x1f%ae%x1f%s%x1e"

// IsRepo reports whether path is the top of a working tree. Linked worktrees
// and submodules have a .git file instead of a directory.
func IsRepo(path string) bool {
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}

func run(ctx context.Context, workdir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = workdir
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// Head returns the hash of the current commit.
func Head(ctx context.Context, workdir string) (string, error) {
	out, err := run(ctx, workdir, "rev-parse", "--verify", "HEAD")
	return strings.TrimSpace(out), err
}

func RecentCommits(ctx context.Context, workdir string, limit int) (string, error) {
	return run(ctx, workdir, "log", "-n", strconv.Itoa(limit), logFormat)
}

func FileHistory(ctx context.Context, workdir, file string, limit int) (string, error) {
	return run(ctx, workdir, "log", "-n", strconv.Itoa(limit), logFormat, "--follow", "--", file)
}

func Blame(ctx context.Context, workdir, file string, start, end int) (string, error) {
	args := []string{"blame", "--date=short"}
	if start > 0 && end > 0 {
		args = append(args, "-L", strconv.Itoa(start)+","+strconv.Itoa(end))
	}
	return run(ctx, workdir, append(args, "--", file)...)
}

// Diff returns a stat summary and the patch between two refs, limited to path
// unless it is empty.
func Diff(ctx context.Context, workdir, base, head, path string, maxStat int) (string, error) {
	for _, ref := range []string{base, head} {
		// git would take it as an option, and --output=<file> writes files.
		if strings.HasPrefix(ref, "-") {
			return "", fmt.Errorf("invalid ref %q", ref)
		}
	}
	target := []string{base, head, "--"}
	if path != "" {
		target = append(target, path)
	}
	stat, err := run(ctx, workdir, append([]string{"diff", "--stat=" + strconv.Itoa(maxStat)}, target...)...)
	if err != nil {
		return "", err
	}
	patch, err := run(ctx, workdir, append([]string{"diff", "--no-color", "--no-ext-diff"}, target...)...)
	if err != nil {
		return "", err
	}
	return stat + "\n" + patch, nil
}
