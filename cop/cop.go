// Package cop defines the core types for writing custom cops.
//
// A cop is a rule that inspects Go source code and reports offenses.
// The recommended way to define one is to build a [Func]:
//
//	var LintOsExit = cop.New(cop.Meta{
//	    Name:        "Lint/OsExit",
//	    Description: "Avoid os.Exit outside of main()",
//	    Severity:    cop.Warning,
//	}, func(p *cop.Pass) {
//	    p.ForEachFunc(func(fn *ast.FuncDecl) { ... })
//	})
//
// To restrict a cop to a subset of files, pass [WithScope]:
//
//	var TUIViewPurity = cop.New(cop.Meta{Name: "Lint/TUIViewPurity", ...},
//	    func(p *cop.Pass) { ... },
//	    cop.WithScope(cop.UnderDir("pkg/tui")),
//	)
//
// Use [WithMinGoVersion] to require a file language version for newer syntax,
// and [WithMinStdlibVersion] to require newer standard-library APIs. Both accept
// versions such as "go1.26" and skip older or unknown targets. File build
// constraints determine the language version; standard-library availability
// uses the higher of the file and package versions, never the running toolchain.
//
// You can also implement [Cop] yourself if your cop needs to keep state
// across calls; in that case, embed [Meta] for the field-style metadata
// and provide your own Name/Description/Severity/Check methods.
package cop

import (
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/token"
	"go/types"
	"go/version"
	"slices"
	"strings"
	"sync"
)

// Severity represents the severity level of an offense.
type Severity int

const (
	Convention Severity = iota // style violation
	Warning                    // potential issue
	Error                      // definite bug
)

func (s Severity) String() string {
	switch s {
	case Convention:
		return "C"
	case Warning:
		return "W"
	case Error:
		return "E"
	default:
		return "?"
	}
}

// Color returns the ANSI color code for the severity.
func (s Severity) Color() string {
	switch s {
	case Convention:
		return "\033[36m" // cyan
	case Warning:
		return "\033[33m" // yellow
	case Error:
		return "\033[31m" // red
	default:
		return ""
	}
}

// Offense represents a single violation found by a cop.
type Offense struct {
	Pos     token.Position
	End     token.Position
	Message string
	// Reason says why the rule exists, when the message does not. It is the
	// same for every offense of the rule and does not identify one: reporters
	// print it, and a baseline does not match on it.
	Reason   string
	CopName  string
	Severity Severity
}

// Pass carries everything a Cop needs to inspect a single file.
//
// FileSet and File are always populated. Info and Package are populated only
// for cops that opt into type information by implementing the TypeAware
// interface; otherwise they are nil.
type Pass struct {
	Cop     Cop
	FileSet *token.FileSet
	File    *ast.File
	Info    *types.Info
	Package *types.Package

	// SeverityOverride, when non-nil, replaces the cop's default severity
	// on every offense reported through this pass. Set by the runner from
	// .rubocop-go.yml.
	SeverityOverride *Severity

	offenses   []Offense
	typedFiles func() ([]*Pass, error)

	// moduleRelPath is the path given to SetModuleRelPath, if hasModuleRelPath.
	moduleRelPath    string
	hasModuleRelPath bool
	// modulePath is the import path given to SetModulePath, if any.
	modulePath string
}

// TypedFiles returns read-only typed views of this file. The runner supplies
// shared package variants in load order, falling back to a local package load.
// Without a provider, it reuses existing type information or best-effort checks
// the current AST alone; type errors may leave that view incomplete.
// Each view's FileSet, File, Info and Package belong together: do not mix nodes
// or positions between views. Report through the receiving pass, using
// ReportOffense to preserve view positions. The runner also checks inactive and
// unloadable files best-effort. Custom providers may return no views or an error.
func (p *Pass) TypedFiles() ([]*Pass, error) {
	if p.typedFiles != nil {
		return p.typedFiles()
	}
	info, pkg := p.Info, p.Package
	if info == nil || pkg == nil {
		if p.FileSet == nil || p.File == nil {
			return nil, errors.New("typed file views unavailable")
		}
		info = &types.Info{
			Types:        make(map[ast.Expr]types.TypeAndValue),
			Defs:         make(map[*ast.Ident]types.Object),
			Uses:         make(map[*ast.Ident]types.Object),
			Selections:   make(map[*ast.SelectorExpr]*types.Selection),
			Instances:    make(map[*ast.Ident]types.Instance),
			Implicits:    make(map[ast.Node]types.Object),
			Scopes:       make(map[ast.Node]*types.Scope),
			FileVersions: make(map[*ast.File]string),
		}
		cfg := types.Config{
			Importer: importer.ForCompiler(p.FileSet, "gc", nil),
			Error:    func(error) {}, // Keep checking after errors for partial type information.
		}
		pkg, _ = cfg.Check(p.PackageName(), p.FileSet, []*ast.File{p.File}, info)
	}
	return []*Pass{{
		Cop: p.Cop, FileSet: p.FileSet, File: p.File,
		Info: info, Package: pkg, SeverityOverride: p.SeverityOverride,
		moduleRelPath: p.moduleRelPath, hasModuleRelPath: p.hasModuleRelPath, modulePath: p.modulePath,
	}}, nil
}

