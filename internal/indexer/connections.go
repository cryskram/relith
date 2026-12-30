package indexer

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Connection is something a file provides to other repositories or uses from
// them: an HTTP endpoint or a package.
type Connection struct {
	Kind     string // "http" or "package"
	Provides bool
	Name     string // a path with {} for its parameters, or ecosystem:package
	Method   string
	Handler  string
	Line     int // from zero, like everything the parsers return
}

// ExtractConnections finds the connections of a file. Endpoints are recognized
// where the path is written in the code; one put together from constants or
// configuration is missed.
func ExtractConnections(relPath, lang, content string) []Connection {
	if manifest := manifests[filepath.Base(relPath)]; manifest != nil {
		return manifest(content)
	}
	switch ext := filepath.Ext(relPath); {
	case codeLangs[lang], ext == ".yml", ext == ".yaml", ext == ".properties", ext == ".vue", ext == ".svelte":
		return httpConnections(relPath, lang, content)
	}
	return nil
}

var (
	springRoute  = regexp.MustCompile(`@(Get|Post|Put|Delete|Patch|Request)Mapping\b(?:\s*\((.*))?`)
	springMethod = regexp.MustCompile(`RequestMethod\.(\w+)`)
	nestRoute    = regexp.MustCompile(`@(Controller|Get|Post|Put|Delete|Patch|All)\(\s*(?:['"` + "`" + `]([^'"` + "`" + `]*)['"` + "`" + `])?`)
	classLine    = regexp.MustCompile(`\b(?:class|interface)\s+\w`)
	pyRoute      = regexp.MustCompile(`^\s*@(\w+)\.(get|post|put|delete|patch|route)\(\s*(?:path\s*=\s*)?["'](/?[^"']*)["']`)
	callRoute    = regexp.MustCompile(`\b(\w+)(?:\(\))?\.(GET|POST|PUT|PATCH|DELETE|Any|Get|Post|Put|Patch|Delete|Handle|HandleFunc|get|post|put|patch|delete|all)\(\s*["'` + "`" + `](?:(GET|POST|PUT|PATCH|DELETE) )?(/[^"'` + "`" + `\s]*)["'` + "`" + `]\s*,(.*)`)
	laravelRoute = regexp.MustCompile(`\bRoute::(get|post|put|patch|delete|any)\(\s*['"](/?[^'"]*)['"]`)
	routePrefix  = regexp.MustCompile(`\b(\w+)\s*(?::=|=)\s*(?:(\w+)\.Group\(\s*"([^"]*)"|\w*(?:APIRouter|Blueprint)\(.*prefix\s*=\s*["']([^"']*)["'])`)
	nextRoute    = regexp.MustCompile(`(?:^|/)(?:app/(api/.*)/route|pages/(api/.*?)(?:/index)?)\.[jt]sx?$`)
	nextMethod   = regexp.MustCompile(`^export\s+(?:async\s+)?(?:function|const)\s+(GET|POST|PUT|PATCH|DELETE)\b`)
	quoted       = regexp.MustCompile(`"([^"]*)"|'([^']*)'|` + "`([^`]*)`")
	lastName     = regexp.MustCompile(`(\w+)(?:\(\))?\s*\)*\s*[;,]?\s*$`)

	// client names what sends requests rather than answering them.
	client = regexp.MustCompile(`(?i)client|http$|axios|resty|request|fetch|agent|^api$|proxy`)

	joined    = regexp.MustCompile(`["'` + "`" + `]\s*\+\s*[^"'` + "`" + `+]+\s*\+\s*["'` + "`" + `]`) // "a/" + id + "/b"
	continued = regexp.MustCompile(`/(["'` + "`" + `])\s*\+`)                                          // "a/" + id
	configURL = regexp.MustCompile(`[:=]\s*["']?((?:https?://|\$\{)[^\s"']+)`)
)

