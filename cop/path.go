package cop

import (
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"
)

// FileMatches reports whether the file under inspection has the given
// repository-relative path. Match is by suffix (with a leading slash to
// avoid spurious matches inside another directory) or by exact equality —
// so a cop that wants to run on "pkg/runtime/event.go" works regardless
// of whether it sees an absolute or a relative filename.
//
//	if !p.FileMatches("pkg/runtime/event.go") { return }
func (p *Pass) FileMatches(repoRelPath string) bool {
	slash := filepath.ToSlash(p.Filename())
	return slash == repoRelPath || strings.HasSuffix(slash, "/"+repoRelPath)
}

// FileUnder reports whether the file under inspection lives anywhere inside
// the given repository-relative directory. The directory matches at any
// depth of the filename: "pkg/tui" also matches "vendor/x/pkg/tui/view.go".
// Use [Pass.ModuleRelPath] to match one directory of a module.
//
//	if !p.FileUnder("pkg/tui") { return }
func (p *Pass) FileUnder(repoRelDir string) bool {
	slash := filepath.ToSlash(p.Filename())
	dir := strings.Trim(repoRelDir, "/")
	return strings.Contains(slash, "/"+dir+"/") || strings.HasPrefix(slash, dir+"/")
}

// PathSegment returns the directory name that immediately follows parent in
// the file's path. For example, in "/repo/pkg/config/v3/types.go" with
// parent "pkg/config", it returns ("v3", true). The second result is false
// when parent does not appear in the file's path or the match lands on the
// final filename (e.g. "pkg/config/types.go" with parent "pkg/config").
//
//	dir, ok := p.PathSegment("pkg/config")
//	if !ok { return }
func (p *Pass) PathSegment(parent string) (string, bool) {
	// Prepend a slash so a match at the start of the path looks the same as
	// a match anywhere else.
	slash := "/" + filepath.ToSlash(p.Filename())
	needle := "/" + strings.Trim(parent, "/") + "/"

	_, rest, ok := strings.Cut(slash, needle)
	if !ok {
		return "", false
	}
	seg, _, ok := strings.Cut(rest, "/")
	if !ok {
		return "", false
	}
	return seg, true
}

// ModuleRelPath returns the slash-separated path of the file under inspection
// relative to the root of its module: the nearest directory, at or above the
// file, that holds a go.mod. The second result is false when the file is in
// no module.
//
// Unlike the filename, the result is the same wherever the runner starts and
// however its paths are spelled, so it is a stable anchor for a rule about
// one part of a module. A file of a nested module is relative to that module.
//
// The lookup reads the file system on each call. It resolves a relative
// filename from the working directory and does not resolve symbolic links in
// the filename.
//
//	rel, ok := p.ModuleRelPath() // "pkg/runtime/event.go", true
func (p *Pass) ModuleRelPath() (string, bool) {
	if p.hasModuleRelPath {
		return p.moduleRelPath, true
	}
	_, rel, ok := moduleOf(p.Filename())
	return rel, ok
}

// SetModuleRelPath states the module-relative path of a file that is not on
// disk, such as the synthetic source of a test. Set it before publishing the
// pass. See [Pass.ModuleRelPath].
func (p *Pass) SetModuleRelPath(rel string) {
	p.moduleRelPath = cleanModulePath(rel)
	p.hasModuleRelPath = true
}

// ModulePath returns the import path of the module that holds the file under
// inspection, as the go.mod at the root of that module declares it. The second
// result is false when the file is in no module, or in one whose go.mod names
// none.
//
// A rule about the packages of one module compares this path, so that it
// leaves the files of a nested or neighboring module alone.
//
// A file whose path was stated with [Pass.SetModuleRelPath] is in the module
// stated with [Pass.SetModulePath], and in none without it. Otherwise the
// lookup reads the file system on each call, like [Pass.ModuleRelPath].
//
//	module, ok := p.ModulePath() // "example.com/project", true
func (p *Pass) ModulePath() (string, bool) {
	if p.modulePath != "" {
		return p.modulePath, true
	}
	if p.hasModuleRelPath {
		return "", false
	}
	root, _, ok := moduleOf(p.Filename())
	if !ok {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", false
	}
	module := modfile.ModulePath(data)
	return module, module != ""
}

// SetModulePath states the module of a file that is not on disk, such as the
// synthetic source of a test. Set it before publishing the pass. See
// [Pass.ModulePath].
func (p *Pass) SetModulePath(module string) {
	p.modulePath = module
}

// PackagePath returns the import path of the package that the file under
// inspection belongs to: the path of its module, then its directory in that
// module. The second result is false when the file is in no module.
//
// The path names the directory. It is therefore the same for the files of an
// external test package as for the package they test.
//
//	pkg, ok := p.PackagePath() // "example.com/project/pkg/runtime", true
func (p *Pass) PackagePath() (string, bool) {
	module, ok := p.ModulePath()
	if !ok {
		return "", false
	}
	rel, ok := p.ModuleRelPath()
	if !ok {
		return "", false
	}
	return path.Join(module, path.Dir(rel)), true
}

func cleanModulePath(rel string) string {
	return path.Clean(filepath.ToSlash(rel))
}

// moduleOf returns the nearest directory, at or above filename, that holds a
// go.mod, and the slash-separated path of filename relative to it.
func moduleOf(filename string) (root, rel string, ok bool) {
	if filename == "" {
		return "", "", false
	}
	abs, err := filepath.Abs(filename)
	if err != nil {
		return "", "", false
	}
	for dir := filepath.Dir(abs); ; {
		if info, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil && info.Mode().IsRegular() {
			rel, err := filepath.Rel(dir, abs)
			if err != nil {
				return "", "", false
			}
			return dir, filepath.ToSlash(rel), true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", false
		}
		dir = parent
	}
}
