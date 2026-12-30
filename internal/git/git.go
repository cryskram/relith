package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Commit is an entry of the history. Date is a day, in the author's time zone.
type Commit struct {
	Hash, Date, Author, Subject, Body string
}

// logFormat separates fields with 0x1f and commits with 0x1e.
const logFormat = "--pretty=tformat:%H%x1f%ad%x1f%an%x1f%s%x1f%b%x1e"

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

// countTimeout bounds how long Log counts commits, which takes minutes for a
// file in a very long history.
var countTimeout = 2 * time.Second

// Log returns the latest commits, newest first, and how many there are in all,
// or -1 if counting them takes too long.
// A path limits both to a file, followed across renames, or a directory.
func Log(ctx context.Context, workdir, path string, limit int) (commits []Commit, total int, err error) {
	target := []string{"--"}
	if path != "" {
		target = append(target, path)
		if info, err := os.Stat(filepath.Join(workdir, path)); err != nil || !info.IsDir() {
			target = append([]string{"--follow"}, target...)
		}
	}
	commits, err = log(ctx, workdir, append([]string{"-n", strconv.Itoa(limit)}, target...)...)
	if err != nil || len(commits) < limit {
		return commits, len(commits), err
	}
	countCtx, cancel := context.WithTimeout(ctx, countTimeout)
	defer cancel()
	hashes, err := run(countCtx, workdir, append([]string{"log", "--pretty=tformat:%h"}, target...)...)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return commits, -1, nil
	}
	return commits, strings.Count(hashes, "\n"), err
}

// Commits returns the commits with these hashes, newest first.
func Commits(ctx context.Context, workdir string, hashes []string) ([]Commit, error) {
	return log(ctx, workdir, append([]string{"--no-walk=sorted"}, hashes...)...)
}

func log(ctx context.Context, workdir string, args ...string) ([]Commit, error) {
	out, err := run(ctx, workdir, append([]string{"log", "--date=short", logFormat}, args...)...)
	if err != nil {
		return nil, err
	}
	var commits []Commit
	for _, record := range strings.Split(out, "\x1e") {
		fields := strings.Split(strings.TrimSpace(record), "\x1f")
		if len(fields) < 5 {
			continue
		}
		commits = append(commits, Commit{Hash: fields[0], Date: fields[1], Author: fields[2], Subject: fields[3], Body: strings.TrimSpace(fields[4])})
	}
	return commits, nil
}

// Uncommitted is the hash that Blame gives to lines without a commit.
const Uncommitted = "0000000000000000000000000000000000000000"

// Blame returns the numbers of the lines from start to end that each commit
// was the last to change, as the file is now.
func Blame(ctx context.Context, workdir, file string, start, end int) (map[string][]int, error) {
	out, err := run(ctx, workdir, "blame", "--line-porcelain", "-L", fmt.Sprintf("%d,%d", start, end), "--", file)
	if err != nil {
		return nil, err
	}
	lines := map[string][]int{}
	header := true // the next line names a commit; the code itself starts with a tab
	for _, line := range strings.Split(out, "\n") {
		if header {
			if fields := strings.Fields(line); len(fields) >= 3 {
				if number, err := strconv.Atoi(fields[2]); err == nil {
					lines[fields[0]] = append(lines[fields[0]], number)
				}
			}
		}
		header = strings.HasPrefix(line, "\t")
	}
	return lines, nil
}

// maxStatFiles bounds how many files the summary of a diff names.
const maxStatFiles = 200

// Diff returns a summary per file and the patch between two refs, limited to
// path unless it is empty.
func Diff(ctx context.Context, workdir, base, head, path string) (stat, patch string, err error) {
	for _, ref := range []string{base, head} {
		// git would take it as an option, and --output=<file> writes files.
		if strings.HasPrefix(ref, "-") {
			return "", "", fmt.Errorf("invalid ref %q", ref)
		}
	}
	target := []string{base, head, "--"}
	if path != "" {
		target = append(target, path)
	}
	stat, err = run(ctx, workdir, append([]string{"diff", "--stat=120", "--stat-count=" + strconv.Itoa(maxStatFiles)}, target...)...)
	if err != nil {
		return "", "", err
	}
	patch, err = run(ctx, workdir, append([]string{"diff", "--no-color", "--no-ext-diff"}, target...)...)
	return stat, patch, err
}
