// Package runner orchestrates running cops against Go source files.
package runner

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dgageot/rubocop-go/config"
	"github.com/dgageot/rubocop-go/cop"
	"github.com/dgageot/rubocop-go/prog"
)

const resetColor = "\033[0m"

// writef is a helper that silences errcheck for fmt output.
func writef(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

// Runner runs cops against Go source files.
type Runner struct {
	Cops     []cop.Cop
	Config   *config.Config
	Reporter Reporter

	// ProgramCops are whole-program, inter-procedural cops. Unlike Cops,
	// which the runner invokes once per file, each ProgramCop is invoked
	// once against the whole loaded program. They are run only when the
	// runner is able to load the program with go/packages.
	ProgramCops []prog.Cop

	// needsTypes is true when at least one cop requests type information.
	needsTypes        bool
	sharedProgramLoad bool
	// baselinePath is the file given to WithBaseline, if any.
	baselinePath string
}

// New creates a Runner with the given cops filtered by config. The default
// reporter is a TextReporter writing to out (or os.Stdout when out is nil);
// override it after construction by assigning to r.Reporter.
func New(cops []cop.Cop, cfg *config.Config, out io.Writer) *Runner {
	var enabled []cop.Cop
	for _, c := range cops {
		if cfg.IsEnabled(c.Name()) {
			enabled = append(enabled, c)
		}
	}

	r := &Runner{
		Cops:     enabled,
		Config:   cfg,
		Reporter: NewTextReporter(out),
	}

	for _, c := range enabled {
		if t, ok := c.(cop.TypeAware); ok && t.NeedsTypes() {
			r.needsTypes = true
			break
		}
	}

	return r
}

// WithProgramCops registers whole-program cops on the runner, filtered by
// config the same way file cops are. It returns the runner for chaining.
func (r *Runner) WithProgramCops(cops []prog.Cop) *Runner {
	for _, c := range cops {
		if r.Config.IsEnabled(c.Name()) {
			r.ProgramCops = append(r.ProgramCops, c)
		}
	}
	return r
}

// WithSharedProgramLoad opts into one production/test snapshot for program cops.
// File cops retain their existing directory-based type checking.
func (r *Runner) WithSharedProgramLoad() *Runner { r.sharedProgramLoad = true; return r }

// Run inspects all Go files in the given paths and returns the total offense count.
//
// Before it reads any file or reports any event, Run prepares the exclude
// patterns of r.Config with [config.Config.Exclusions]. Only config.Load reads
// and validates these patterns, so a configuration that config.Load did not
// return excludes nothing. The working directory at that point resolves
// relative filenames.
//
// A cop does not check a file that its patterns match. That file stays an
// input of type checking and program loading for all cops. Run also drops each
// offense that a cop reports in a file that its patterns match, also for
// whole-program cops. Run keeps the offenses that have no filename.
//
// After the last file, Run reports what each [cop.Finisher] has to say about
// the run as a whole. It treats these offenses like the others.
//
// With a baseline, Run then drops the offenses that it tolerates, and reports
// its entries that match no offense. See [Runner.WithBaseline].
func (r *Runner) Run(paths []string) (int, error) {
	return r.run(paths, false)
}

// run inspects paths. When record is true, it writes the offenses it finds to
// the baseline instead of matching them against it.
func (r *Runner) run(paths []string, record bool) (int, error) {
	exclusions, err := r.exclusions()
	if err != nil {
		return 0, err
	}
	known, err := r.loadBaseline(record)
	if err != nil {
		return 0, err
	}

	files, err := collectGoFiles(paths)
	if err != nil {
		return 0, err
	}

	r.Reporter.Start(len(r.Cops) + len(r.ProgramCops))

	var allOffenses []cop.Offense
	filesInspected := 0
	fset := token.NewFileSet()
	sharedFiles := newSharedFileLoader(files)

	if r.needsTypes {
		// Group files by directory and type-check per package so type-aware
		// cops can resolve symbols.
		byDir := groupByDir(files)
		imports := newImportResolver(files)

		for dir, dirFiles := range byDir {
			parsed, parsedPaths, ok := r.parseFiles(fset, dirFiles)
			if !ok {
				continue
			}

			typed := typeCheckPackages(fset, dir, parsed, imports.resolve(dir, parsed))

			for i, pf := range parsed {
				pkg := typed[pf.Name.Name]
				fileOffenses := known.filter(r.runCops(fset, pf, pkg.info, pkg.types, sharedFiles, exclusions))
				known.saw(parsedPaths[i])
				filesInspected++
				r.Reporter.FileFinished(parsedPaths[i], fileOffenses)
				allOffenses = append(allOffenses, fileOffenses...)
			}
		}
	} else {
		for _, path := range files {
			f, err := parser.ParseFile(fset, path, nil, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				// Surface the parse failure as a reporter event with no offenses.
				r.Reporter.FileFinished(path, nil)
				continue
			}

			fileOffenses := known.filter(r.runCops(fset, f, nil, nil, sharedFiles, exclusions))
			known.saw(path)
			filesInspected++
			r.Reporter.FileFinished(path, fileOffenses)
			allOffenses = append(allOffenses, fileOffenses...)
		}
	}

	allOffenses = append(allOffenses, known.filter(r.finishCops(fset, exclusions))...)

	// Whole-program cops run once over the loaded program rather than once
	// per file. They are independent of the file loop above.
	programLoaded := false
	if len(r.ProgramCops) > 0 {
		var programOffenses []cop.Offense
		programOffenses, programLoaded = r.runProgramCops(paths, exclusions)
		allOffenses = append(allOffenses, known.filter(programOffenses)...)
	}

	if !record {
		allOffenses = append(allOffenses, known.stale(func(name string) bool {
			return slices.ContainsFunc(r.Cops, func(c cop.Cop) bool { return c.Name() == name }) ||
				programLoaded && slices.ContainsFunc(r.ProgramCops, func(c prog.Cop) bool { return c.Name() == name })
		})...)
	}

	// Sort offenses by file, then line, then column. Offenses at the same
	// place keep their order: the stale entries of a file share one.
	slices.SortStableFunc(allOffenses, func(a, b cop.Offense) int {
		if a.Pos.Filename != b.Pos.Filename {
			return strings.Compare(a.Pos.Filename, b.Pos.Filename)
		}
		if a.Pos.Line != b.Pos.Line {
			return a.Pos.Line - b.Pos.Line
		}
		return a.Pos.Column - b.Pos.Column
	})

	r.Reporter.Finish(allOffenses, filesInspected)

	if record {
		if err := known.write(); err != nil {
			return 0, err
		}
	}
	return len(allOffenses), nil
}

// loadBaseline opens the baseline for one run. It is nil without one.
func (r *Runner) loadBaseline(record bool) (*baseline, error) {
	if r.baselinePath == "" {
		return nil, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("resolving the baseline: %w", err)
	}
	return openBaseline(r.baselinePath, wd, record)
}

// exclusions prepares the exclude patterns once for a run.
func (r *Runner) exclusions() (*config.Exclusions, error) {
	wd, errWd := os.Getwd()
	exclusions, err := r.Config.Exclusions(wd)
	if err != nil && errWd != nil {
		return nil, fmt.Errorf("%w: %w", err, errWd)
	}
	return exclusions, err
}

// runCops invokes every enabled cop against the file and returns the merged offense list.
func (r *Runner) runCops(fset *token.FileSet, file *ast.File, info *types.Info, pkg *types.Package, sharedFiles *sharedFileLoader, exclusions *config.Exclusions) []cop.Offense {
	sup := cop.ScanSuppressions(fset, file)
	// Use the physical filename, as cop.Pass.Filename does, not a //line name.
	filename := fset.PositionFor(file.Package, false).Filename

	var offenses []cop.Offense
	for _, c := range r.Cops {
		if exclusions.Excludes(c.Name(), filename) {
			continue
		}
		p := &cop.Pass{Cop: c, FileSet: fset, File: file, Info: info, Package: pkg}
		if sharedFiles != nil {
			p.SetTypedFiles(func() ([]*cop.Pass, error) {
				return sharedFiles.typedFiles(p)
			})
		}
		if s, ok := c.(cop.Scoped); ok && !s.InScope(p) {
			continue
		}
		if sev, ok := r.Config.SeverityFor(c.Name()); ok {
			p.SeverityOverride = &sev
		}
		c.Check(p)
		for _, o := range p.Offenses() {
			if sup.Suppresses(c.Name(), o.Pos.Line) {
				continue
			}
			// A cop can report an offense in a file other than the checked file.
			if exclusions.Excludes(c.Name(), o.Pos.Filename) {
				continue
			}
			offenses = append(offenses, o)
		}
	}
	return offenses
}

// finishCops returns what the cops report once they have checked every file.
// These offenses get the name and the severity of their cop, and go through
// the exclusions and the suppression directives, like those of a file.
func (r *Runner) finishCops(fset *token.FileSet, exclusions *config.Exclusions) []cop.Offense {
	var offenses []cop.Offense
	for _, c := range r.Cops {
		finisher, ok := c.(cop.Finisher)
		if !ok {
			continue
		}
		severity := c.Severity()
		if sev, ok := r.Config.SeverityFor(c.Name()); ok {
			severity = sev
		}
		for _, o := range finisher.Finish() {
			if exclusions.Excludes(c.Name(), o.Pos.Filename) {
				continue
			}
			o.CopName, o.Severity = c.Name(), severity
			offenses = append(offenses, o)
		}
	}
	return r.filterSuppressed(fset, offenses)
}

func (r *Runner) parseFiles(fset *token.FileSet, paths []string) ([]*ast.File, []string, bool) {
	var (
		parsed     []*ast.File
		parsedPath []string
	)
	for _, p := range paths {
		f, err := parser.ParseFile(fset, p, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			r.Reporter.FileFinished(p, nil)
			continue
		}
		parsed = append(parsed, f)
		parsedPath = append(parsedPath, p)
	}
	return parsed, parsedPath, len(parsed) > 0
}

// runProgramCops loads the whole program once and runs every registered
// whole-program cop against it. Excluded files stay in the program. Only the
// offenses that a cop reports in a file that it excludes are dropped. The
// other offenses are passed through the same suppression machinery as file
// cops, resolved per-file from the offense's own position. A load failure is
// reported as a diagnostic line and yields no offenses — whole-program
// analysis is best-effort, never fatal. The second result reports whether the
// program loaded, and so whether the cops ran.
func (r *Runner) runProgramCops(paths []string, exclusions *config.Exclusions) ([]cop.Offense, bool) {
	patterns := loadPatterns(paths)
	var program *prog.Program
	var err error
	if r.sharedProgramLoad {
		program, err = prog.LoadDirWithTests("", patterns...)
	} else {
		program, err = prog.Load(patterns...)
	}
	if err != nil {
		writef(os.Stderr, "whole-program analysis skipped: %v\n", err)
		return nil, false
	}

	var raw []cop.Offense
	for _, c := range r.ProgramCops {
		p := &prog.Pass{Cop: c, Program: program}
		if sev, ok := r.Config.SeverityFor(c.Name()); ok {
			p.SeverityOverride = &sev
		}
		c.Check(p)
		for _, o := range p.Offenses() {
			if !exclusions.Excludes(c.Name(), o.Pos.Filename) {
				raw = append(raw, o)
			}
		}
	}

	return r.filterSuppressed(program.Fset, raw), true
}

// filterSuppressed drops whole-program offenses that fall on a line carrying
// a //rubocop:disable directive for the offending cop. Suppression data is
// scanned lazily per source file and cached, mirroring the per-file cop path.
func (r *Runner) filterSuppressed(fset *token.FileSet, offenses []cop.Offense) []cop.Offense {
	cache := map[string]*cop.Suppressions{}
	suppressionsFor := func(filename string) *cop.Suppressions {
		if s, ok := cache[filename]; ok {
			return s
		}
		var s *cop.Suppressions
		if f, err := parser.ParseFile(fset, filename, nil, parser.ParseComments|parser.SkipObjectResolution); err == nil {
			s = cop.ScanSuppressions(fset, f)
		}
		cache[filename] = s
		return s
	}

	var kept []cop.Offense
	for _, o := range offenses {
		if s := suppressionsFor(o.Pos.Filename); s != nil && s.Suppresses(o.CopName, o.Pos.Line) {
			continue
		}
		kept = append(kept, o)
	}
	return kept
}

// loadPatterns turns the CLI's file/dir paths into go/packages load
// patterns. Directories become "<dir>/..." so the whole subtree is loaded;
// individual .go files are mapped to their containing directory (a package
// must be loaded as a unit). Duplicates are removed while preserving order.
func loadPatterns(paths []string) []string {
	if len(paths) == 0 {
		return []string{"./..."}
	}
	seen := map[string]bool{}
	var patterns []string
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			patterns = append(patterns, p)
		}
	}
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			add(packagePattern(filepath.Dir(p), false))
			continue
		}
		add(packagePattern(p, true))
	}
	return patterns
}

