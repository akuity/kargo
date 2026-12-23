package database

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMuxStatements(t *testing.T) {
	files, err := filepath.Glob("*.sql.go")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	var want []string
	fset := token.NewFileSet()
	for _, file := range files {
		f, parseErr := parser.ParseFile(fset, file, nil, 0)
		require.NoError(t, parseErr)
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Values) != 1 {
					continue
				}
				lit, ok := vs.Values[0].(*ast.BasicLit)
				if ok && strings.HasPrefix(lit.Value, "`-- name:") {
					want = append(want, vs.Names[0].Name)
				}
			}
		}
	}
	var got []string
	f, err := parser.ParseFile(fset, "mux_statements.go", nil, 0)
	require.NoError(t, err)
	ast.Inspect(f, func(n ast.Node) bool {
		if cl, ok := n.(*ast.CompositeLit); ok {
			for _, elt := range cl.Elts {
				if id, ok := elt.(*ast.Ident); ok {
					got = append(got, id.Name)
				}
			}
		}
		return true
	})
	require.ElementsMatch(t, want, got, "muxStatements must list every sqlc statement")
}
