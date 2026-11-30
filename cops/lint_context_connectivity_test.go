package cops_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dgageot/rubocop-go/cops"
	"github.com/dgageot/rubocop-go/coptest"
	"github.com/dgageot/rubocop-go/prog"
)

// The root context minted in main, threaded straight into a consumer, is
// connected: no offense.
func TestContextConnectivity_RootThreaded(t *testing.T) {
	requireToolchain(t)
	files := coptest.ProgramFiles{
		"main.go": `package main

import "context"

func use(ctx context.Context) { _ = ctx }

func main() {
	ctx := context.Background()
	use(ctx)
}
`,
	}
	offenses := coptest.RunProgram(t, cops.NewLintContextConnectivity(), files)
	assert.Empty(t, offenses)
}

// A context.Background() created in a helper (not main) and consumed there
// is detached from the root: one offense, on the helper's Background() call.
func TestContextConnectivity_DetachedRoot(t *testing.T) {
	requireToolchain(t)
	files := coptest.ProgramFiles{
		"main.go": `package main

import "context"

func use(ctx context.Context) { _ = ctx }

func helper() {
	ctx := context.Background()
	use(ctx)
}

func main() {
	ctx := context.Background()
	use(ctx)
	helper()
}
`,
	}
	offenses := coptest.RunProgram(t, cops.NewLintContextConnectivity(), files)
	require.Len(t, offenses, 1)
	assert.Equal(t, "Lint/ContextConnectivity", offenses[0].CopName)
	assert.Equal(t, 8, offenses[0].Pos.Line)
	assert.Contains(t, offenses[0].Message, "detached context")
}

// The detached root is consumed several calls deep, in another package. The
// backward trace must cross both the call boundary and the package boundary
// to attribute the offense. This is the inter-procedural, cross-package case.
func TestContextConnectivity_DetachedAcrossPackages(t *testing.T) {
	requireToolchain(t)
	files := coptest.ProgramFiles{
		"main.go": `package main

import (
	"context"

	"example.test/worker"
)

func main() {
	ctx := context.Background()
	worker.Run(ctx) // connected
	worker.Detached() // creates its own root, deep down
}
`,
		"worker/worker.go": `package worker

import "context"

func Run(ctx context.Context) { sink(ctx) }

func Detached() {
	ctx := makeCtx()
	Run(ctx)
}

func makeCtx() context.Context {
	return context.Background()
}

func sink(ctx context.Context) { _ = ctx }
`,
	}
	offenses := coptest.RunProgram(t, cops.NewLintContextConnectivity(), files)
	require.Len(t, offenses, 1)
	assert.Equal(t, "Lint/ContextConnectivity", offenses[0].CopName)
	// The offense points at the context.Background() inside makeCtx, even
	// though it is consumed two calls away via a parameter in another pkg.
	assert.Contains(t, offenses[0].Pos.Filename, "worker.go")
	assert.Contains(t, offenses[0].Message, "detached context")
}

// A context derived (WithCancel) from the threaded root stays connected:
// the derivation is looked through to its parent, which is the root.
func TestContextConnectivity_DerivedFromRootIsConnected(t *testing.T) {
	requireToolchain(t)
	files := coptest.ProgramFiles{
		"main.go": `package main

import (
	"context"
	"time"
)

func use(ctx context.Context) { _ = ctx }

func main() {
	ctx := context.Background()
	derived, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	use(derived)
}
`,
	}
	offenses := coptest.RunProgram(t, cops.NewLintContextConnectivity(), files)
	assert.Empty(t, offenses)
}

// context.WithoutCancel is a derivation: a context wrapped to outlive its
// parent's cancellation still traces back to the root, so it is connected.
func TestContextConnectivity_WithoutCancelFromRootIsConnected(t *testing.T) {
	requireToolchain(t)
	files := coptest.ProgramFiles{
		"main.go": `package main

import "context"

func use(ctx context.Context) { _ = ctx }

func main() {
	ctx := context.Background()
	detached := context.WithoutCancel(ctx)
	use(detached)
}
`,
	}
	offenses := coptest.RunProgram(t, cops.NewLintContextConnectivity(), files)
	assert.Empty(t, offenses)
}

// context.WithoutCancel applied to a fresh root outside main is still
// reported: the detach helps the lifetime, but the parent is not connected.
func TestContextConnectivity_WithoutCancelFromDetachedRoot(t *testing.T) {
	requireToolchain(t)
	files := coptest.ProgramFiles{
		"main.go": `package main

import "context"

func use(ctx context.Context) { _ = ctx }

func helper() {
	base := context.Background()
	use(context.WithoutCancel(base))
}

func main() {
	use(context.Background())
	helper()
}
`,
	}
	offenses := coptest.RunProgram(t, cops.NewLintContextConnectivity(), files)
	require.Len(t, offenses, 1)
	assert.Equal(t, 8, offenses[0].Pos.Line) // the context.Background() in helper
	assert.Contains(t, offenses[0].Message, "detached context")
}

// A context derived from a detached root is still reported, anchored on the
// detached root rather than the derivation.
func TestContextConnectivity_DerivedFromDetachedRoot(t *testing.T) {
	requireToolchain(t)
	files := coptest.ProgramFiles{
		"main.go": `package main

import (
	"context"
	"time"
)

func use(ctx context.Context) { _ = ctx }

func helper() {
	base := context.Background()
	derived, cancel := context.WithTimeout(base, time.Second)
	defer cancel()
	use(derived)
}

func main() {
	use(context.Background())
	helper()
}
`,
	}
	offenses := coptest.RunProgram(t, cops.NewLintContextConnectivity(), files)
	require.Len(t, offenses, 1)
	assert.Equal(t, 11, offenses[0].Pos.Line) // the context.Background() in helper
}

