package contract

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// refusalCodes are the codes of a refusal the caller may be able to act on:
// one code stands for many conditions, so the code alone does not say what to
// do next.
var refusalCodes = map[string]bool{
	"CodeFailedPrecondition": true,
	"CodeResourceExhausted":  true,
	"CodeAlreadyExists":      true,
	"CodeAborted":            true,
}

// TestEveryRefusalCarriesAReason proves that a refusal built by hand with one
// of refusalCodes goes through rpcerr.WithReason, so a client tells one
// refusal from another by its ErrorReason and never by its message. Domain
// errors get theirs from apiutil.RegisterError, and a capability's from
// auth.capabilityError.
func TestEveryRefusalCarriesAReason(t *testing.T) {
	t.Parallel()

	root := repoPath(t, "internal")
	built := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		reasoned := map[ast.Expr]bool{}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && strings.HasPrefix(sel.Sel.Name, "WithReason") {
				reasoned[call.Args[0]] = true
				return true
			}
			code, ok := call.Args[0].(*ast.SelectorExpr)
			if !ok || !refusalCodes[code.Sel.Name] || !buildsError(call.Fun) {
				return true
			}
			built++
			if !reasoned[call] {
				t.Errorf("%s: a %s refusal without a reason; wrap it in rpcerr.WithReason, adding a value to common/v1/error_reason.proto when none fits",
					fset.Position(call.Pos()), code.Sel.Name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if built == 0 {
		t.Fatal("found no refusal at all: the check no longer matches how they are built")
	}
}

// buildsError reports whether fun is one of the constructors of a Connect
// error: connect.NewError, connect.Errorf or rpcerr.New.
func buildsError(fun ast.Expr) bool {
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	switch pkg.Name + "." + sel.Sel.Name {
	case "connect.NewError", "connect.Errorf", "rpcerr.New":
		return true
	}
	return false
}