func httpConnections(relPath, lang, content string) []Connection {
	var found []Connection
	add := func(line int, provides bool, method, path, handler string) {
		name, fixed := normalizePath(path)
		if name == "" || (!provides && fixed < 2) {
			return
		}
		c := Connection{Kind: "http", Provides: provides, Name: name, Method: strings.ToUpper(method), Handler: handler, Line: line}
		if !slices.Contains(found, c) {
			found = append(found, c)
		}
	}
	slashed := filepath.ToSlash(relPath)
	if m := nextRoute.FindStringSubmatch(slashed); m != nil {
		path, routed := "/"+m[1]+m[2], false
		for i, line := range strings.Split(content, "\n") {
			if m := nextMethod.FindStringSubmatch(line); m != nil {
				add(i, true, m[1], path, m[1])
				routed = true
			}
		}
		if !routed {
			add(0, true, "", path, "")
		}
	}

	spring := (lang == "Java" || lang == "Kotlin") && strings.Contains(content, "Mapping")
	feign := spring && strings.Contains(content, "@FeignClient")
	nest := lang == "TypeScript" && strings.Contains(content, "@Controller(")
	config := !codeLangs[lang]
	prefixes := map[string]string{} // of router variables
	base := ""                      // path of the class around a method
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if len(line) > 2000 || !strings.ContainsAny(line, "/@") {
			continue // generated, or nothing to find
		}
		if config {
			for _, m := range configURL.FindAllStringSubmatch(line, -1) {
				add(i, false, "", m[1], "")
			}
			continue
		}
		if isCommentLine(line) {
			continue
		}
		if spring {
			if m := springRoute.FindStringSubmatch(line); m != nil {
				args, method := m[2], m[1]
				// The arguments may continue on the next lines.
				for n := 1; m[2] != "" && !strings.Contains(args, ")") && n <= 4 && i+n < len(lines); n++ {
					args += lines[i+n]
				}
				if method == "Request" {
					method = ""
					if rm := springMethod.FindStringSubmatch(args); rm != nil {
						method = rm[1]
					}
				}
				paths := springPaths(args)
				if m[1] == "Request" && aboveClass(lines[i+1:]) {
					base = paths[0]
					continue
				}
				for _, path := range paths {
					add(i, !feign, method, base+"/"+path, "")
				}
				continue
			}
		}
		if nest {
			if m := nestRoute.FindStringSubmatch(line); m != nil {
				if m[1] == "Controller" {
					base = m[2]
				} else {
					add(i, true, strings.TrimPrefix(m[1], "All"), base+"/"+m[2], "")
				}
				continue
			}
		}
		if m := routePrefix.FindStringSubmatch(line); m != nil {
			prefixes[m[1]] = prefixes[m[2]] + "/" + m[3] + m[4]
			continue
		}
		if m := pyRoute.FindStringSubmatch(line); m != nil && lang == "Python" {
			add(i, true, strings.TrimPrefix(m[2], "route"), prefixes[m[1]]+"/"+m[3], "")
			continue
		}
		if m := laravelRoute.FindStringSubmatch(line); m != nil && lang == "PHP" {
			add(i, true, strings.TrimPrefix(m[1], "any"), m[2], "")
			continue
		}
		if m := callRoute.FindStringSubmatch(line); len(m) > 0 && routes(lang) && !client.MatchString(m[1]) {
			method := m[2]
			if m[3] != "" {
				method = m[3]
			} else if slices.Contains([]string{"Any", "Handle", "HandleFunc", "all"}, method) {
				method = ""
			}
			handler := ""
			if h := lastName.FindStringSubmatch(m[5]); h != nil {
				handler = h[1]
			}
			add(i, true, method, prefixes[m[1]]+"/"+m[4], handler)
			continue
		}
		if strings.Contains(line, "+") {
			line = continued.ReplaceAllString(joined.ReplaceAllString(line, "{}"), "/{}$1 +")
		}
		for _, m := range quoted.FindAllStringSubmatch(line, -1) {
			if text := m[1] + m[2] + m[3]; strings.Contains(text, "/") && !strings.ContainsAny(text, " \t<>\\") {
				add(i, false, "", text, "")
			}
		}
	}
	return found
}

// routes reports whether web frameworks of a language register endpoints by a
// call like r.GET("/path", handler).
func routes(lang string) bool {
	return lang == "Go" || lang == "JavaScript" || lang == "TypeScript"
}

