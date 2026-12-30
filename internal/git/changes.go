package git

import (
	"context"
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

// ModifiedFiles returns the files below workdir that differ from the last commit
// or are not in it.
func ModifiedFiles(ctx context.Context, workdir string) (map[string]bool, error) {
	out, err := run(ctx, workdir, "-c", "core.quotepath=off", "ls-files", "--modified", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	files := map[string]bool{}
	for line := range strings.Lines(out) {
		files[strings.TrimSuffix(line, "\n")] = true
	}
	return files, nil
}
