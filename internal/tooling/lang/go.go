package lang

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/scanner"
	"go/token"
	"strconv"
	"strings"
)

func outlineGo(path string, src []byte) FileOutline {
	out := FileOutline{File: path, Lang: "go"}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		var el scanner.ErrorList
		if errors.As(err, &el) {
			for _, e := range el {
				e.Pos.Filename = path
				out.Errors = append(out.Errors, e.Pos.String()+": "+e.Msg)
			}
		} else {
			out.Errors = append(out.Errors, err.Error())
		}
	}
	if file == nil {
		return out
	}
	out.Package = file.Name.Name
	for _, imp := range file.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err == nil {
			out.Imports = append(out.Imports, p)
		}
	}
	line := func(pos token.Pos) int { return fset.Position(pos).Line }
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			sym := Symbol{
				Name:     d.Name.Name,
				Line:     line(d.Pos()),
				Exported: ast.IsExported(d.Name.Name),
			}
			if d.Recv != nil && len(d.Recv.List) > 0 {
				sym.Kind = "method"
				sym.Receiver = exprString(fset, d.Recv.List[0].Type)
			} else {
				sym.Kind = "function"
			}
			sig := exprString(fset, d.Type)
			sym.Signature = truncate(collapse(sig), 140)
			out.Symbols = append(out.Symbols, sym)
		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					kind := "type"
					switch ts.Type.(type) {
					case *ast.StructType:
						kind = "struct"
					case *ast.InterfaceType:
						kind = "interface"
					}
					out.Symbols = append(out.Symbols, Symbol{
						Name:      ts.Name.Name,
						Kind:      kind,
						Line:      line(ts.Pos()),
						Exported:  ast.IsExported(ts.Name.Name),
						Signature: "type " + ts.Name.Name + " " + truncate(collapse(exprString(fset, ts.Type)), 100),
					})
				}
			case token.CONST, token.VAR:
				kind := "var"
				if d.Tok == token.CONST {
					kind = "const"
				}
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for _, name := range vs.Names {
						if name.Name == "_" {
							continue
						}
						out.Symbols = append(out.Symbols, Symbol{
							Name:     name.Name,
							Kind:     kind,
							Line:     line(name.Pos()),
							Exported: ast.IsExported(name.Name),
						})
					}
				}
			}
		}
	}
	return out
}

func exprString(fset *token.FileSet, node any) string {
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, fset, node); err != nil {
		return ""
	}
	return buf.String()
}

func collapse(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func checkGo(path string, src []byte) []Diagnostic {
	var diags []Diagnostic
	fset := token.NewFileSet()
	_, err := parser.ParseFile(fset, path, src, parser.AllErrors)
	if err != nil {
		var el scanner.ErrorList
		if errors.As(err, &el) {
			for _, e := range el {
				diags = append(diags, Diagnostic{
					File: path, Lang: "go", Line: e.Pos.Line, Column: e.Pos.Column,
					Severity: "error", Message: e.Msg,
				})
			}
		} else {
			diags = append(diags, Diagnostic{File: path, Lang: "go", Severity: "error", Message: err.Error()})
		}
	}
	return diags
}
