package cop

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// visibleContext recomputes what a scope's counter caches, from the bindings
// of the scope and of every scope around it.
func visibleContext(s *contextScope, outerHasContext bool) bool {
	seen := make(map[string]bool)
	for ; s != nil; s = s.parent {
		for name, context := range s.names {
			if !seen[name] && context {
				return true
			}
			seen[name] = true
		}
	}
	return outerHasContext
}

// checkedContextVisitor compares the two after every step of a walk.
type checkedContextVisitor struct {
	t               *testing.T
	visitor         *contextVisitor
	outerHasContext bool
	steps           *int
}

func (c checkedContextVisitor) Visit(n ast.Node) ast.Visitor {
	next, _ := c.visitor.Visit(n).(*contextVisitor)
	scope := c.visitor.scope
	if next != nil {
		scope = next.scope
	}
	*c.steps++
	require.Equal(c.t, visibleContext(scope, c.outerHasContext), scope.hasContext(), "at %T", n)
	if next == nil {
		return nil
	}
	c.visitor = next
	return c
}

// checkContextScopes walks every function of src and returns the number of
// steps that it checked.
func checkContextScopes(t *testing.T, filename string, src any) int {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), filename, src, parser.SkipObjectResolution)
	require.NoError(t, err)
	steps := 0
	ast.Inspect(file, func(n ast.Node) bool {
		var typ *ast.FuncType
		var body *ast.BlockStmt
		switch fn := n.(type) {
		case *ast.FuncDecl:
			typ, body = fn.Type, fn.Body
		case *ast.FuncLit:
			typ, body = fn.Type, fn.Body
		default:
			return true
		}
		if body == nil {
			return false
		}
		for _, outerHasContext := range []bool{false, true} {
			// Prune like a caller that skips some subtrees: none, closures, or every third node.
			for _, prune := range []func(ast.Node, int) bool{
				func(ast.Node, int) bool { return false },
				func(n ast.Node, _ int) bool { _, closure := n.(*ast.FuncLit); return closure },
				func(_ ast.Node, visited int) bool { return visited%3 == 0 },
			} {
				scope := &contextScope{}
				if outerHasContext {
					scope.contexts = 1
				}
				scope.signature(typ)
				visited := 0
				visit := func(n ast.Node, _ bool) bool {
					visited++
					return n == nil || !prune(n, visited)
				}
				ast.Walk(checkedContextVisitor{t: t, visitor: &contextVisitor{scope: scope, visit: visit}, outerHasContext: outerHasContext, steps: &steps}, body)
			}
		}
		return false
	})
	return steps
}

func TestContextScopeCountsMatchBindings(t *testing.T) {
	t.Parallel()
	steps := checkContextScopes(t, "shadowing.go", `package p

func shadowing(ctx context.Context, other context.Context, values []int, ch chan int, value any) (result context.Context) {
	{
		ctx := 1
		_ = ctx
		{
			ctx := context.Background()
			_ = ctx
			other := 2
			_ = other
			type result int
		}
		type ctx string
	}
	for ctx := range values {
		_ = ctx
		for other, result := range values {
			_, _ = other, result
		}
	}
	for ctx = range values {
	}
	for ctx := context.Background(); ; {
		ctx, cancel := context.WithCancel(ctx)
		_, _ = ctx, cancel
		break
	}
	if ctx, other := 1, 2; ctx > other {
		result := 3
		_ = result
	} else if result := ctx; result > 0 {
		var ctx context.Context
		_ = ctx
	}
	switch ctx := value.(type) {
	case context.Context:
		_ = ctx
	case int, string:
		other := ctx
		_ = other
	default:
		var result = context.TODO()
		_ = result
	}
	switch other := 1; other {
	case 1:
		ctx := other
		_ = ctx
	}
	select {
	case ctx := <-ch:
		_ = ctx
	case other, ok := <-ch:
		_, _ = other, ok
	default:
		ctx, other, result := 1, 2, 3
		_, _, _ = ctx, other, result
	}
	_ = func(ctx int, other context.Context) (result int) {
		result, extra := 1, context.Background()
		_ = func() {
			other := extra
			ctx, extra := context.WithCancel(other)
			_, _ = ctx, extra
		}
		var ctx, other = 1, 2
		return result + ctx + other
	}
	var ctx, late = context.Background(), 1
	ctx, again := 1, context.TODO()
	_, _, _ = ctx, late, again
	return nil
}
`)
	require.Positive(t, steps)

	// This module's own sources stand in for ordinary code.
	files := 0
	require.NoError(t, filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		files++
		checkContextScopes(t, path, nil)
		return nil
	}))
	require.Greater(t, files, 100)
}
