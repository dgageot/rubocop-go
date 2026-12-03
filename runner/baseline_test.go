package runner_test

import (
	"go/ast"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dgageot/rubocop-go/config"
	"github.com/dgageot/rubocop-go/cop"
	"github.com/dgageot/rubocop-go/cops"
	"github.com/dgageot/rubocop-go/runner"
)

// badFuncs reports each function whose name starts with "bad", by its name.
func badFuncs() *cop.Func {
	return cop.New(cop.Meta{Name: "Test/Bad", Severity: cop.Warning}, func(p *cop.Pass) {
		p.ForEachFunc(func(fn *ast.FuncDecl) {
			if strings.HasPrefix(fn.Name.Name, "bad") {
				p.Reportf(fn.Name, "%s is bad", fn.Name.Name)
			}
		})
	})
}

// baselineModule writes a module with three bad functions in two files, and
// makes it the working directory.
func baselineModule(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeModule(t, root, map[string]string{
		"go.mod":   "module example.test\n\ngo 1.22\n",
		"a.go":     "package p\n\nfunc badOne() {}\n",
		"sub/b.go": "package sub\n\nfunc badTwo() {}\n\nfunc badThree() {}\n",
	})
	t.Chdir(root)
	return root
}

// withBaseline returns a runner of badFuncs that reads baseline.yml.
func withBaseline() *runner.Runner {
	return runner.New([]cop.Cop{badFuncs()}, config.DefaultConfig(), io.Discard).WithBaseline("baseline.yml")
}

func updateBaseline(t *testing.T, r *runner.Runner, paths ...string) {
	t.Helper()
	count, err := r.UpdateBaseline(paths)
	require.NoError(t, err)
	require.Zero(t, count)
}

// baselineEntries returns the baseline at path without its leading comment.
func baselineEntries(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var entries []string
	for line := range strings.Lines(string(data)) {
		if !strings.HasPrefix(line, "#") {
			entries = append(entries, line)
		}
	}
	return strings.Join(entries, "")
}

func offenseMessages(offenses []cop.Offense) []string {
	var out []string
	for _, o := range offenses {
		out = append(out, o.Message)
	}
	return out
}

func TestBaselineToleratesTheOffensesItRecords(t *testing.T) {
	root := baselineModule(t)

	updateBaseline(t, withBaseline(), ".")
	assert.Equal(t, `Test/Bad:
  a.go:
    - badOne is bad
  sub/b.go:
    - badThree is bad
    - badTwo is bad
`, baselineEntries(t, "baseline.yml"))
	assert.Empty(t, run(t, withBaseline(), ".").offenses)

	// A known offense stays known on another line. A new one is reported.
	writeModule(t, root, map[string]string{"a.go": "package p\n\nfunc badNew() {}\n\nfunc badOne() {}\n"})
	rec := run(t, withBaseline(), ".")
	assert.Equal(t, []string{"Test/Bad W a.go:3"}, findings(t, root, rec.offenses))
	assert.Equal(t, []string{"badNew is bad"}, offenseMessages(rec.offenses))
}

func TestBaselineReportsTheEntriesThatMatchNoOffense(t *testing.T) {
	root := baselineModule(t)
	updateBaseline(t, withBaseline(), ".")

	// One offense is fixed, and the file of another is gone.
	writeModule(t, root, map[string]string{"sub/b.go": "package sub\n\nfunc badTwo() {}\n"})
	require.NoError(t, os.Remove("a.go"))

	rec := run(t, withBaseline(), ".")
	assert.Equal(t, []string{
		runner.StaleBaselineEntry + " W a.go:0",
		runner.StaleBaselineEntry + " W sub/b.go:0",
	}, findings(t, root, rec.offenses))
	assert.ElementsMatch(t, []string{
		"baseline entry matches no offense, remove it: Test/Bad: badOne is bad",
		"baseline entry matches no offense, remove it: Test/Bad: badThree is bad",
	}, offenseMessages(rec.offenses))

	updateBaseline(t, withBaseline(), ".")
	assert.Equal(t, "Test/Bad:\n  sub/b.go:\n    - badTwo is bad\n", baselineEntries(t, "baseline.yml"))
	assert.Empty(t, run(t, withBaseline(), ".").offenses)
}

func TestBaselineToleratesAsManyOffensesAsItLists(t *testing.T) {
	root := t.TempDir()
	writeModule(t, root, map[string]string{
		"go.mod": "module example.test\n\ngo 1.22\n",
		"a.go":   "package p\n\nfunc one() {}\n\nfunc two() {}\n",
	})
	t.Chdir(root)
	everyFunc := func() *runner.Runner {
		c := cop.New(cop.Meta{Name: "Test/Func"}, func(p *cop.Pass) {
			p.ForEachFunc(func(fn *ast.FuncDecl) { p.Report(fn.Name, "a function") })
		})
		return runner.New([]cop.Cop{c}, config.DefaultConfig(), io.Discard).WithBaseline("baseline.yml")
	}

	updateBaseline(t, everyFunc(), ".")
	assert.Equal(t, "Test/Func:\n  a.go:\n    - a function\n    - a function\n", baselineEntries(t, "baseline.yml"))

	writeModule(t, root, map[string]string{"a.go": "package p\n\nfunc one() {}\n\nfunc two() {}\n\nfunc three() {}\n"})
	assert.Equal(t, []string{"Test/Func C a.go:7"}, findings(t, root, run(t, everyFunc(), ".").offenses))

	writeModule(t, root, map[string]string{"a.go": "package p\n\nfunc one() {}\n"})
	assert.Equal(t, []string{runner.StaleBaselineEntry + " W a.go:0"}, findings(t, root, run(t, everyFunc(), ".").offenses))
}

