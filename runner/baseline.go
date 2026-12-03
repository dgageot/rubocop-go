package runner

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/dgageot/rubocop-go/cop"
)

// StaleBaselineEntry is the cop name of the offense that [Runner.Run] reports
// for a baseline entry that matches no offense.
const StaleBaselineEntry = "Baseline/StaleEntry"

const baselineHeader = `# Offenses that predate the cops reporting them. A run tolerates each offense
# listed here, on any line of its file, and reports every other one. It also
# reports an entry that matches no offense: fix an offense, delete its entry.
`

// WithBaseline makes Run tolerate the offenses that the YAML file at path
// records, so that a cop can guard a code base before its existing offenses
// are fixed. [Runner.UpdateBaseline] writes the file. WithBaseline returns the
// runner for chaining.
//
// An entry names a cop, a file and a message. It tolerates one offense of
// that cop with that message in that file, on any line. Files are named
// relative to the directory of the baseline. An offense without a filename,
// or in a file outside that directory, is never tolerated. A baseline that
// does not exist tolerates nothing.
//
// Run reports an entry that tolerated nothing as a [StaleBaselineEntry]
// offense, so that a baseline only shrinks. It does so for the entries that
// the run could have matched: those of a cop that ran, in a file that the run
// inspected or that no longer exists.
//
// A relative path is resolved from the working directory when the run starts.
func (r *Runner) WithBaseline(path string) *Runner {
	r.baselinePath = path
	return r
}

// UpdateBaseline inspects paths as [Runner.Run] does, and records the offenses
// it finds as the baseline given to [Runner.WithBaseline], in place of the
// entries the file had. It reports, and returns the count of, the offenses
// that a baseline cannot record.
//
// The new baseline holds what this run found. Inspect the same paths, with
// the same cops, as the runs that will read it.
func (r *Runner) UpdateBaseline(paths []string) (int, error) {
	if r.baselinePath == "" {
		return 0, errors.New("no baseline to update: call WithBaseline first")
	}
	return r.run(paths, true)
}

// baseline holds the entries of one run. Its methods accept a nil receiver,
// which stands for a run without a baseline.
type baseline struct {
	// path is the absolute name of the file. Entries name files relative to dir.
	path, dir string
	// workDir resolves the relative filenames of offenses.
	workDir string
	// record turns each offense into an entry, instead of matching entries.
	record bool
	// entries counts the offenses that each entry still tolerates or, when
	// recording, the offenses found.
	entries map[baselineEntry]int
	// inspected maps the files of the run, as entries name them, to the names
	// the runner reports them under.
	inspected map[string]string
}

type baselineEntry struct{ cop, file, message string }

// openBaseline reads the baseline at path, or starts an empty one to record.
func openBaseline(path, workDir string, record bool) (*baseline, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(workDir, path)
	}
	b := &baseline{
		path: path, dir: filepath.Dir(path), workDir: workDir, record: record,
		entries: map[baselineEntry]int{}, inspected: map[string]string{},
	}
	if record {
		return b, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the baseline: %w", err)
	}
	var cops map[string]map[string][]string
	if err := yaml.Unmarshal(data, &cops); err != nil {
		return nil, fmt.Errorf("invalid baseline %s: %w", path, err)
	}
	for name, files := range cops {
		for file, messages := range files {
			if !fs.ValidPath(file) {
				return nil, fmt.Errorf("invalid baseline %s: cop %q: %q is not a path below the baseline", path, name, file)
			}
			for _, message := range messages {
				b.entries[baselineEntry{name, file, message}]++
			}
		}
	}
	return b, nil
}

// file names filename as entries do: slash-separated and relative to the
// directory of the baseline. It reports false for an empty filename and for a
// file outside that directory.
func (b *baseline) file(filename string) (string, bool) {
	if filename == "" {
		return "", false
	}
	if !filepath.IsAbs(filename) {
		filename = filepath.Join(b.workDir, filename)
	}
	rel, err := filepath.Rel(b.dir, filename)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// saw notes that the run inspected filename.
func (b *baseline) saw(filename string) {
	if b == nil {
		return
	}
	if file, ok := b.file(filename); ok {
		b.inspected[file] = filename
	}
}

// filter returns the offenses that the baseline does not tolerate. When
// recording, those are the offenses that it cannot record.
func (b *baseline) filter(offenses []cop.Offense) []cop.Offense {
	if b == nil {
		return offenses
	}
	var kept []cop.Offense
	for _, o := range offenses {
		file, ok := b.file(o.Pos.Filename)
		entry := baselineEntry{o.CopName, file, o.Message}
		switch {
		case !ok:
			kept = append(kept, o)
		case b.record:
			b.entries[entry]++
		case b.entries[entry] > 0:
			b.entries[entry]--
		default:
			kept = append(kept, o)
		}
	}
	return kept
}

// stale returns an offense for each entry that tolerated nothing, among the
// entries of the cops that ran, in a file that the run inspected or that no
// longer exists. The other entries may still match in a wider run.
func (b *baseline) stale(ran func(copName string) bool) []cop.Offense {
	if b == nil {
		return nil
	}
	var offenses []cop.Offense
	for entry, unmatched := range b.entries {
		if unmatched == 0 || !ran(entry.cop) {
			continue
		}
		filename, inspected := b.inspected[entry.file]
		if !inspected {
			filename = filepath.Join(b.dir, filepath.FromSlash(entry.file))
			if _, err := os.Lstat(filename); !errors.Is(err, fs.ErrNotExist) {
				continue
			}
		}
		for range unmatched {
			offenses = append(offenses, cop.Offense{
				Pos:      token.Position{Filename: filename},
				End:      token.Position{Filename: filename},
				Message:  fmt.Sprintf("baseline entry matches no offense, remove it: %s: %s", entry.cop, entry.message),
				CopName:  StaleBaselineEntry,
				Severity: cop.Warning,
			})
		}
	}
	// The entries come out of a map: give them an order of their own.
	slices.SortFunc(offenses, func(x, y cop.Offense) int {
		return cmp.Or(cmp.Compare(x.Pos.Filename, y.Pos.Filename), cmp.Compare(x.Message, y.Message))
	})
	return offenses
}

// write replaces the file with the recorded entries.
func (b *baseline) write() error {
	cops := map[string]map[string][]string{}
	for entry, count := range b.entries {
		if cops[entry.cop] == nil {
			cops[entry.cop] = map[string][]string{}
		}
		for range count {
			cops[entry.cop][entry.file] = append(cops[entry.cop][entry.file], entry.message)
		}
	}
	for _, files := range cops {
		for _, messages := range files {
			slices.Sort(messages)
		}
	}

	out := bytes.NewBufferString(baselineHeader)
	enc := yaml.NewEncoder(out)
	enc.SetIndent(2)
	if err := enc.Encode(cops); err != nil {
		return fmt.Errorf("writing the baseline: %w", err)
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("writing the baseline: %w", err)
	}
	if err := os.WriteFile(b.path, out.Bytes(), 0o644); err != nil {
		return fmt.Errorf("writing the baseline: %w", err)
	}
	return nil
}
