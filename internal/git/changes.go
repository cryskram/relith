package git

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
)

// ChangeTimes returns when each file below workdir was changed by a commit, as
// Unix times, newest first. Renames are not followed.
func ChangeTimes(ctx context.Context, workdir string) (map[string][]int64, error) {
	out, err := run(ctx, workdir, "-c", "core.quotepath=off", "log", "--relative", "--no-merges", "--no-renames", "--name-only", "--pretty=tformat:%x1e%ct")
	if err != nil {
		return nil, err
	}
	times := map[string][]int64{}
	var at int64
	for line := range strings.Lines(out) {
		line = strings.TrimSuffix(line, "\n")
		if date, ok := strings.CutPrefix(line, "\x1e"); ok {
			if at, err = strconv.ParseInt(date, 10, 64); err != nil {
				return nil, err
			}
		} else if line != "" {
			times[line] = append(times[line], at)
		}
	}
	return times, nil
}

// ModifiedFiles returns the files below workdir that differ from the last
// commit, staged or not, or are not in it.
func ModifiedFiles(ctx context.Context, workdir string) (map[string]bool, error) {
	files := map[string]bool{}
	for _, args := range [][]string{
		// Without the lock, an agent can commit at the same moment.
		{"--no-optional-locks", "-c", "core.quotepath=off", "diff", "--relative", "--name-only", "HEAD"},
		{"-c", "core.quotepath=off", "ls-files", "--others", "--exclude-standard"},
	} {
		out, err := run(ctx, workdir, args...)
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(out) {
			files[strings.TrimSuffix(line, "\n")] = true
		}
	}
	return files, nil
}

// Together is a file that changed in the same commits as another one.
type Together struct {
	Path  string
	Times int
}

const (
	// maxTogether is the number of files above which a commit says nothing about
	// which of them belong together.
	maxTogether = 25
	// maxTogetherCommits is how far ChangedWith looks back.
	maxTogetherCommits = 200
)

// ChangedWith returns the files that changed together with path, most often
// first, and in how many commits path changed, leaving out very large ones.
func ChangedWith(ctx context.Context, workdir, path string) (files []Together, commits int, err error) {
	ctx, cancel := context.WithTimeout(ctx, countTimeout)
	defer cancel()
	out, err := run(ctx, workdir, "-c", "core.quotepath=off", "log", "--full-diff", "--relative", "--no-merges", "--no-renames",
		"--name-only", "-n", strconv.Itoa(maxTogetherCommits), "--pretty=tformat:%x1e", "--", path)
	if err != nil {
		return nil, 0, err
	}
	times := map[string]int{}
	for _, commit := range strings.Split(out, "\x1e") {
		names := strings.FieldsFunc(commit, func(r rune) bool { return r == '\n' })
		if len(names) == 0 || len(names) > maxTogether {
			continue
		}
		commits++
		for _, name := range names {
			if name != path {
				times[name]++
			}
		}
	}
	for name, n := range times {
		files = append(files, Together{name, n})
	}
	slices.SortFunc(files, func(a, b Together) int { return cmp.Or(cmp.Compare(b.Times, a.Times), strings.Compare(a.Path, b.Path)) })
	return files, commits, nil
}

// Often keeps the files that changed together at least three times, and in a
// quarter of the commits. Others may have done so by chance.
func Often(files []Together, commits int) []Together {
	return slices.DeleteFunc(files, func(f Together) bool { return f.Times < 3 || f.Times*4 < commits })
}
