package indexer

import (
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/cryskram/relith/internal/db"
)

// maxImportHeader is how much of a file is searched for imports.
const maxImportHeader = 64 * 1024

var (
	goModuleRe    = regexp.MustCompile(`(?m)^module\s+"?([^\s"]+)`)
	jsImportRe    = regexp.MustCompile(`\b(?:from|import|require)\s*\(?\s*['"]([^'"\n]+)['"]`)
	pyImportRe    = regexp.MustCompile(`(?m)^\s*import\s+([^#\n]+)`)
	pyFromRe      = regexp.MustCompile(`(?m)^\s*from\s+(\S+)\s+import`)
	rustUseRe     = regexp.MustCompile(`(?m)^\s*(?:pub\s+)?use\s+((?:crate|super)::[\w:]+)`)
	javaImportRe  = regexp.MustCompile(`(?m)^\s*import\s+(?:static\s+)?([\w.]+)`)
	csharpUsingRe = regexp.MustCompile(`(?m)^\s*using\s+([\w.]+)\s*;`)
	phpUseRe      = regexp.MustCompile(`(?m)^\s*use\s+(?:function\s+|const\s+)?([\w\\]+)(?:\s+as\s+\w+)?\s*;`)

	packageDeclRe = map[string]*regexp.Regexp{
		"Java":   regexp.MustCompile(`(?m)^\s*package\s+([\w.]+)`),
		"Kotlin": regexp.MustCompile(`(?m)^\s*package\s+([\w.]+)`),
		"C#":     regexp.MustCompile(`(?m)^\s*namespace\s+([\w.]+)`),
		"PHP":    regexp.MustCompile(`(?m)^\s*namespace\s+([\w\\]+)\s*;`),
	}
)

// importResolver maps import statements to indexed files of one repository.
type importResolver struct {
	root      string
	docs      map[string]db.Document
	goModules map[string]string   // module path to its directory
	goPackage map[string]string   // directory to the file standing in for the package
	classes   map[string][]string // file name to the Java and Kotlin files with it
	js        *jsModules          // nil until a file needs it
}

func newImportResolver(root string, docs map[string]db.Document) *importResolver {
	r := &importResolver{root: root, docs: docs, goModules: map[string]string{}, goPackage: map[string]string{}, classes: map[string][]string{}}
	for path := range docs {
		dir, name := filepath.Dir(path), filepath.Base(path)
		if name == "go.mod" {
			if content, err := ReadFileContent(filepath.Join(root, path), 1<<20); err == nil {
				if m := goModuleRe.FindStringSubmatch(content); m != nil {
					r.goModules[m[1]] = dir
				}
			}
		}
		if ext := filepath.Ext(name); ext == ".java" || ext == ".kt" {
			r.classes[name] = append(r.classes[name], path)
		}
		if filepath.Ext(name) == ".go" && !strings.HasSuffix(name, "_test.go") {
			if best, ok := r.goPackage[dir]; !ok || betterGoFile(path, best) {
				r.goPackage[dir] = path
			}
		}
	}
	return r
}

// betterGoFile prefers the file named after its package, then name order.
func betterGoFile(a, b string) bool {
	named := func(path string) bool {
		return strings.TrimSuffix(filepath.Base(path), ".go") == filepath.Base(filepath.Dir(path))
	}
	if named(a) != named(b) {
		return named(a)
	}
	return a < b
}

func (r *importResolver) importEdges(doc db.Document) ([]GraphEdge, error) {
	targets, err := r.importTargets(doc)
	if err != nil {
		return nil, err
	}
	var edges []GraphEdge
	seen := map[int64]bool{doc.ID: true}
	for _, path := range targets {
		target, ok := r.docs[path]
		if !ok || seen[target.ID] {
			continue
		}
		seen[target.ID] = true
		edges = append(edges, GraphEdge{SourceDocID: doc.ID, TargetDocID: target.ID, Kind: "imports", Weight: 1})
	}
	return edges, nil
}

