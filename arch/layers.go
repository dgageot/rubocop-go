package arch

import (
	"go/ast"
	"path"
	"slices"
	"strings"

	"github.com/dgageot/rubocop-go/cop"
)

// NewLayers returns the cop that keeps the packages of model.Module in their
// layers. It reports each import of a package whose layer the layer of the
// importing package does not allow.
//
// The cop reads imports alone. It therefore needs no type information, works
// on code that does not compile, and sees the files of every platform and
// build tag, as the runner gives them all.
//
// It leaves alone:
//   - test files, which may import any layer;
//   - the files of every other module, nested ones included;
//   - a package that no layer selects, and the imports of such a package;
//   - imports of other modules and of the standard library.
//
// NewLayers returns an error for a model that names no module or no layer,
// repeats a layer name or a package pattern, or allows an unknown layer.
func NewLayers(model Model) (*cop.Func, error) {
	if err := model.validate(); err != nil {
		return nil, err
	}
	allows := map[string][]string{}
	for _, l := range model.Layers {
		allows[l.Name] = l.Allows
	}

	return cop.New(cop.Meta{
		Name:        "Architecture/Layers",
		Description: "Packages must import only the layers that their own layer allows",
		Severity:    cop.Error,
	}, func(p *cop.Pass) {
		rel, _ := p.ModuleRelPath()
		from := model.layerOf(path.Dir(rel))
		if from == "" {
			return
		}
		p.ForEachImport(func(imp *ast.ImportSpec) {
			imported := cop.ImportPath(imp)
			dir, local := packageDir(model.Module, imported)
			if !local {
				return
			}
			to := model.layerOf(dir)
			if to == "" || to == from || slices.Contains(allows[from], to) {
				return
			}
			p.Reportf(imp.Path, "layer %q must not import layer %q (%s)", from, to, imported)
		})
	}, cop.WithScope(func(p *cop.Pass) bool {
		module, ok := p.ModulePath()
		return ok && module == model.Module && !p.IsTestFile()
	})), nil
}

// packageDir returns the directory, in module, of the package with the given
// import path. The second result is false for a package of another module.
func packageDir(module, pkg string) (string, bool) {
	if pkg == module {
		return ".", true
	}
	return strings.CutPrefix(pkg, module+"/")
}
