package runner_test

import (
	"fmt"
	"go/token"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dgageot/rubocop-go/config"
	"github.com/dgageot/rubocop-go/cop"
	"github.com/dgageot/rubocop-go/runner"
)

// atTheEnd counts the files that it checks. Once it has checked them all, it
// reports the count on the first line of file.
func atTheEnd(file string) *cop.Func {
	files := 0
	return cop.New(cop.Meta{Name: "Test/AtTheEnd", Severity: cop.Warning},
		func(*cop.Pass) { files++ },
		cop.WithFinally(func() []cop.Offense {
			at := token.Position{Filename: file, Line: 1}
			message := fmt.Sprintf("checked %d file(s)", files)
			files = 0
			return []cop.Offense{{Pos: at, End: at, Message: message}}
		}))
}

// finishModule writes a module of two files, the second of which silences
// atTheEnd, and makes it the working directory.
func finishModule(t *testing.T) string {
	t.Helper()
	root := newModule(t, map[string]string{
		"go.mod": "module example.test\n\ngo 1.22\n",
		"a.go":   "package p\n",
		"b.go":   "package p //rubocop:disable Test/AtTheEnd\n",
	})
	t.Chdir(root)
	return root
}

func TestRunReportsWhatACopReportsOnceItHasCheckedEveryFile(t *testing.T) {
	finishModule(t)

	rec := run(t, runner.New([]cop.Cop{atTheEnd("go.mod")}, config.DefaultConfig(), io.Discard), ".")

	require.Len(t, rec.offenses, 1)
	o := rec.offenses[0]
	assert.Equal(t, "checked 2 file(s)", o.Message)
	assert.Equal(t, "go.mod", o.Pos.Filename)
	assert.Equal(t, "Test/AtTheEnd", o.CopName)
	assert.Equal(t, cop.Warning, o.Severity)
}

func TestRunGivesTheConfiguredSeverityToWhatACopReportsAtTheEnd(t *testing.T) {
	root := finishModule(t)
	cfg := writeExclusionConfig(t, root, "cops:\n  Test/AtTheEnd:\n    severity: error\n")

	rec := run(t, runner.New([]cop.Cop{atTheEnd("go.mod")}, cfg, io.Discard), ".")

	require.Len(t, rec.offenses, 1)
	assert.Equal(t, cop.Error, rec.offenses[0].Severity)
}

func TestRunExcludesWhatACopReportsAtTheEnd(t *testing.T) {
	root := finishModule(t)
	cfg := writeExclusionConfig(t, root, "cops:\n  Test/AtTheEnd:\n    exclude: [go.mod]\n")

	rec := run(t, runner.New([]cop.Cop{atTheEnd("go.mod")}, cfg, io.Discard), ".")

	assert.Empty(t, rec.offenses)
}

func TestRunSuppressesWhatACopReportsAtTheEnd(t *testing.T) {
	finishModule(t)

	rec := run(t, runner.New([]cop.Cop{atTheEnd("b.go")}, config.DefaultConfig(), io.Discard), ".")

	assert.Empty(t, rec.offenses)
}

func TestABaselineToleratesWhatACopReportsAtTheEnd(t *testing.T) {
	finishModule(t)
	withBaseline := func() *runner.Runner {
		return runner.New([]cop.Cop{atTheEnd("go.mod")}, config.DefaultConfig(), io.Discard).WithBaseline("baseline.yml")
	}
	updateBaseline(t, withBaseline(), ".")

	rec := run(t, withBaseline(), ".")

	assert.Empty(t, rec.offenses)
}