// SetTypedFiles lets custom runners provide lazy views for TypedFiles. Set it
// before publishing the pass; nil removes the provider. Providers must follow
// the TypedFiles contract and support concurrent calls if their cops make them.
func (p *Pass) SetTypedFiles(provider func() ([]*Pass, error)) {
	p.typedFiles = provider
}

// Report records an offense covering the source span of the AST node n.
func (p *Pass) Report(n ast.Node, message string) {
	p.ReportAt(n.Pos(), n.End(), message)
}

// Reportf records an offense covering the source span of the AST node n.
// The message is formatted with fmt.Sprintf semantics.
func (p *Pass) Reportf(n ast.Node, format string, args ...any) {
	p.ReportAtf(n.Pos(), n.End(), format, args...)
}

// ReportAt records an offense covering the half-open [pos, end) range.
// Use it when you want a span narrower or wider than an ast.Node naturally
// covers.
func (p *Pass) ReportAt(pos, end token.Pos, message string) {
	p.ReportOffense(NewOffenseAt(p.Cop, p.FileSet, pos, end, message))
}

// ReportOffense forwards a diagnostic without reconstructing its source positions.
// The receiving cop's name, severity and override are applied.
func (p *Pass) ReportOffense(o Offense) {
	o.CopName = p.Cop.Name()
	o.Severity = p.Cop.Severity()
	if p.SeverityOverride != nil {
		o.Severity = *p.SeverityOverride
	}
	p.offenses = append(p.offenses, o)
}

// ReportAtf records an offense covering the half-open [pos, end) range.
// Use it when you want a span narrower or wider than an ast.Node naturally
// covers.
func (p *Pass) ReportAtf(pos, end token.Pos, format string, args ...any) {
	msg := format
	if len(args) > 0 {
		msg = fmt.Sprintf(format, args...)
	}
	p.ReportAt(pos, end, msg)
}

// ReportMissing is a convenience for the recurring "X is missing entries
// for: a, b, c" diagnostic emitted by dispatch-table cops. names is sorted
// (stable, in place on a defensive copy) and joined with ", " before being
// substituted into format. The method is a no-op when names is empty, so
// callers can collect candidates unconditionally and let the helper decide
// whether to emit anything.
//
//	p.ReportMissing(anchor, "registry is missing entries for: %s", missing)
func (p *Pass) ReportMissing(anchor ast.Node, format string, names []string) {
	if len(names) == 0 {
		return
	}
	sorted := slices.Sorted(slices.Values(names))
	p.Reportf(anchor, format, strings.Join(sorted, ", "))
}

// Offenses returns the offenses accumulated so far on this pass.
func (p *Pass) Offenses() []Offense {
	return p.offenses
}

// Filename returns the path of the file being inspected.
func (p *Pass) Filename() string {
	return p.FileSet.PositionFor(p.File.Package, false).Filename
}

// PackageName returns the declared package name of the file.
func (p *Pass) PackageName() string {
	return p.File.Name.Name
}

// GoVersion returns the file's effective Go language version, or "" if unknown.
// File versions from build constraints take precedence over the package version.
// Use [Pass.StdlibVersion] instead to check standard-library API availability.
func (p *Pass) GoVersion() string {
	if p.Info != nil {
		if v := p.Info.FileVersions[p.File]; v != "" {
			return v
		}
	}
	if p.Package != nil {
		return p.Package.GoVersion()
	}
	return ""
}

// StdlibVersion returns the target Go version for standard-library APIs, or ""
// if unknown. It combines the explicit file and package requirements, never
// the running toolchain or the type checker's minimum language-version floor.
func (p *Pass) StdlibVersion() string {
	v := p.GoVersion()
	// go/types floors tagged files at go1.21, even for a go1.20 constraint.
	// API availability follows the actual constraint, not that language floor.
	if p.File != nil && version.IsValid(p.File.GoVersion) {
		v = p.File.GoVersion
	}
	if !version.IsValid(v) {
		v = ""
	}
	if p.Package != nil {
		if pkgVersion := p.Package.GoVersion(); version.IsValid(pkgVersion) && version.Compare(pkgVersion, v) > 0 {
			v = pkgVersion
		}
	}
	return v
}

