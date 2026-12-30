package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Which file each call really goes to. Run in the module; prints file\ttarget.
func main() {
	root, _ := filepath.EvalSymlinks(os.Args[1])
	cmd := exec.Command("go", append([]string{"list", "-e", "-export", "-deps", "-json=ImportPath,Dir,GoFiles,Export,Standard,ImportMap"}, os.Args[2:]...)...)
	cmd.Dir = root
	cmd.Stderr = os.Stderr
	out, _ := cmd.StdoutPipe()
	cmd.Start()
	type pkg struct {
		ImportPath, Dir, Export string
		GoFiles                 []string
		ImportMap               map[string]string
	}
	var pkgs []pkg
	exports := map[string]string{}
	for d := json.NewDecoder(out); ; {
		var p pkg
		if d.Decode(&p) != nil {
			break
		}
		exports[p.ImportPath] = p.Export
		pkgs = append(pkgs, p)
	}
	rel := func(f string) string {
		f = strings.Replace(f, "$GOROOT/src", root, 1)
		if r, err := filepath.EvalSymlinks(f); err == nil {
			f = r
		}
		r, err := filepath.Rel(root, f)
		if err != nil || strings.HasPrefix(r, "..") {
			return ""
		}
		return r
	}
	for _, p := range pkgs {
		if rel(p.Dir) == "" || p.ImportPath == "unsafe" {
			continue
		}
		fset := token.NewFileSet()
		var files []*ast.File
		for _, f := range p.GoFiles {
			if a, err := parser.ParseFile(fset, filepath.Join(p.Dir, f), nil, 0); a != nil && err == nil {
				files = append(files, a)
			}
		}
		imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
			if m, ok := p.ImportMap[path]; ok {
				path = m
			}
			if exports[path] == "" {
				return nil, fmt.Errorf("no export data")
			}
			return os.Open(exports[path])
		})
		info := &types.Info{Uses: map[*ast.Ident]types.Object{}}
		conf := types.Config{Importer: imp, Error: func(error) {}, FakeImportC: true}
		conf.Check(p.ImportPath, fset, files, info)
		for _, f := range files {
			from := rel(fset.Position(f.Pos()).Filename)
			fmt.Printf("%s\t\n", from)
			ast.Inspect(f, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				fun := ast.Unparen(c.Fun)
				if ix, ok := fun.(*ast.IndexExpr); ok {
					fun = ix.X
				}
				var id *ast.Ident
				switch x := fun.(type) {
				case *ast.Ident:
					id = x
				case *ast.SelectorExpr:
					id = x.Sel
				}
				if id == nil {
					return true
				}
				if o := info.Uses[id]; o != nil && o.Pos().IsValid() {
					if to := rel(fset.Position(o.Pos()).Filename); to != "" && to != from {
						fmt.Printf("%s\t%s\n", from, to)
					}
				}
				return true
			})
		}
	}
}
