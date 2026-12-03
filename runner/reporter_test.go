package runner_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dgageot/rubocop-go/cop"
	"github.com/dgageot/rubocop-go/runner"
)

func TestTextReporter_NoOffenses(t *testing.T) {
	var buf bytes.Buffer
	r := runner.NewTextReporter(&buf)

	r.Start(3)
	r.FileFinished("a.go", nil)
	r.Finish(nil, 1)

	out := buf.String()
	assert.Contains(t, out, "Inspecting Go files with 3 cop(s)")
	assert.Contains(t, out, ".")
	assert.Contains(t, out, "no offenses")
}

var ansiColor = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func offenseAt(filename string, line, column, endColumn int) cop.Offense {
	return cop.Offense{
		Pos:      token.Position{Filename: filename, Line: line, Column: column},
		End:      token.Position{Filename: filename, Line: line, Column: endColumn},
		Message:  "bad",
		CopName:  "Lint/Bad",
		Severity: cop.Warning,
	}
}

func TestTextReporter_SourceExcerpts(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first.go")
	second := filepath.Join(dir, "second.go")
	missing := filepath.Join(dir, "missing.go")
	require.NoError(t, os.WriteFile(first, []byte("package p\nvar alpha = 1\nvar beta = 2\n"), 0o600))
	require.NoError(t, os.WriteFile(second, []byte("package p\nvar gamma = 3\n"), 0o600))

	var buf bytes.Buffer
	runner.NewTextReporter(&buf).Finish([]cop.Offense{
		offenseAt(first, 2, 5, 10),
		offenseAt(first, 3, 5, 9),
		offenseAt(second, 2, 5, 10),
		offenseAt(first, 2, 1, 1),   // An earlier file again, with an empty range.
		offenseAt(first, 99, 1, 2),  // No such line.
		offenseAt(missing, 1, 1, 2), // No such file.
		offenseAt(first, 4, 1, 2),   // The empty line after the final newline.
	}, 2)

	want := "\n\nOffenses:\n\n" +
		first + ":2:5: W: Lint/Bad: bad\nvar alpha = 1\n    ^^^^^\n" +
		first + ":3:5: W: Lint/Bad: bad\nvar beta = 2\n    ^^^^\n" +
		second + ":2:5: W: Lint/Bad: bad\nvar gamma = 3\n    ^^^^^\n" +
		first + ":2:1: W: Lint/Bad: bad\nvar alpha = 1\n^\n" +
		first + ":99:1: W: Lint/Bad: bad\n" +
		missing + ":1:1: W: Lint/Bad: bad\n" +
		first + ":4:1: W: Lint/Bad: bad\n\n^\n" +
		"\n2 file(s) inspected, 7 offense(s) detected\n"
	assert.Equal(t, want, ansiColor.ReplaceAllString(buf.String(), ""))
}

func TestTextReporter_Reason(t *testing.T) {
	path := filepath.Join(t.TempDir(), "first.go")
	require.NoError(t, os.WriteFile(path, []byte("package p\nvar alpha = 1\n"), 0o600))
	explained := offenseAt(path, 2, 5, 10)
	explained.Reason = "names start with a consonant"

	var buf bytes.Buffer
	runner.NewTextReporter(&buf).Finish([]cop.Offense{explained}, 1)

	want := "\n\nOffenses:\n\n" +
		path + ":2:5: W: Lint/Bad: bad\n    names start with a consonant\nvar alpha = 1\n    ^^^^^\n" +
		"\n1 file(s) inspected, 1 offense(s) detected\n"
	assert.Equal(t, want, ansiColor.ReplaceAllString(buf.String(), ""))
}

// removeOnWrite deletes path as soon as text is written.
type removeOnWrite struct {
	bytes.Buffer

	text, path string
}

func (w *removeOnWrite) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.text) {
		_ = os.Remove(w.path)
	}
	return w.Buffer.Write(p)
}

func TestTextReporter_ReadsEachFileOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.go")
	require.NoError(t, os.WriteFile(path, []byte("package p\nvar alpha = 1\nvar beta = 2\n"), 0o600))

	// The second excerpt can only be printed from the first read.
	out := &removeOnWrite{text: "var alpha", path: path}
	runner.NewTextReporter(out).Finish([]cop.Offense{offenseAt(path, 2, 5, 10), offenseAt(path, 3, 5, 9)}, 1)

	assert.NoFileExists(t, path)
	assert.Contains(t, out.String(), "var beta = 2\n")
}

func BenchmarkTextReporter_Finish(b *testing.B) {
	line := "var value = 1 // padding that makes the line as long as ordinary code\n"
	for _, tc := range []struct {
		name            string
		files, offenses int
	}{
		{"one offense in each of 200 files", 200, 1},
		{"1000 offenses in one file", 1, 1000},
	} {
		b.Run(tc.name, func(b *testing.B) {
			dir := b.TempDir()
			var offenses []cop.Offense
			for i := range tc.files {
				path := filepath.Join(dir, fmt.Sprintf("file%03d.go", i))
				require.NoError(b, os.WriteFile(path, []byte(strings.Repeat(line, 1000)), 0o600))
				for j := range tc.offenses {
					offenses = append(offenses, offenseAt(path, j+1, 5, 10))
				}
			}
			reporter := runner.NewTextReporter(io.Discard)
			b.ReportAllocs()
			for b.Loop() {
				reporter.Finish(offenses, tc.files)
			}
		})
	}
}

func TestJSONReporter(t *testing.T) {
	var buf bytes.Buffer
	r := runner.NewJSONReporter(&buf)

	off := cop.Offense{
		Pos:      token.Position{Filename: "x.go", Line: 4, Column: 2},
		End:      token.Position{Filename: "x.go", Line: 4, Column: 8},
		Message:  "bad",
		Reason:   "why",
		CopName:  "Lint/Bad",
		Severity: cop.Error,
	}

	r.Start(1)
	r.FileFinished("x.go", []cop.Offense{off})
	r.Finish([]cop.Offense{off}, 1)

	var got struct {
		FilesInspected int `json:"files_inspected"`
		OffenseCount   int `json:"offense_count"`
		Offenses       []struct {
			Cop      string `json:"cop"`
			Severity string `json:"severity"`
			Message  string `json:"message"`
			Reason   string `json:"reason"`
		} `json:"offenses"`
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))

	assert.Equal(t, 1, got.FilesInspected)
	assert.Equal(t, 1, got.OffenseCount)
	require.Len(t, got.Offenses, 1)
	assert.Equal(t, "Lint/Bad", got.Offenses[0].Cop)
	assert.Equal(t, "error", got.Offenses[0].Severity)
	assert.Equal(t, "bad", got.Offenses[0].Message)
	assert.Equal(t, "why", got.Offenses[0].Reason)
}

func TestJSONReporter_OmitsAnEmptyReason(t *testing.T) {
	var buf bytes.Buffer

	runner.NewJSONReporter(&buf).Finish([]cop.Offense{offenseAt("x.go", 4, 2, 8)}, 1)

	assert.NotContains(t, buf.String(), "reason")
}