func packagePattern(path string, recursive bool) string {
	clean := filepath.ToSlash(filepath.Clean(path))
	if clean == "." {
		if recursive {
			return "./..."
		}
		return "."
	}
	if !filepath.IsAbs(clean) && !strings.HasPrefix(clean, "./") && !strings.HasPrefix(clean, "../") {
		clean = "./" + clean
	}
	if recursive {
		// filepath.Join would clean away the leading "./". Without it,
		// go/packages reads a relative directory as an import path.
		return strings.TrimSuffix(clean, "/") + "/..."
	}
	return clean
}

// typeCheck performs type-checking on a set of parsed files from the same directory.
// It uses a permissive configuration: errors are ignored so that cops can still
// run on code with unresolved imports.
// typedPackage is the type information of the files of one package.
type typedPackage struct {
	info  *types.Info
	types *types.Package
}

// typeCheckPackages type-checks the files of dir one package at a time, and
// returns the result for each package name. A directory can hold a package,
// its external tests, and a program that only "go run" builds. The type
// checker takes one package per call: given them all, it would keep the
// package of the first file and leave the files of the others without types.
func typeCheckPackages(fset *token.FileSet, dir string, files []*ast.File, imports types.Importer) map[string]typedPackage {
	byName := make(map[string][]*ast.File)
	for _, file := range files {
		byName[file.Name.Name] = append(byName[file.Name.Name], file)
	}
	typed := make(map[string]typedPackage)
	for name, group := range byName {
		info, pkg := typeCheckWithImporter(fset, dir, group, imports)
		typed[name] = typedPackage{info: info, types: pkg}
	}
	return typed
}