func (r *importResolver) importTargets(doc db.Document) ([]string, error) {
	lang := doc.Language.String
	if !importCapableLang(lang) {
		return nil, nil
	}
	fullPath := filepath.Join(r.root, doc.Path)
	if lang == "Go" {
		return r.goImports(fullPath)
	}

	f, err := os.Open(fullPath)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", doc.Path, err)
	}
	defer f.Close()
	header, err := io.ReadAll(io.LimitReader(f, maxImportHeader))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", doc.Path, err)
	}
	content := string(header)

	var targets []string
	each := func(re *regexp.Regexp, resolve func(name string) string) {
		for _, m := range re.FindAllStringSubmatch(content, -1) {
			targets = append(targets, resolve(m[1]))
		}
	}
	dir := filepath.Dir(doc.Path)
	switch lang {
	case "JavaScript", "TypeScript":
		if r.js == nil {
			r.js = newJSModules(r)
		}
		each(jsImportRe, func(name string) string { return r.js.resolve(dir, name) })
	case "Python":
		each(pyFromRe, func(name string) string { return r.pyModule(dir, name) })
		for _, m := range pyImportRe.FindAllStringSubmatch(content, -1) {
			for _, name := range strings.Split(m[1], ",") {
				if fields := strings.Fields(name); len(fields) > 0 {
					targets = append(targets, r.pyModule(dir, fields[0]))
				}
			}
		}
	case "Rust":
		each(rustUseRe, func(name string) string { return r.rustModule(doc.Path, name) })
	default:
		srcRoot := sourceRootFromPackage(doc.Path, ownPackageDecl(content, lang), lang)
		switch lang {
		case "Java", "Kotlin":
			each(javaImportRe, func(name string) string { return r.javaClass(srcRoot, name) })
		case "C#":
			each(csharpUsingRe, func(name string) string { return r.packageFile(srcRoot, name, ".cs") })
		case "PHP":
			each(phpUseRe, func(name string) string { return r.phpClass(srcRoot, name) })
		}
	}
	return targets, nil
}

// firstIndexed returns the first candidate that is an indexed file, or "".
func (r *importResolver) firstIndexed(candidates ...string) string {
	for _, c := range candidates {
		if _, ok := r.docs[c]; ok {
			return c
		}
	}
	return ""
}

func (r *importResolver) goImports(fullPath string) ([]string, error) {
	// A file with a syntax error still yields the imports before the error.
	f, err := parser.ParseFile(token.NewFileSet(), fullPath, nil, parser.ImportsOnly)
	if f == nil {
		return nil, err
	}
	var targets []string
	for _, spec := range f.Imports {
		importPath := strings.Trim(spec.Path.Value, "\"`")
		module := ""
		for m := range r.goModules {
			if len(m) > len(module) && (importPath == m || strings.HasPrefix(importPath, m+"/")) {
				module = m
			}
		}
		if module == "" {
			continue
		}
		pkgDir := filepath.Join(r.goModules[module], strings.TrimPrefix(importPath, module))
		targets = append(targets, r.goPackage[pkgDir])
	}
	return targets, nil
}

func (r *importResolver) jsModule(path string) string {
	// TypeScript sources import "./a.js" and mean a.ts.
	stem := path
	if slices.Contains([]string{".js", ".jsx", ".mjs"}, filepath.Ext(path)) {
		stem = strings.TrimSuffix(path, filepath.Ext(path))
	}
	candidates := []string{path}
	for _, base := range []string{stem, filepath.Join(path, "index")} {
		for _, ext := range []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".vue", ".svelte"} {
			candidates = append(candidates, base+ext)
		}
	}
	return r.firstIndexed(candidates...)
}

func (r *importResolver) pyModule(dir, name string) string {
	find := func(base string) string {
		return r.firstIndexed(base+".py", filepath.Join(base, "__init__.py"))
	}
	module := strings.TrimLeft(name, ".")
	path := strings.ReplaceAll(module, ".", string(filepath.Separator))
	if level := len(name) - len(module); level > 0 {
		for range level - 1 {
			dir = filepath.Dir(dir)
		}
		return find(filepath.Join(dir, path))
	}
	// Any enclosing directory may be on sys.path (src layouts, monorepos).
	for {
		if found := find(filepath.Join(dir, path)); found != "" || dir == "." {
			return found
		}
		dir = filepath.Dir(dir)
	}
}

