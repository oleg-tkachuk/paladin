package contract

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// connectImport is the package whose NewServer builds an RPC server.
const connectImport = "connectrpc.com/connect/v2"

// planeCount is how many servers of the process take requests from outside:
// the data, IAM and admin planes.
const planeCount = 3

// requestGuards are the interceptors every plane checks a request with, in the
// order they must run, each by the expressions that install it.
var requestGuards = []struct {
	what  string
	exprs []string
}{
	{"the refusal of control characters", []string{"middleware.RefuseControlText()", "shared.refuseControlText"}},
	{"protovalidate", []string{"validateInterceptor", "shared.validate"}},
}

// unguardedServers build a server without the guards on purpose, by path under
// backend/.
var unguardedServers = map[string]string{
	"internal/app/grpc_standards.go":            "health and reflection: no RPC of the contract, no store, no principal",
	"internal/api/unary/unarytest/unarytest.go": "a test helper: the caller names the interceptors under test",
}

// TestEveryServerGuardsItsRequests proves that no server is built without the
// checks that stand between a request and its handler. Each plane lists its
// interceptors by hand, so a new one, or an edit to one of the lists, can leave
// a check out and every RPC still answers.
func TestEveryServerGuardsItsRequests(t *testing.T) {
	t.Parallel()

	root := repoPath(t)
	guarded := 0
	exempt := map[string]bool{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, call := range newServerCalls(file) {
			if _, ok := unguardedServers[rel]; ok {
				exempt[rel] = true
				continue
			}
			guarded++
			for _, problem := range missingGuards(call) {
				t.Errorf("%s:%d: the server %s", rel, fset.Position(call.Pos()).Line, problem)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if guarded < planeCount {
		t.Errorf("found %d servers, want at least the %d planes: the check no longer sees them", guarded, planeCount)
	}
	for path := range unguardedServers {
		if !exempt[path] {
			t.Errorf("unguardedServers names %s, which builds no server", path)
		}
	}
}

// newServerCalls are the calls of connect's NewServer in file.
func newServerCalls(file *ast.File) []*ast.CallExpr {
	name := ""
	for _, imp := range file.Imports {
		if path, err := strconv.Unquote(imp.Path.Value); err != nil || path != connectImport {
			continue
		}
		name = "connect"
		if imp.Name != nil {
			name = imp.Name.Name
		}
	}
	if name == "" {
		return nil
	}
	var calls []*ast.CallExpr
	ast.Inspect(file, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && types.ExprString(call.Fun) == name+".NewServer" {
			calls = append(calls, call)
		}
		return true
	})
	return calls
}

// missingGuards says which of requestGuards the server call builds lacks, or
// runs out of order. Connect runs the first interceptor listed first.
func missingGuards(call *ast.CallExpr) []string {
	args := make([]string, len(call.Args))
	for i, arg := range call.Args {
		args[i] = types.ExprString(arg)
	}
	var problems []string
	last := -1
	for _, guard := range requestGuards {
		at := slices.IndexFunc(args, func(arg string) bool { return slices.Contains(guard.exprs, arg) })
		switch {
		case at < 0:
			problems = append(problems, "does not install "+guard.what)
		case at < last:
			problems = append(problems, "installs "+guard.what+" ahead of the guard that must precede it")
		default:
			last = at
		}
	}
	return problems
}

func TestMissingGuards(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]int{
		"connect.NewServer(otel, shared.refuseControlText, gate, shared.validate)":      0,
		"connect.NewServer(middleware.RefuseControlText(), validateInterceptor, audit)": 0,
		"connect.NewServer()":                                          2,
		"connect.NewServer(shared.validate)":                           1,
		"connect.NewServer(shared.refuseControlText)":                  1,
		"connect.NewServer(shared.validate, shared.refuseControlText)": 1,
	} {
		expr, err := parser.ParseExpr(src)
		if err != nil {
			t.Fatal(err)
		}
		if got := missingGuards(expr.(*ast.CallExpr)); len(got) != want {
			t.Errorf("missingGuards(%s) = %q, want %d problems", src, got, want)
		}
	}
}
