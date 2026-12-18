package featuretag

import (
	"go/ast"
	"strconv"
)

// isHandler reports whether fd is an entry point that entry_pkgs requires an
// annotation on: an exported method whose first parameter is context.Context.
// The receiver type may be unexported, as gRPC server types often are.
func isHandler(file *ast.File, fd *ast.FuncDecl) bool {
	if fd.Recv == nil || !fd.Name.IsExported() {
		return false
	}
	params := fd.Type.Params
	if params == nil || len(params.List) == 0 {
		return false
	}
	sel, ok := params.List[0].Type.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Context" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil || path != "context" {
			continue
		}
		name := "context"
		if imp.Name != nil {
			name = imp.Name.Name
		}
		return pkg.Name == name
	}
	return false
}
