package chunker

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
)

// GoChunkerAST returns nil when the file does not parse.
func GoChunkerAST(content string) []Chunk {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", content, parser.ParseComments)
	if err != nil {
		return nil
	}

	var decls []declInfo
	add := func(node ast.Node, doc *ast.CommentGroup, kind string, names ...*ast.Ident) {
		start := node.Pos()
		if doc != nil {
			start = doc.Pos()
		}
		// Unadjusted positions, so that //line directives cannot move us.
		d := declInfo{
			line:    fset.PositionFor(start, false).Line - 1,
			endLine: fset.PositionFor(node.End(), false).Line,
		}
		for _, name := range names {
			if name.Name == "_" {
				continue
			}
			pos := fset.PositionFor(name.Pos(), false)
			d.symbols = append(d.symbols, Symbol{Name: name.Name, Kind: kind, Line: pos.Line - 1, Col: pos.Column - 1})
		}
		decls = append(decls, d)
	}

	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			kind := "function"
			if d.Recv != nil {
				kind = "method"
			}
			add(d, d.Doc, kind, d.Name)
		case *ast.GenDecl:
			grouped := d.Lparen.IsValid()
			for _, spec := range d.Specs {
				var node ast.Node = d
				if grouped {
					node = spec
				}
				doc := d.Doc
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if grouped {
						doc = s.Doc
					}
					kind := "type"
					switch s.Type.(type) {
					case *ast.StructType:
						kind = "struct"
					case *ast.InterfaceType:
						kind = "interface"
					}
					add(node, doc, kind, s.Name)
				case *ast.ValueSpec:
					if grouped {
						doc = s.Doc
					}
					kind := "variable"
					if d.Tok == token.CONST {
						kind = "constant"
					}
					add(node, doc, kind, s.Names...)
				}
			}
		}
	}
	return buildChunks(strings.Split(content, "\n"), decls)
}
