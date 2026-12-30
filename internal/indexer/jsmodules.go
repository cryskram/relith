package indexer

import (
	"cmp"
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// jsModules resolves import names that are not relative: aliases from
// tsconfig.json, and packages that live in the same repository.
type jsModules struct {
	resolver *importResolver
	configs  []jsConfig        // the innermost directories first
	packages map[string]string // package name to its directory
}

type jsConfig struct {
	dir     string // it applies below this directory
	baseURL string // "" if not set
	aliases []jsAlias
}

// jsAlias maps names like prefix*suffix to one of the targets, in which the
// star stands for the same text.
type jsAlias struct {
	prefix, suffix string
	star           bool
	targets        []string
}

func newJSModules(r *importResolver) *jsModules {
	m := &jsModules{resolver: r, packages: map[string]string{}}
	for path := range r.docs {
		name := filepath.Base(path)
		isConfig := filepath.Ext(name) == ".json" && (strings.HasPrefix(name, "tsconfig") || name == "jsconfig.json")
		if !isConfig && name != "package.json" {
			continue
		}
		content, err := ReadFileContent(filepath.Join(r.root, path), 1<<20)
		if err != nil {
			continue
		}
		if isConfig {
			if c, ok := parseJSConfig(filepath.Dir(path), content); ok {
				m.configs = append(m.configs, c)
			}
			continue
		}
		var manifest struct{ Name string }
		if json.Unmarshal([]byte(content), &manifest) == nil && manifest.Name != "" {
			m.packages[manifest.Name] = filepath.Dir(path)
		}
	}
	slices.SortFunc(m.configs, func(a, b jsConfig) int {
		return cmp.Or(cmp.Compare(len(b.dir), len(a.dir)), cmp.Compare(a.dir, b.dir))
	})
	return m
}

var (
	jsonComment   = regexp.MustCompile(`("(?:[^"\\]|\\.)*")|//[^\n]*|/\*(?s:.*?)\*/`)
	trailingComma = regexp.MustCompile(`,(\s*[}\]])`)
)

func parseJSConfig(dir, content string) (jsConfig, bool) {
	content = trailingComma.ReplaceAllString(jsonComment.ReplaceAllString(content, "$1"), "$1")
	var config struct {
		CompilerOptions struct {
			BaseURL string `json:"baseUrl"`
			Paths   map[string][]string
		} `json:"compilerOptions"`
	}
	if json.Unmarshal([]byte(content), &config) != nil {
		return jsConfig{}, false
	}
	c := jsConfig{dir: dir}
	base := filepath.Join(dir, config.CompilerOptions.BaseURL)
	if config.CompilerOptions.BaseURL != "" {
		c.baseURL = base
	}
	for name, targets := range config.CompilerOptions.Paths {
		alias := jsAlias{}
		alias.prefix, alias.suffix, alias.star = strings.Cut(name, "*")
		for _, target := range targets {
			alias.targets = append(alias.targets, filepath.Join(base, target))
		}
		c.aliases = append(c.aliases, alias)
	}
	// The most specific alias wins.
	slices.SortFunc(c.aliases, func(a, b jsAlias) int {
		return cmp.Or(cmp.Compare(len(b.prefix), len(a.prefix)), cmp.Compare(a.prefix, b.prefix))
	})
	return c, c.baseURL != "" || len(c.aliases) > 0
}

func (a jsAlias) resolve(name string) []string {
	if !a.star {
		if name == a.prefix {
			return a.targets
		}
		return nil
	}
	if len(name) < len(a.prefix)+len(a.suffix) || !strings.HasPrefix(name, a.prefix) || !strings.HasSuffix(name, a.suffix) {
		return nil
	}
	middle := name[len(a.prefix) : len(name)-len(a.suffix)]
	var paths []string
	for _, target := range a.targets {
		paths = append(paths, strings.Replace(target, "*", middle, 1))
	}
	return paths
}

// resolve returns the indexed file that a file in dir imports by name, or "".
func (m *jsModules) resolve(dir, name string) string {
	if strings.HasPrefix(name, ".") {
		return m.resolver.jsModule(filepath.Join(dir, name))
	}
	try := func(paths ...string) string {
		for _, path := range paths {
			if found := m.resolver.jsModule(filepath.Clean(path)); found != "" {
				return found
			}
		}
		return ""
	}
	for _, c := range m.configs {
		if c.dir != "." && dir != c.dir && !strings.HasPrefix(dir, c.dir+string(filepath.Separator)) {
			continue
		}
		for _, alias := range c.aliases {
			if found := try(alias.resolve(name)...); found != "" {
				return found
			}
		}
		if c.baseURL != "" {
			if found := try(filepath.Join(c.baseURL, name)); found != "" {
				return found
			}
		}
	}
	// Bundlers have aliases of their own. These two are common, and mean the
	// source folder or the root of the project around the file.
	if rest, ok := cutAnyPrefix(name, "@/", "~/"); ok {
		for up := dir; ; up = filepath.Dir(up) {
			if found := try(filepath.Join(up, "src", rest), filepath.Join(up, rest)); found != "" || up == "." {
				return found
			}
		}
	}
	parts := strings.SplitN(name, "/", 3)
	size := 1
	if strings.HasPrefix(name, "@") {
		size = 2
	}
	if len(parts) < size {
		return ""
	}
	pkg := strings.Join(parts[:size], "/")
	if home, ok := m.packages[pkg]; ok {
		rest := strings.TrimPrefix(name[len(pkg):], "/")
		return try(filepath.Join(home, "src", rest), filepath.Join(home, rest))
	}
	return ""
}

func cutAnyPrefix(text string, prefixes ...string) (string, bool) {
	for _, prefix := range prefixes {
		if rest, ok := strings.CutPrefix(text, prefix); ok {
			return rest, true
		}
	}
	return text, false
}