func isCommentLine(line string) bool {
	line = strings.TrimSpace(line)
	return strings.HasPrefix(line, "//") || strings.HasPrefix(line, "*") || strings.HasPrefix(line, "/*") || strings.HasPrefix(line, "#")
}

// springPaths returns the paths in the arguments of a mapping, or one empty path.
func springPaths(args string) []string {
	if i := strings.Index(args, "produces"); i >= 0 {
		args = args[:i]
	}
	if i := strings.Index(args, "consumes"); i >= 0 {
		args = args[:i]
	}
	var paths []string
	for _, m := range quoted.FindAllStringSubmatch(args, -1) {
		paths = append(paths, m[1])
	}
	if len(paths) == 0 {
		return []string{""}
	}
	return paths
}

// aboveClass reports whether an annotation belongs to a class: that is what
// follows before a line that ends or opens a statement.
func aboveClass(lines []string) bool {
	for _, line := range lines[:min(len(lines), 12)] {
		if classLine.MatchString(line) {
			return true
		}
		if text := strings.TrimSpace(line); !strings.HasPrefix(text, "@") && strings.HasSuffix(text, "{") {
			return false
		}
	}
	return false
}

var (
	pathParam = regexp.MustCompile(`^:|[{}$*%<>\[\]]`)
	urlHost   = regexp.MustCompile(`^[a-z]+://[^/]*`)
	pathWord  = regexp.MustCompile(`^[\w.~@-]+$`)
)

// normalizePath reduces a URL or path to its path with {} for every parameter,
// so that both ends of a call are written the same way. fixed counts the other
// segments. It returns "" for text that is no path.
func normalizePath(text string) (path string, fixed int) {
	text = urlHost.ReplaceAllString(text, "")
	text, _, _ = strings.Cut(text, "?")
	text, _, _ = strings.Cut(text, "#")
	if !strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "$") && !strings.HasPrefix(text, "{") && !strings.HasPrefix(text, "%s/") {
		return "", 0
	}
	// Inside ${...} a slash does not separate segments.
	text = templateValue.ReplaceAllString(text, "{}")
	var segments []string
	for _, segment := range strings.Split(text, "/") {
		switch {
		case segment == "":
			continue
		case pathParam.MatchString(segment):
			if len(segments) == 0 && !strings.HasPrefix(text, "/") {
				continue // the host
			}
			segment = "{}"
		case !pathWord.MatchString(segment):
			return "", 0
		default:
			fixed++
		}
		segments = append(segments, segment)
	}
	if len(segments) == 0 {
		return "", 0
	}
	return "/" + strings.Join(segments, "/"), fixed
}

var templateValue = regexp.MustCompile(`\$\{[^}]*\}|\{\{[^}]*\}\}`)

// manifests read the files that name a package and what it depends on.
var manifests = map[string]func(content string) []Connection{
	"go.mod":           goMod,
	"package.json":     packageJSON,
	"pom.xml":          pomXML,
	"build.gradle":     gradle,
	"build.gradle.kts": gradle,
	"requirements.txt": requirements,
	"pyproject.toml":   func(content string) []Connection { return tomlPackages("pypi", content) },
	"Cargo.toml":       func(content string) []Connection { return tomlPackages("crates", content) },
}

func eachLine(content, ecosystem string, find func(line string) (name string, provides bool)) []Connection {
	var found []Connection
	for i, line := range strings.Split(content, "\n") {
		if name, provides := find(line); name != "" {
			found = append(found, Connection{Kind: "package", Provides: provides, Name: ecosystem + ":" + name, Line: i})
		}
	}
	return found
}

func goMod(content string) []Connection {
	return eachLine(content, "go", func(line string) (string, bool) {
		fields := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "require "))
		switch {
		case len(fields) == 2 && fields[0] == "module":
			return strings.Trim(fields[1], `"`), true
		case len(fields) >= 2 && strings.HasPrefix(fields[1], "v") && strings.Contains(fields[0], "."):
			return fields[0], false
		}
		return "", false
	})
}