func TestBaselineMatchesAnOffenseWhateverItsReason(t *testing.T) {
	root := baselineModule(t)
	explained := func(reason string) *runner.Runner {
		c := cop.New(cop.Meta{Name: "Test/Package"}, func(p *cop.Pass) {
			offense := cop.NewOffense(p.Cop, p.FileSet, p.File.Name, "a package")
			offense.Reason = reason
			p.ReportOffense(offense)
		})
		return runner.New([]cop.Cop{c}, config.DefaultConfig(), io.Discard).WithBaseline("baseline.yml")
	}

	updateBaseline(t, explained("as first explained"), ".")
	assert.Equal(t, "Test/Package:\n  a.go:\n    - a package\n  sub/b.go:\n    - a package\n", baselineEntries(t, filepath.Join(root, "baseline.yml")))

	assert.Empty(t, run(t, explained("as explained since"), ".").offenses)
}

func TestBaselineKeepsTheEntriesThatARunCannotMatch(t *testing.T) {
	root := baselineModule(t)
	updateBaseline(t, withBaseline(), ".")
	writeModule(t, root, map[string]string{"sub/b.go": "package sub\n"})

	assert.Empty(t, run(t, withBaseline(), "a.go").offenses, "the run did not inspect sub/b.go")

	other := cop.New(cop.Meta{Name: "Test/Other"}, func(*cop.Pass) {})
	r := runner.New([]cop.Cop{other}, config.DefaultConfig(), io.Discard).WithBaseline("baseline.yml")
	assert.Empty(t, run(t, r, ".").offenses, "the cop of the entries did not run")

	assert.Len(t, run(t, withBaseline(), ".").offenses, 2)
}

func TestBaselineThatDoesNotExistToleratesNothing(t *testing.T) {
	root := baselineModule(t)

	assert.Equal(t,
		[]string{"Test/Bad W a.go:3", "Test/Bad W sub/b.go:3", "Test/Bad W sub/b.go:5"},
		findings(t, root, run(t, withBaseline(), ".").offenses),
	)
}

func TestBaselineRecordsOnlyTheFilesBelowItsDirectory(t *testing.T) {
	root := baselineModule(t)
	below := func() *runner.Runner {
		return runner.New([]cop.Cop{badFuncs()}, config.DefaultConfig(), io.Discard).WithBaseline(filepath.Join("sub", "baseline.yml"))
	}

	count, err := below().UpdateBaseline([]string{"."})
	require.NoError(t, err)
	assert.Equal(t, 1, count, "a.go is above the baseline")
	assert.Equal(t, "Test/Bad:\n  b.go:\n    - badThree is bad\n    - badTwo is bad\n", baselineEntries(t, filepath.Join("sub", "baseline.yml")))

	assert.Equal(t, []string{"Test/Bad W a.go:3"}, findings(t, root, run(t, below(), ".").offenses))
}

func TestBaselineToleratesTheOffensesOfProgramCops(t *testing.T) {
	root := t.TempDir()
	writeModule(t, root, map[string]string{
		"go.mod": "module example.test\n\ngo 1.22\n",
		"main.go": `package main

import "context"

func use(ctx context.Context) { _ = ctx }

func detached() {
	use(context.Background())
}

func main() {
	use(context.Background())
	detached()
}
`,
	})
	t.Chdir(root)
	connectivity := func() *runner.Runner {
		return runner.New(nil, config.DefaultConfig(), io.Discard).
			WithProgramCops(cops.AllProgram()).
			WithBaseline("baseline.yml")
	}
	require.Len(t, run(t, runner.New(nil, config.DefaultConfig(), io.Discard).WithProgramCops(cops.AllProgram()), ".").offenses, 1)

	updateBaseline(t, connectivity(), ".")
	assert.Empty(t, run(t, connectivity(), ".").offenses)

	writeModule(t, root, map[string]string{"main.go": "package main\n\nfunc main() {}\n"})
	require.Len(t, run(t, connectivity(), ".").offenses, 1, "the fixed offense leaves a stale entry")

	// The go command rejects the flag, so the program does not load.
	t.Setenv("GOFLAGS", "-not-a-flag")
	assert.Empty(t, run(t, connectivity(), ".").offenses, "cops that did not run leave their entries alone")
}

func TestRunRejectsABaselineThatIsNotYAML(t *testing.T) {
	baselineModule(t)
	require.NoError(t, os.WriteFile("baseline.yml", []byte("Test/Bad: [unclosed"), 0o644))

	_, err := withBaseline().Run([]string{"."})
	require.ErrorContains(t, err, "invalid baseline")
}

func TestRunRejectsABaselineEntryAboveItsDirectory(t *testing.T) {
	baselineModule(t)
	require.NoError(t, os.WriteFile("baseline.yml", []byte("Test/Bad:\n  ../a.go:\n    - badOne is bad\n"), 0o644))

	_, err := withBaseline().Run([]string{"."})
	require.ErrorContains(t, err, `"../a.go" is not a path below the baseline`)
}

func TestUpdateBaselineNeedsABaseline(t *testing.T) {
	baselineModule(t)

	_, err := runner.New([]cop.Cop{badFuncs()}, config.DefaultConfig(), io.Discard).UpdateBaseline([]string{"."})
	require.ErrorContains(t, err, "call WithBaseline first")
}