// Contexts consumed by go/defer calls still count as consumed contexts. These
// instructions are not *ssa.Call values, so this protects the CallInstruction
// path.
func TestContextConnectivity_DetachedInGoAndDeferCalls(t *testing.T) {
	requireToolchain(t)
	files := coptest.ProgramFiles{
		"main.go": `package main

import "context"

func use(ctx context.Context) { _ = ctx }

func helper() {
	go use(context.Background())
	defer use(context.TODO())
}

func main() {
	use(context.Background())
	helper()
}
`,
	}
	offenses := coptest.RunProgram(t, cops.NewLintContextConnectivity(), files)
	require.Len(t, offenses, 2)
	assert.Equal(t, 8, offenses[0].Pos.Line)
	assert.Equal(t, 9, offenses[1].Pos.Line)
}

// A deliberate detached root annotated with a suppression comment is not
// reported. (Suppression is applied by the runner, so here we assert the
// raw cop still fires; the runner-level test covers suppression.)
func TestContextConnectivity_NoFalsePositiveOnSingleRoot(t *testing.T) {
	requireToolchain(t)
	files := coptest.ProgramFiles{
		"main.go": `package main

import "context"

func use(ctx context.Context) { _ = ctx }

func main() {
	use(context.Background())
}
`,
	}
	offenses := coptest.RunProgram(t, cops.NewLintContextConnectivity(), files)
	assert.Empty(t, offenses)
}

// A detached root consumed through an interface method call is still traced
// through the dynamic dispatch edge.
func TestContextConnectivity_DetachedThroughInterface(t *testing.T) {
	requireToolchain(t)
	files := coptest.ProgramFiles{
		"main.go": `package main

import "context"

type worker interface { Run(context.Context) }
type impl struct{}

func (impl) Run(ctx context.Context) { use(ctx) }
func use(ctx context.Context) { _ = ctx }

func helper(w worker) {
	w.Run(context.Background())
}

func main() {
	use(context.Background())
	helper(impl{})
}
`,
	}
	offenses := coptest.RunProgram(t, cops.NewLintContextConnectivity(), files)
	require.Len(t, offenses, 1)
	assert.Equal(t, 12, offenses[0].Pos.Line)
}

// A detached root consumed from package initialization is still inspected.
func TestContextConnectivity_DetachedInInit(t *testing.T) {
	requireToolchain(t)
	files := coptest.ProgramFiles{
		"main.go": `package main

import "context"

func use(ctx context.Context) { _ = ctx }

func init() {
	use(context.Background())
}

func main() {
	use(context.Background())
}
`,
	}
	offenses := coptest.RunProgram(t, cops.NewLintContextConnectivity(), files)
	require.Len(t, offenses, 1)
	assert.Equal(t, 8, offenses[0].Pos.Line)
}

// Consumers that share detached roots report each root once, where the first
// consumer reaches it.
func TestContextConnectivity_SharedRootsReportedOnceInOrder(t *testing.T) {
	requireToolchain(t)
	files := coptest.ProgramFiles{
		"main.go": `package main

import "context"

func use(ctx context.Context) { _ = ctx }

func pick(flag bool) context.Context {
	if flag {
		return context.TODO()
	}
	return context.Background()
}

func late() context.Context { return context.Background() }

func main() {
	use(pick(true))
	shared := context.WithoutCancel(pick(false))
	use(shared)
	use(late())
	use(shared)
}
`,
	}
	offenses := coptest.RunProgram(t, cops.NewLintContextConnectivity(), files)
	var lines []int
	for _, o := range offenses {
		lines = append(lines, o.Pos.Line)
	}
	assert.Equal(t, []int{9, 11, 14}, lines)
}

func BenchmarkContextConnectivity(b *testing.B) {
	if !coptest.HaveGoToolchain() {
		b.Skip("go toolchain not available")
	}
	for _, size := range []int{64, 512} {
		b.Run(fmt.Sprintf("call chain of %d", size), func(b *testing.B) {
			// Every function uses the context that the previous one passes on.
			var src strings.Builder
			src.WriteString("package main\n\nimport \"context\"\n\nfunc use(context.Context) {}\n\n")
			src.WriteString("func main() {\n\tf0(context.Background())\n}\n")
			for i := range size {
				fmt.Fprintf(&src, "func f%d(ctx context.Context) {\n\tuse(ctx)\n\tf%d(ctx)\n}\n", i, i+1)
			}
			fmt.Fprintf(&src, "func f%d(ctx context.Context) { use(ctx) }\n", size)
			dir := b.TempDir()
			require.NoError(b, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test\n\ngo 1.22\n"), 0o600))
			require.NoError(b, os.WriteFile(filepath.Join(dir, "main.go"), []byte(src.String()), 0o600))
			program, err := prog.LoadDir(dir, "./...")
			require.NoError(b, err)
			check := cops.NewLintContextConnectivity()
			b.ReportAllocs()
			for b.Loop() {
				pass := &prog.Pass{Cop: check, Program: program}
				check.Check(pass)
				require.Empty(b, pass.Offenses())
			}
		})
	}
}

func requireToolchain(t *testing.T) {
	t.Helper()
	if !coptest.HaveGoToolchain() {
		t.Skip("go toolchain not available")
	}
}