func packageJSON(content string) []Connection {
	var manifest struct {
		Name                                                                  string
		Dependencies, DevDependencies, PeerDependencies, OptionalDependencies map[string]any
	}
	if json.Unmarshal([]byte(content), &manifest) != nil {
		return nil
	}
	lines := strings.Split(content, "\n")
	add := func(found []Connection, name string, provides bool) []Connection {
		line := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, `"`+name+`"`) })
		return append(found, Connection{Kind: "package", Provides: provides, Name: "npm:" + name, Line: max(line, 0)})
	}
	var found []Connection
	if manifest.Name != "" {
		found = add(found, manifest.Name, true)
	}
	used := map[string]bool{}
	for _, deps := range []map[string]any{manifest.Dependencies, manifest.DevDependencies, manifest.PeerDependencies, manifest.OptionalDependencies} {
		for name := range deps {
			if !used[name] {
				used[name] = true
				found = add(found, name, false)
			}
		}
	}
	return found
}

var pomArtifact = regexp.MustCompile(`<artifactId>\s*([^<\s]+)\s*</artifactId>`)

// pomXML takes the artifact outside of any nested element for the project's own.
func pomXML(content string) []Connection {
	section := "" // the outermost element that names other artifacts
	return eachLine(content, "maven", func(line string) (string, bool) {
		for _, name := range []string{"parent", "dependencies", "dependencyManagement", "build", "profiles", "reporting"} {
			if section == "" && strings.Contains(line, "<"+name+">") {
				section = name
			}
			if section == name && strings.Contains(line, "</"+name+">") {
				section = ""
				return "", false
			}
		}
		if m := pomArtifact.FindStringSubmatch(line); m != nil && section != "build" && section != "reporting" {
			return m[1], section == ""
		}
		return "", false
	})
}

var gradleDependency = regexp.MustCompile(`^\s*\w*(?:[iI]mplementation|api|[cC]ompile(?:Only)?|[rR]untimeOnly)\b[\s(]+(?:project\()?["'](?:[\w.-]+)?:([\w.-]+)`)

func gradle(content string) []Connection {
	return eachLine(content, "maven", func(line string) (string, bool) {
		if m := gradleDependency.FindStringSubmatch(line); m != nil {
			return m[1], false
		}
		return "", false
	})
}

var requirement = regexp.MustCompile(`^([A-Za-z0-9][\w.-]*)`)

func pypiName(name string) string {
	return strings.NewReplacer("_", "-", ".", "-").Replace(strings.ToLower(name))
}

func requirements(content string) []Connection {
	return eachLine(content, "pypi", func(line string) (string, bool) {
		if m := requirement.FindStringSubmatch(line); m != nil {
			return pypiName(m[1]), false
		}
		return "", false
	})
}

var (
	tomlSection = regexp.MustCompile(`^\s*\[+([^\]]+)\]+`)
	tomlKey     = regexp.MustCompile(`^\s*["']?([\w.-]+)["']?\s*=\s*(.*)`)
	tomlItem    = regexp.MustCompile(`["']([A-Za-z0-9][\w.-]*)`)
)

func tomlPackages(ecosystem, content string) []Connection {
	section, inList := "", false
	return eachLine(content, ecosystem, func(line string) (string, bool) {
		if m := tomlSection.FindStringSubmatch(line); m != nil && !inList {
			section = m[1]
			return "", false
		}
		if inList {
			inList = !strings.HasPrefix(strings.TrimSpace(line), "]")
			if m := tomlItem.FindStringSubmatch(line); m != nil {
				return pypiName(m[1]), false
			}
			return "", false
		}
		m := tomlKey.FindStringSubmatch(line)
		if m == nil {
			return "", false
		}
		switch {
		case m[1] == "name" && (section == "project" || section == "package" || section == "tool.poetry"):
			return strings.Trim(strings.TrimSpace(m[2]), `"'`), true
		case m[1] == "dependencies" && section == "project":
			inList = !strings.Contains(m[2], "]")
		case strings.HasSuffix(section, "dependencies") && m[1] != "python":
			return m[1], false
		}
		return "", false
	})
}