func typeCheck(fset *token.FileSet, dir string, files []*ast.File) (*types.Info, *types.Package) {
	return typeCheckWithImporter(fset, dir, files, resolveImports(dir, files))
}

func typeCheckWithImporter(fset *token.FileSet, dir string, files []*ast.File, imports types.Importer) (*types.Info, *types.Package) {
	info := &types.Info{
		Types:        make(map[ast.Expr]types.TypeAndValue),
		Defs:         make(map[*ast.Ident]types.Object),
		Uses:         make(map[*ast.Ident]types.Object),
		Selections:   make(map[*ast.SelectorExpr]*types.Selection),
		FileVersions: make(map[*ast.File]string),
	}

	cfg := &types.Config{
		GoVersion: moduleGoVersion(dir),
		Importer:  imports,
		// Ignore import errors — we just want the type info we can get.
		Error: func(error) {},
	}

	// Use the directory name as the package path.
	pkg, _ := cfg.Check(dir, fset, files, info)

	return info, pkg
}

// groupByDir groups file paths by their parent directory.
func groupByDir(files []string) map[string][]string {
	m := make(map[string][]string)
	for _, f := range files {
		dir := filepath.Dir(f)
		m[dir] = append(m[dir], f)
	}
	return m
}

func maxSeverity(offenses []cop.Offense) cop.Severity {
	s := cop.Convention
	for _, o := range offenses {
		if o.Severity > s {
			s = o.Severity
		}
	}
	return s
}

func collectGoFiles(paths []string) ([]string, error) {
	var files []string

	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", path, err)
		}

		if !info.IsDir() {
			if strings.HasSuffix(path, ".go") {
				files = append(files, path)
			}
			continue
		}

		err = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && p != path && (strings.HasPrefix(d.Name(), ".") || d.Name() == "vendor" || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			if !d.IsDir() && strings.HasSuffix(p, ".go") {
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("walking %s: %w", path, err)
		}
	}

	slices.Sort(files)

	return files, nil
}