// IsMain reports whether the file declares package main.
func (p *Pass) IsMain() bool {
	return p.PackageName() == "main"
}

// IsTestFile reports whether the file's name ends with _test.go.
func (p *Pass) IsTestFile() bool {
	return strings.HasSuffix(p.Filename(), "_test.go")
}

// IsBlackBoxTest reports whether the file declares an external test package
// (a package name ending in _test). Such files live alongside production code
// but live in a separate package and may import what they please.
func (p *Pass) IsBlackBoxTest() bool {
	return strings.HasSuffix(p.PackageName(), "_test")
}

// Cop is the interface that all cops must implement.
type Cop interface {
	// Name returns the cop's qualified name (e.g. "Lint/OsExit").
	Name() string

	// Description returns a short human-readable description of what the cop checks.
	Description() string

	// Severity returns the default severity for offenses reported by this cop.
	Severity() Severity

	// Check inspects a file and reports offenses via p.Report.
	Check(p *Pass)
}

// Meta carries the static metadata of a cop. It is plain data with no
// methods of its own — wrap it in a [Func] (or your own struct that
// supplies the Cop interface methods) to obtain a runnable cop.
//
//	var LintOsExit = cop.New(cop.Meta{
//	    Name:        "Lint/OsExit",
//	    Description: "Avoid os.Exit outside of main()",
//	    Severity:    cop.Warning,
//	}, func(p *cop.Pass) { ... })
type Meta struct {
	Name        string
	Description string
	Severity    Severity
}

// Func is the standard way to build a cop: provide [Meta], an optional
// [CheckScope], and a check function. Most project-specific rules need
// nothing beyond a Func — define a struct only if your cop must keep
// state across files.
type Func struct {
	Meta

	// Scope, when non-nil, decides whether the cop runs on a given file.
	// Returning false from Scope short-circuits the cop entirely; Run
	// is not called and no offense can be produced.
	Scope CheckScope
	// Candidate is a pure syntax-only prefilter. False must mean Check cannot
	// report an offense. Nil accepts every file; it does not change file coverage.
	Candidate func(*ast.File) bool
	// MinGoVersion is the minimum file language version for syntax, such as
	// "go1.26". Check skips files with older or unknown [Pass.GoVersion] values.
	MinGoVersion string
	// MinStdlibVersion is the minimum version for standard-library APIs.
	// Check skips files with older or unknown [Pass.StdlibVersion] values.
	// When both minimums are set, both requirements must be satisfied.
	MinStdlibVersion string
	// Types, when true, opts the cop into type information. The runner
	// type-checks the package and populates p.Info / p.Package on the
	// Pass passed to Run. This is the [Func]-based equivalent of
	// implementing [TypeAware] on a custom struct.
	Types bool
	// Run is the check function. It is the production-side equivalent of
	// the Check method on Cop.
	Run func(*Pass)
	// Finally, when non-nil, returns what the cop reports once it has checked
	// the last file of a run. This is the [Func]-based equivalent of
	// implementing [Finisher] on a custom struct.
	Finally func() []Offense
}

// FuncOption configures a Func created with [New].
type FuncOption func(*Func)

// WithScope restricts a Func to files matching scope.
func WithScope(scope CheckScope) FuncOption {
	return func(f *Func) { f.Scope = scope }
}

// WithCandidate sets a conservative syntax-only prefilter, independent of Scope.
func WithCandidate(candidate func(*ast.File) bool) FuncOption {
	return func(f *Func) { f.Candidate = candidate }
}

// WithMinGoVersion requires a file language version of at least minimum
// (e.g. "go1.26") for newer syntax. Use [WithMinStdlibVersion] for library APIs.
// It requests type information and skips unknown targets, independently of Scope.
func WithMinGoVersion(minimum string) FuncOption {
	return func(f *Func) { f.MinGoVersion = minimum }
}

// WithMinStdlibVersion requires standard-library APIs from at least minimum
// (e.g. "go1.26"). It requests type information and skips unknown targets,
// independently of Scope and any [WithMinGoVersion] language requirement.
func WithMinStdlibVersion(minimum string) FuncOption {
	return func(f *Func) { f.MinStdlibVersion = minimum }
}

// WithTypes opts a Func into type information.
func WithTypes() FuncOption {
	return func(f *Func) { f.Types = true }
}

// WithFinally makes a Func report offenses once it has checked the last file
// of a run. See [Finisher].
func WithFinally(finally func() []Offense) FuncOption {
	return func(f *Func) { f.Finally = finally }
}

