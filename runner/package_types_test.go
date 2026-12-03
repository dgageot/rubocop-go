package runner_test

import (
	"io"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/dgageot/rubocop-go/config"
	"github.com/dgageot/rubocop-go/cop"
	"github.com/dgageot/rubocop-go/cops"
	"github.com/dgageot/rubocop-go/runner"
)

// A directory can hold a package, its external tests, and a program that only
// "go run" builds. A type-aware cop checks the files of each one, whichever
// comes first.
func TestRunnerTypeChecksEveryPackageOfADirectory(t *testing.T) {
	const badName = "\t_, e := strconv.Atoi(\"1\")\n\t_ = e\n"
	dir := t.TempDir()
	writeModule(t, dir, map[string]string{
		"go.mod": "module example.test\n\ngo 1.22\n",
		// The external tests come first, and import the package they test.
		"a_test.go": `package sample_test

import (
	"testing"

	sample "example.test"
)

func TestParse(t *testing.T) {
	_, e := sample.Parse("1")
	_ = e
}
`,
		"gen.go":           "//go:build ignore\n\npackage main\n\nimport \"strconv\"\n\nfunc main() {\n" + badName + "}\n",
		"internal_test.go": "package sample\n\nimport (\n\t\"strconv\"\n\t\"testing\"\n)\n\nfunc TestInternal(t *testing.T) {\n" + badName + "}\n",
		"sample.go": `package sample

import "strconv"

func Parse(s string) (int, error) {
	n, e := strconv.Atoi(s)
	return n, e
}
`,
	})

	rec := run(t, runner.New([]cop.Cop{cops.NewStyleErrorNaming()}, config.DefaultConfig(), io.Discard), dir)

	assert.Equal(t, []string{
		"Style/ErrorNaming C a_test.go:10",
		"Style/ErrorNaming C gen.go:8",
		"Style/ErrorNaming C internal_test.go:9",
		"Style/ErrorNaming C sample.go:6",
	}, findings(t, dir, rec.offenses))
}
