package mcp

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/cryskram/relith/internal/contextstore"
	"github.com/cryskram/relith/internal/git"
)

const (
	maxBodyRunes = 600
	maxBodies    = 5 // latest commits of a file shown with their message
	maxDiffBytes = 24_000
)

func (s *Server) resolveGitRepo(ctx context.Context, params map[string]any) (string, error) {
	repo, err := s.findRepo(ctx, strParam(params, "repo_name"))
	if err != nil {
		return "", err
	}
	if !git.IsRepo(repo.Path) {
		return "", fmt.Errorf("%s is not a git repository: %s", repo.Name, repo.Path)
	}
	return repo.Path, nil
}

func (s *Server) handleGetHistory(ctx context.Context, params map[string]any) CallToolResult {
	workdir, err := s.resolveGitRepo(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	path, limit := strParam(params, "path"), max(intParam(params, "max_results", 20), 1)
	start, end := intParam(params, "start_line", 0), intParam(params, "end_line", 0)
	if start > 0 || end > 0 {
		if path == "" {
			return s.errorContent("path is required with start_line and end_line")
		}
		start = max(start, 1)
		text, err := lineHistory(ctx, workdir, path, start, max(end, start), limit)
		if err != nil {
			return s.errorContent(fmt.Sprintf("read history of lines: %v", err))
		}
		return s.textContent(text)
	}

	commits, total, err := git.Log(ctx, workdir, path, limit)
	if err != nil {
		return s.errorContent(fmt.Sprintf("read history: %v", err))
	}
	of := ""
	if path != "" {
		of = " of " + path
	}
	if total == 0 {
		return s.textContent("No commits" + of + ".")
	}
	var sb strings.Builder
	if total < 0 {
		fmt.Fprintf(&sb, "Latest %s%s, too many to count:\n", plural(len(commits), "commit", "commits"), of)
	} else {
		sb.WriteString(plural(total, "commit", "commits") + of)
		writeCut(&sb, len(commits), total)
	}
	for i, c := range commits {
		writeCommit(&sb, c, path != "" && i < maxBodies)
	}
	return s.textContent(sb.String())
}

// lineHistory lists the commits that were the last to change some lines.
func lineHistory(ctx context.Context, workdir, path string, start, end, limit int) (string, error) {
	lines, err := git.Blame(ctx, workdir, path, start, end)
	if err != nil {
		return "", err
	}
	uncommitted := lines[git.Uncommitted]
	delete(lines, git.Uncommitted)
	var commits []git.Commit
	if len(lines) > 0 {
		if commits, err = git.Commits(ctx, workdir, slices.Collect(maps.Keys(lines))); err != nil {
			return "", err
		}
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s last changed %s of %s", plural(len(commits), "commit", "commits"), lineRanges(start, end), path)
	shown := commits[:min(len(commits), limit)]
	writeCut(&sb, len(shown), len(commits))
	for _, c := range shown {
		writeCommit(&sb, c, true)
		fmt.Fprintf(&sb, "    %s\n", lineRanges(ranges(lines[c.Hash])...))
	}
	if len(uncommitted) > 0 {
		fmt.Fprintf(&sb, "%s: not committed yet\n", lineRanges(ranges(uncommitted)...))
	}
	return sb.String(), nil
}

// ranges joins ascending line numbers to pairs of first and last lines.
func ranges(lines []int) []int {
	var pairs []int
	for _, line := range lines {
		if n := len(pairs); n > 0 && pairs[n-1] == line-1 {
			pairs[n-1] = line
		} else {
			pairs = append(pairs, line, line)
		}
	}
	return pairs
}

// lineRanges renders pairs of first and last lines, as in "lines 2-5, 9".
func lineRanges(pairs ...int) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i] == pairs[i+1] {
			parts = append(parts, fmt.Sprint(pairs[i]))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", pairs[i], pairs[i+1]))
		}
	}
	if len(pairs) == 2 && pairs[0] == pairs[1] {
		return "line " + parts[0]
	}
	return "lines " + strings.Join(parts, ", ")
}

// trailers such as Signed-off-by hold names and addresses, not reasons.
var trailers = regexp.MustCompile(`(?mi)^[a-z-]+-by: .*$`)

// writeCommit adds the message below the subject, where the reasons are, if
// asked to.
func writeCommit(sb *strings.Builder, c git.Commit, body bool) {
	fmt.Fprintf(sb, "%s %s %s: %s\n", c.Hash[:min(len(c.Hash), 7)], c.Date, contextstore.OneLine(c.Author), contextstore.OneLine(c.Subject))
	if text := contextstore.OneLine(trailers.ReplaceAllString(c.Body, "")); body && text != "" {
		fmt.Fprintf(sb, "    %s\n", contextstore.Truncate(text, maxBodyRunes))
	}
}

func (s *Server) handleGetDiff(ctx context.Context, params map[string]any) CallToolResult {
	workdir, err := s.resolveGitRepo(ctx, params)
	if err != nil {
		return s.errorContent(err.Error())
	}
	base, head := cmp.Or(strParam(params, "base"), "HEAD~1"), cmp.Or(strParam(params, "head"), "HEAD")
	stat, patch, err := git.Diff(ctx, workdir, base, head, strParam(params, "path"))
	if err != nil {
		return s.errorContent(fmt.Sprintf("git diff %s %s failed: %v", base, head, err))
	}
	if strings.TrimSpace(patch) == "" {
		return s.textContent(fmt.Sprintf("No differences between %s and %s.", base, head))
	}
	return s.textContent(fmt.Sprintf("Diff from %s to %s:\n\n%s\n%s", base, head, stat, cutPatch(patch, maxDiffBytes)))
}

// cutPatch keeps whole files while they fit into limit and names the others. If
// not even the first one fits, it is cut.
func cutPatch(patch string, limit int) string {
	if len(patch) <= limit {
		return patch
	}
	const start = "diff --git "
	var kept strings.Builder
	var left []string
	files := strings.Split("\n"+patch, "\n"+start)[1:]
	for _, file := range files {
		if kept.Len()+len(start)+len(file)+1 <= limit {
			kept.WriteString(start + strings.TrimSuffix(file, "\n") + "\n")
			continue
		}
		names, _, _ := strings.Cut(file, "\n")
		left = append(left, names[strings.LastIndex(names, " b/")+3:])
	}
	if kept.Len() == 0 {
		kept.WriteString(strings.ToValidUTF8(patch[:limit], "") + "\n(cut)\n")
	}
	const maxNames = 20
	fmt.Fprintf(&kept, "\nNot shown in full, %d of %d files: %s", len(left), len(files), strings.Join(left[:min(len(left), maxNames)], ", "))
	if more := len(left) - maxNames; more > 0 {
		fmt.Fprintf(&kept, " and %d more", more)
	}
	return kept.String() + ". Pass path to see one file or directory; get_file_content reads a file as it is now.\n"
}
