package arch

import (
	"fmt"
	"go/ast"
	"path"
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
		return nil, fmt.Errorf("arch: %w", err)
	}
	return cop.New(cop.Meta{
		Name:        LayersName,
		Description: "Packages must import only the layers that their own layer allows",
		Severity:    cop.Error,
	}, func(p *cop.Pass) {
		rel, _ := p.ModuleRelPath()
		from, layered := model.LayerOf(path.Dir(rel))
		if !layered {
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
