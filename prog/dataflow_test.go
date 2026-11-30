package prog_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/ssa"

	"github.com/dgageot/rubocop-go/prog"
)

// loadProgram writes a single-file module to a temp dir and loads it.
func loadProgram(t *testing.T, src string) *prog.Program {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.test\n\ngo 1.22\n")
	write(t, filepath.Join(dir, "main.go"), src)
	p, err := prog.LoadDir(dir, "./...")
	require.NoError(t, err)
	return p
}

func write(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

// findCallArg returns the first argument of the first call to a function
// whose name matches calleeName, searching every function in the program.
func findCallArg(p *prog.Program, calleeName string, argIdx int) ssa.Value {
	if args := findCallArgs(p, calleeName, argIdx); len(args) > 0 {
		return args[0]
	}
	return nil
}

// findCallArgs is findCallArg for every call to the function.
func findCallArgs(p *prog.Program, calleeName string, argIdx int) []ssa.Value {
	var args []ssa.Value
	for _, fn := range p.AllFunctions() {
		for _, b := range fn.Blocks {
			for _, instr := range b.Instrs {
				call, ok := instr.(*ssa.Call)
				if !ok {
					continue
				}
				if callee := call.Common().StaticCallee(); callee != nil && callee.Name() == calleeName {
					if argIdx < len(call.Common().Args) {
						args = append(args, call.Common().Args[argIdx])
					}
				}
			}
		}
	}
	return args
}

// calls reports whether c is a static call to a function with this name.
func calls(c *ssa.Call, name string) bool {
	callee := c.Common().StaticCallee()
	return callee != nil && callee.Name() == name
}

// firstOccurrences drops the repeats of a value, keeping the order.
func firstOccurrences(values []ssa.Value) []ssa.Value {
	seen := map[ssa.Value]bool{}
	var out []ssa.Value
	for _, v := range values {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// Origins must follow a value backwards across a parameter and a call
// boundary to the literal it originated from.
func TestOrigins_AcrossCallAndParameter(t *testing.T) {
	if _, err := os.Stat("/dev/null"); err != nil {
		t.Skip("no filesystem")
	}
	p := loadProgram(t, `package main

func produce() int { return 42 }

func forward(x int) int { return x }

func sink(v int) { _ = v }

func main() {
	sink(forward(produce()))
}
`)

	arg := findCallArg(p, "sink", 0)
	require.NotNil(t, arg, "could not find sink's argument")

	origins := p.Origins(arg, prog.TraceOptions{})
	require.NotEmpty(t, origins)

	// The single origin must be the constant 42 returned by produce(),
	// reached by looking through sink's arg -> forward's return -> forward's
	// parameter x -> the actual argument produce() -> produce's return 42.
	foundConst := false
	for _, o := range origins {
		if c, ok := o.(*ssa.Const); ok && c.Value != nil && c.Value.String() == "42" {
			foundConst = true
		}
	}
	require.True(t, foundConst, "expected the constant 42 as an origin, got %v", origins)
}

// Redirect must let the walk see through an otherwise-opaque call to a
// chosen argument.
// Origins must preserve the result index of tuple extracts. A value flowing
// from result #1 must not inherit origins from result #0.
func TestOrigins_PreservesExtractResultIndex(t *testing.T) {
	p := loadProgram(t, `package main

func produce() (int, int) { return 1, 2 }

func sink(v int) { _ = v }

func main() {
	_, second := produce()
	sink(second)
}
`)

	arg := findCallArg(p, "sink", 0)
	require.NotNil(t, arg)

	origins := p.Origins(arg, prog.TraceOptions{})
	require.NotEmpty(t, origins)

	var foundOne, foundTwo bool
	for _, o := range origins {
		if c, ok := o.(*ssa.Const); ok && c.Value != nil {
			switch c.Value.String() {
			case "1":
				foundOne = true
			case "2":
				foundTwo = true
			}
		}
	}
	require.False(t, foundOne, "origin from result #0 must not flow into result #1")
	require.True(t, foundTwo, "expected result #1 origin, got %v", origins)
}

func TestOrigins_Redirect(t *testing.T) {
	p := loadProgram(t, `package main

func wrap(x int) int { return identity(x) }

func identity(x int) int { return x }

func sink(v int) { _ = v }

func main() {
	sink(wrap(7))
}
`)

	arg := findCallArg(p, "sink", 0)
	require.NotNil(t, arg)

	// Redirect every call to its first argument, short-circuiting the walk
	// at the first call instead of looking into the body.
	origins := p.Origins(arg, prog.TraceOptions{
		Redirect: func(c *ssa.Call) (ssa.Value, bool) {
			if len(c.Common().Args) > 0 {
				return c.Common().Args[0], true
			}
			return nil, false
		},
	})

	foundConst := false
	for _, o := range origins {
		if c, ok := o.(*ssa.Const); ok && c.Value != nil && c.Value.String() == "7" {
			foundConst = true
		}
	}
	require.True(t, foundConst, "expected the constant 7 via redirect, got %v", origins)
}

// A batch must find the origins of its values in the order that separate
// walks find them, whatever the hooks.
func TestOriginsOfAll_MatchesSeparateWalks(t *testing.T) {
	p := loadProgram(t, `package main

import "strings"

func produce() string { return "a" }

func both() (string, string) { return "b", "c" }

func forward(x string) string { return x }

func choose(flag bool, a, b string) string {
	if flag {
		return a
	}
	return b
}

func sink(v string) { _ = v }

func main() {
	first := produce()
	_, second := both()
	sink(first)
	sink(forward(first))
	sink(choose(true, first, second))
	sink(strings.ToUpper(second))
	sink(second)
	sink(forward(choose(false, strings.ToUpper("d"), "e")))
	sink(first)
}
`)
	values := findCallArgs(p, "sink", 0)
	require.Len(t, values, 7)

	for name, opts := range map[string]prog.TraceOptions{
		"no hooks": {},
		"redirect": {Redirect: func(c *ssa.Call) (ssa.Value, bool) {
			if calls(c, "ToUpper") {
				return c.Common().Args[0], true
			}
			return nil, false
		}},
		"stop": {Stop: func(v ssa.Value) bool {
			c, ok := v.(*ssa.Call)
			return ok && calls(c, "choose")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			var separate []ssa.Value
			for _, v := range values {
				separate = append(separate, p.Origins(v, opts)...)
			}
			require.NotEmpty(t, separate)
			all := p.OriginsOfAll(values, opts)
			assert.Equal(t, firstOccurrences(separate), firstOccurrences(all))
			assert.Less(t, len(all), len(separate), "shared origins must not be found again")
		})
	}
}

// A batch must walk a value once, however many of its values reach it.
func TestOriginsOfAll_WalksEachValueOnce(t *testing.T) {
	const steps = 50
	p := loadProgram(t, `package main

import "context"

func sink(ctx context.Context) { _ = ctx }

func main() {
	ctx := context.Background()
`+strings.Repeat("\tctx = context.WithoutCancel(ctx)\n\tsink(ctx)\n", steps)+`}
`)
	values := findCallArgs(p, "sink", 0)
	require.Len(t, values, steps)

	walked := map[ssa.Value]int{}
	origins := p.OriginsOfAll(values, prog.TraceOptions{
		Stop: func(v ssa.Value) bool {
			walked[v]++
			return false
		},
		Redirect: func(c *ssa.Call) (ssa.Value, bool) {
			if calls(c, "WithoutCancel") {
				return c.Common().Args[0], true
			}
			return nil, false
		},
	})

	require.Len(t, origins, 1, "every step derives from the same root")
	assert.Len(t, walked, steps+1)
	for v, count := range walked {
		assert.Equal(t, 1, count, "%s was walked again", v)
	}
}