func (r *importResolver) rustModule(relPath, name string) string {
	dir := filepath.Dir(relPath)
	segments := strings.Split(strings.Trim(name, ":"), "::")
	if segments[0] == "crate" {
		for filepath.Base(dir) != "src" && dir != "." {
			dir = filepath.Dir(dir)
		}
	} else if filepath.Base(relPath) == "mod.rs" {
		dir = filepath.Dir(dir)
	}
	// The path may end in items rather than modules; try the longest match first.
	for n := len(segments); n > 1; n-- {
		base := filepath.Join(append([]string{dir}, segments[1:n]...)...)
		if found := r.firstIndexed(base+".rs", filepath.Join(base, "mod.rs")); found != "" {
			return found
		}
	}
	return ""
}

func (r *importResolver) packageFile(srcRoot, name, ext string) string {
	path := strings.ReplaceAll(name, ".", string(filepath.Separator)) + ext
	return r.firstIndexed(filepath.Join(srcRoot, path), path)
}

// javaClass finds the file of an imported class, in the same source root if it
// is there, or else in that of another module. The name may go on after the
// class, with a nested class or a static member.
func (r *importResolver) javaClass(srcRoot, name string) string {
	for range 3 {
		path := strings.ReplaceAll(name, ".", string(filepath.Separator))
		best := ""
		for _, ext := range []string{".java", ".kt"} {
			for _, candidate := range r.classes[filepath.Base(path)+ext] {
				if candidate == filepath.Join(srcRoot, path+ext) {
					return candidate
				}
				if strings.HasSuffix("/"+filepath.ToSlash(candidate), "/"+filepath.ToSlash(path)+ext) && (best == "" || candidate < best) {
					best = candidate
				}
			}
		}
		if best != "" {
			return best
		}
		cut := strings.LastIndex(name, ".")
		if cut < 0 {
			break
		}
		name = name[:cut]
	}
	return ""
}

func (r *importResolver) phpClass(srcRoot, name string) string {
	path := strings.ReplaceAll(name, `\`, string(filepath.Separator)) + ".php"
	// Legacy layouts lowercase directory names while keeping the class case.
	lower := filepath.Join(strings.ToLower(filepath.Dir(path)), filepath.Base(path))
	return r.firstIndexed(filepath.Join(srcRoot, path), path, filepath.Join(srcRoot, lower), lower)
}

// importCapableLang reports whether explicit import edges are extracted for a
// language. All others still get reference edges.
func importCapableLang(lang string) bool {
	switch lang {
	case "Go", "JavaScript", "TypeScript", "Python", "Rust", "Java", "Kotlin", "C#", "PHP":
		return true
	}
	return false
}

// ownPackageDecl returns the package/namespace declared by the file itself for
// languages where imports are package-relative, or "" when not applicable.
func ownPackageDecl(content, lang string) string {
	re, ok := packageDeclRe[lang]
	if !ok {
		return ""
	}
	if m := re.FindStringSubmatch(content); m != nil {
		return m[1]
	}
	return ""
}

// sourceRootFromPackage reconstructs the source root directory of a file from its
// package/namespace declaration. E.g. src/main/java/com/example/Main.java with
// "package com.example;" yields src/main/java. Returns "" when it cannot be derived.
func sourceRootFromPackage(relPath, pkg, lang string) string {
	if pkg == "" || relPath == "." {
		return ""
	}
	sep := "."
	if lang == "PHP" {
		sep = "\\"
	}
	dir := filepath.Dir(relPath)
	parts := strings.Split(pkg, sep)
	for i := len(parts) - 1; i >= 0; i-- {
		if filepath.Base(dir) != parts[i] {
			return ""
		}
		dir = filepath.Dir(dir)
	}
	return dir
}
