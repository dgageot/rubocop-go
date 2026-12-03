package arch

import (
	"fmt"
	"go/ast"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dgageot/rubocop-go/cop"
)

// LayersName is the name of the cop that [NewLayers] returns.
const LayersName = "Architecture/Layers"

// NewLayers returns the cop that keeps the packages of model.Module in their
// layers. It reports each import of a package whose layer the layer of the
// importing package does not allow, with the purpose of that layer as the
// reason.
//
// The cop reads imports alone. It therefore needs no type information, works
// on code that does not compile, and sees the files of every platform and
// build tag, as the runner gives them all.
//
// A package that no layer selects escapes the rules: the cop cannot check its
// imports, and lets every layer import it. The cop reports such a package
// once, in the first of its files.
//
// A pattern that selects no package does nothing, and often names a package
// that has moved. Once the run has checked its last file, the cop reports
// such a pattern against the go.mod of the module. It looks for the package
// on disk, where the runner finds files: a run on a part of the module
// reports the same patterns as a run on all of it.
//
// It leaves alone:
//   - test files, which may import any layer, and directories of tests only;
//   - the files of every other module, nested ones included;
//   - imports of other modules and of the standard library.
//
// NewLayers returns an error for a model that names no module or no layer,
// repeats a layer name or a package pattern, or allows an unknown layer.
func NewLayers(model Model) (*cop.Func, error) {
	if err := model.validate(); err != nil {
		return nil, fmt.Errorf("arch: %w", err)
	}
	// roots holds the roots of the module that the run has checked files of.
	roots := map[string]bool{}
	return cop.New(cop.Meta{
		Name:        LayersName,
		Description: "Packages must import only the layers that their own layer allows",
		Severity:    cop.Error,
	}, func(p *cop.Pass) {
		rel, _ := p.ModuleRelPath()
		roots[moduleRoot(p.Filename(), rel)] = true
		dir := path.Dir(rel)
		from, layered := model.LayerOf(dir)
		if !layered {
			if standsForItsPackage(p) {
				p.Reportf(p.File.Name, "package %s is in no layer: add it to a layer of the model", path.Join(model.Module, dir))
			}
			return
		}
		p.ForEachImport(func(imp *ast.ImportSpec) {
			imported := cop.ImportPath(imp)
			dir, local := packageDir(model.Module, imported)
			if !local {
				return
			}
			to, layered := model.LayerOf(dir)
			if !layered || to.Name == from.Name || slices.Contains(from.Allows, to.Name) {
				return
			}
			offense := cop.NewOffense(p.Cop, p.FileSet, imp.Path,
				fmt.Sprintf("layer %q must not import layer %q (%s)", from.Name, to.Name, imported))
			if purpose := strings.TrimSpace(from.Purpose); purpose != "" {
				offense.Reason = from.Name + ": " + purpose
			}
			p.ReportOffense(offense)
		})
	}, cop.WithScope(func(p *cop.Pass) bool {
		module, ok := p.ModulePath()
		return ok && module == model.Module && !p.IsTestFile()
	}), cop.WithFinally(func() []cop.Offense {
		var offenses []cop.Offense
		for _, root := range slices.Sorted(maps.Keys(roots)) {
			offenses = append(offenses, deadPatterns(model, root)...)
		}
		clear(roots)
		return offenses
	})), nil
}

// moduleRoot returns the root of the module that holds filename, spelled as
// filename is. rel is the path of the file from that root.
func moduleRoot(filename, rel string) string {
	return filepath.Join(filepath.Dir(filename), strings.Repeat("../", strings.Count(rel, "/")))
}

// deadPatterns returns an offense for each pattern of model that selects no
// package of the module at root. No Go file is at fault: the offenses are
// against the go.mod of the module.
func deadPatterns(model Model, root string) []cop.Offense {
	at := token.Position{Filename: filepath.Join(root, "go.mod")}
	var offenses []cop.Offense
	for _, l := range model.Layers {
		for _, pattern := range l.Patterns {
			if selectsAPackage(root, pattern) {
				continue
			}
			offenses = append(offenses, cop.Offense{
				Pos: at, End: at,
				Message: fmt.Sprintf("pattern %q of layer %q selects no package: remove it from the model", pattern, l.Name),
			})
		}
	}
	return offenses
}

// selectsAPackage reports whether pattern selects a directory that holds a Go
// file, in the module at root. It looks where the runner finds the files of
// that module: not in a nested module, nor below a directory named vendor or
// testdata, or whose name starts with a dot.
func selectsAPackage(root, pattern string) bool {
	dir, tree := strings.CutSuffix(pattern, "/...")
	if pattern == "..." {
		dir, tree = ".", true
	}
	for parent := dir; parent != "."; parent = path.Dir(parent) {
		if isModule(filepath.Join(root, filepath.FromSlash(parent))) {
			return false
		}
	}
	start := filepath.Join(root, filepath.FromSlash(dir))
	found := false
	_ = filepath.WalkDir(start, func(name string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return fs.SkipDir
		case name == start:
			return nil
		case entry.IsDir():
			if !tree || skippedByTheRunner(entry.Name()) || isModule(name) {
				return fs.SkipDir
			}
		case strings.HasSuffix(name, ".go"):
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

func isModule(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "go.mod"))
	return err == nil && info.Mode().IsRegular()
}

func skippedByTheRunner(dir string) bool {
	return dir == "vendor" || dir == "testdata" || strings.HasPrefix(dir, ".")
}

// standsForItsPackage reports whether the file of p is the first, by name, of
// the files that the cop checks in its directory. What the cop has to say
// about a package, it says once, in that file. A file that is not on disk
// stands for its package alone.
func standsForItsPackage(p *cop.Pass) bool {
	entries, err := os.ReadDir(filepath.Dir(p.Filename()))
	if err != nil {
		return true
	}
	for _, entry := range entries {
		if name := entry.Name(); !entry.IsDir() && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			return name == filepath.Base(p.Filename())
		}
	}
	return true
}

// packageDir returns the directory, in module, of the package with the given
// import path. The second result is false for a package of another module.
func packageDir(module, pkg string) (string, bool) {
	if pkg == module {
		return ".", true
	}
	return strings.CutPrefix(pkg, module+"/")
}
