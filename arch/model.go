// Package arch holds cops that keep the packages of a module in their layers.
package arch

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"strings"

	"github.com/dgageot/rubocop-go/cop"
)

// Model is the intended architecture of one module: its layers, the packages
// that each one holds, and the layers that each one may import.
type Model struct {
	// Module is the import path of the module that the layers describe.
	Module string `json:"module"`
	// Layers lists the layers. Their order carries no meaning.
	Layers []Layer `json:"layers"`
}

// Layer is a group of packages that follow the same import rules.
type Layer struct {
	Name string `json:"name"`
	// Purpose says what the layer is for, and what it must not know. The cop
	// gives it as the reason of the imports that it forbids to the layer.
	Purpose string `json:"purpose"`
	// Patterns select the packages of the layer, as [cop.InModulePackage]
	// describes them. When the patterns of several layers select a package,
	// its own directory wins over a tree, and a deeper tree over a shallower
	// one.
	Patterns []string `json:"patterns"`
	// Allows names the other layers that this one may import. A layer may
	// always import itself. It may import no other layer than these.
	Allows []string `json:"allows"`
}

func (m Model) validate() error {
	if m.Module == "" {
		return errors.New("arch: the model names no module")
	}
	if len(m.Layers) == 0 {
		return errors.New("arch: the model has no layer")
	}
	names := map[string]bool{}
	holders := map[string]string{}
	for _, l := range m.Layers {
		if l.Name == "" || names[l.Name] {
			return fmt.Errorf("arch: empty or repeated layer name %q", l.Name)
		}
		names[l.Name] = true
		for _, pattern := range l.Patterns {
			if !validPattern(pattern) {
				return fmt.Errorf("arch: layer %q: invalid package pattern %q", l.Name, pattern)
			}
			if other, held := holders[pattern]; held {
				return fmt.Errorf("arch: layers %q and %q both hold package pattern %q", other, l.Name, pattern)
			}
			holders[pattern] = l.Name
		}
	}
	for _, l := range m.Layers {
		seen := map[string]bool{}
		for _, to := range l.Allows {
			if !names[to] || to == l.Name || seen[to] {
				return fmt.Errorf("arch: layer %q: unknown, repeated or own layer %q in the layers it allows", l.Name, to)
			}
			seen[to] = true
		}
	}
	return nil
}

// validPattern accepts the clean patterns of [cop.InModulePackage].
func validPattern(pattern string) bool {
	if pattern == "..." {
		return true
	}
	dir := strings.TrimSuffix(pattern, "/...")
	return fs.ValidPath(dir) && !strings.Contains(dir, "...") && (dir != "." || pattern == ".") &&
		!strings.ContainsAny(pattern, "\\*?[] \t\n\r")
}

// LayerOf returns the layer that holds the package in dir, a clean,
// slash-separated directory of the module, where "." is its root. The second
// result is false when no layer selects the package.
func (m Model) LayerOf(dir string) (Layer, bool) {
	best, layer := -1, Layer{}
	for _, l := range m.Layers {
		for _, pattern := range l.Patterns {
			if !cop.MatchPackage(pattern, dir) {
				continue
			}
			if s := specificity(pattern); s > best {
				best, layer = s, l
			}
		}
	}
	return layer, best >= 0
}

// specificity ranks the patterns that select one package: its own directory
// first, then the deepest tree. Such trees are all prefixes of the directory,
// so the longest is the deepest.
func specificity(pattern string) int {
	dir, tree := strings.CutSuffix(pattern, "/...")
	switch {
	case pattern == "...":
		return 0
	case tree:
		return len(dir) + 1
	default:
		return math.MaxInt
	}
}