// New is shorthand for a Func.
func New(meta Meta, run func(*Pass), opts ...FuncOption) *Func {
	f := &Func{Meta: meta, Run: run}
	for _, opt := range opts {
		opt(f)
	}
	return f
}

// Name implements [Cop].
func (f *Func) Name() string { return f.Meta.Name }

// Description implements [Cop].
func (f *Func) Description() string { return f.Meta.Description }

// Severity implements [Cop].
func (f *Func) Severity() Severity { return f.Meta.Severity }

// Check implements [Cop].
func (f *Func) Check(p *Pass) {
	if f.Candidate != nil && !f.Candidate(p.File) {
		return
	}
	if f.MinGoVersion != "" && (!version.IsValid(f.MinGoVersion) || version.Compare(p.GoVersion(), f.MinGoVersion) < 0) {
		return
	}
	if f.MinStdlibVersion != "" && (!version.IsValid(f.MinStdlibVersion) || version.Compare(p.StdlibVersion(), f.MinStdlibVersion) < 0) {
		return
	}
	if f.Run != nil {
		f.Run(p)
	}
}

// InScope implements [Scoped]. A nil Scope matches every file.
func (f *Func) InScope(p *Pass) bool {
	return f.Scope == nil || f.Scope(p)
}

// NeedsTypes implements [TypeAware].
func (f *Func) NeedsTypes() bool {
	return f.Types || f.MinGoVersion != "" || f.MinStdlibVersion != ""
}

// Finish implements [Finisher]. A nil Finally reports nothing.
func (f *Func) Finish() []Offense {
	if f.Finally == nil {
		return nil
	}
	return f.Finally()
}

// Scoped is an optional interface a Cop can implement to skip the entire
// file before Check is called. The runner consults InScope first; if it
// returns false, Check is not invoked and the cop produces no offenses
// for that file.
//
// Use it (transitively, via [Func.Scope] and the helpers in scope.go) to
// declare scope filters once on the cop instead of repeating them at the
// top of every Check function.
type Scoped interface {
	InScope(p *Pass) bool
}

// TypeAware is an optional interface that a Cop can implement to request
// type information. When a cop implements TypeAware and NeedsTypes returns
// true, the runner type-checks the package and populates p.Info and
// p.Package on the Pass passed to Check.
type TypeAware interface {
	NeedsTypes() bool
}

// Finisher is an optional interface that a Cop can implement to report what
// no file shows alone, such as a rule that applies to none of them. The runner
// calls Finish once per run, after the cop has checked the last file, and
// reports the offenses it returns under the name and the severity of the cop.
//
// Such a cop keeps state from one file to the next. Finish must leave it
// ready for another run.
type Finisher interface {
	Finish() []Offense
}

// NewOffense creates an offense for a given cop covering the source span of
// the AST node n.
func NewOffense(c Cop, fset *token.FileSet, n ast.Node, message string) Offense {
	return NewOffenseAt(c, fset, n.Pos(), n.End(), message)
}

// NewOffenseAt creates an offense covering an arbitrary [pos, end) range.
// Use it when the natural span of an ast.Node is wider or narrower than what
// you want to highlight.
func NewOffenseAt(c Cop, fset *token.FileSet, pos, end token.Pos, message string) Offense {
	return NewOffenseFor(c.Name(), c.Severity(), fset, pos, end, message)
}

// NewOffenseFor creates an offense from a cop's name and severity directly,
// without a [Cop] value. Whole-program cops (which carry a different Check
// signature than [Cop]) use it to produce offenses in the same vocabulary
// as file-scoped cops.
func NewOffenseFor(name string, sev Severity, fset *token.FileSet, pos, end token.Pos, message string) Offense {
	return Offense{
		Pos:      fset.Position(pos),
		End:      fset.Position(end),
		Message:  message,
		CopName:  name,
		Severity: sev,
	}
}

var (
	mu       sync.Mutex
	registry []Cop
)

// Register adds a cop to the global registry. The bundled CLI in main.go
// uses this so that adding a cop to the cops/ package is enough to ship it.
//
// Embedders that build their own runner (see examples/embed) typically do
// not call Register at all — they pass an explicit slice of cops to
// runner.New and never touch the global. Use whichever style suits your
// program; the two can also coexist.
func Register(c Cop) {
	mu.Lock()
	defer mu.Unlock()
	registry = append(registry, c)
}

// All returns every cop registered through Register.
// Embedders maintaining their own slice should not need this.
func All() []Cop {
	mu.Lock()
	defer mu.Unlock()
	return slices.Clone(registry)
}
