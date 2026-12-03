package cop

import (
	"path"
	"slices"
	"strings"
)

// CheckScope is a predicate over a Pass that decides whether a cop's Check
// function should run on the file. Returning false skips the file. Use it
// as the Scope of a [Func] (or, more generally, as the InScope hook of any
// [Scoped] cop).
//
// The package provides a small set of building blocks that compose with
// And, Or, and Not. Most cops need exactly one of OnlyFile, UnderDir, or
// InPathSegment; keep custom predicates rare so that scope rules stay
// declarative and skim-readable. OnlyModuleFile and UnderModuleDir are the
// counterparts of OnlyFile and UnderDir that are anchored at the module root,
// and InModulePackage selects whole packages there.
type CheckScope = func(*Pass) bool

// OnlyFile matches when the file under inspection has the given
// repository-relative path. See [Pass.FileMatches] for the matching rules.
//
//	Scope: cop.OnlyFile("pkg/runtime/event.go"),
func OnlyFile(repoRelPath string) CheckScope {
	return func(p *Pass) bool { return p.FileMatches(repoRelPath) }
}

// UnderDir matches when the file lives anywhere inside the given
// repository-relative directory. The directory matches at any depth of the
// filename, see [Pass.FileUnder]. Use [UnderModuleDir] to match one directory
// of a module.
//
//	Scope: cop.UnderDir("pkg/tui"),
func UnderDir(repoRelDir string) CheckScope {
	return func(p *Pass) bool { return p.FileUnder(repoRelDir) }
}

// OnlyModuleFile matches the file at the given slash-separated path, relative
// to the root of its module. Unlike [OnlyFile], it does not match a file with
// the same path deeper in the tree. A file outside a module never matches.
// See [Pass.ModuleRelPath].
//
//	Scope: cop.OnlyModuleFile("main.go"),
func OnlyModuleFile(moduleRelFile string) CheckScope {
	file := cleanModulePath(moduleRelFile)
	return func(p *Pass) bool {
		rel, ok := p.ModuleRelPath()
		return ok && rel == file
	}
}

// UnderModuleDir matches when the file lives inside the given slash-separated
// directory, relative to the root of its module. "." or "" is the whole
// module. Unlike [UnderDir], it does not match a directory with the same path
// deeper in the tree, and the result is the same wherever the runner starts.
// A file outside a module never matches. See [Pass.ModuleRelPath].
//
//	Scope: cop.UnderModuleDir("internal/api"),
func UnderModuleDir(moduleRelDir string) CheckScope {
	dir := cleanModulePath(moduleRelDir)
	return func(p *Pass) bool {
		rel, ok := p.ModuleRelPath()
		return ok && (dir == "." || strings.HasPrefix(rel, dir+"/"))
	}
}

// InModulePackage matches the files of the packages that one of the patterns
// selects. A pattern is a slash-separated directory, relative to the root of
// the module, written the way the go command writes them:
//
//   - "pkg/api" selects the package in that directory, and none below it;
//   - "pkg/api/..." selects that package and every package below it;
//   - "." selects the package at the module root, and "..." every package.
//
// Unlike [UnderModuleDir], a pattern without "..." leaves the packages below
// its directory alone. A file outside a module never matches. See
// [Pass.ModuleRelPath].
//
//	Scope: cop.InModulePackage("pkg/api", "internal/..."),
func InModulePackage(patterns ...string) CheckScope {
	var cleaned []string
	for _, pattern := range patterns {
		cleaned = append(cleaned, cleanModulePath(pattern))
	}
	return func(p *Pass) bool {
		rel, ok := p.ModuleRelPath()
		if !ok {
			return false
		}
		dir := path.Dir(rel)
		return slices.ContainsFunc(cleaned, func(pattern string) bool { return MatchPackage(pattern, dir) })
	}
}

// MatchPackage reports whether pattern selects the package in dir. Both are
// clean, slash-separated and relative to the module root, where "." is the
// root itself. See [InModulePackage] for the patterns.
func MatchPackage(pattern, dir string) bool {
	if pattern == "..." {
		return true
	}
	if base, ok := strings.CutSuffix(pattern, "/..."); ok {
		return dir == base || strings.HasPrefix(dir, base+"/")
	}
	return dir == pattern
}

// InPathSegment matches when parent appears in the file's path and the
// directory immediately following parent passes pred. A nil pred matches
// any segment, which is the common case ("anywhere under pkg/config/<X>/
// for any X").
//
//	Scope: cop.InPathSegment("pkg/config", nil),                    // any vN, latest, types, ...
//	Scope: cop.InPathSegment("pkg/config", func(s string) bool {    // only latest
//	    return s == "latest"
//	}),
func InPathSegment(parent string, pred func(segment string) bool) CheckScope {
	return func(p *Pass) bool {
		seg, ok := p.PathSegment(parent)
		if !ok {
			return false
		}
		return pred == nil || pred(seg)
	}
}

// NotBlackBoxTest matches files whose package is not "<dir>_test". It is
// the canonical way to exclude the external test package without writing
// a guard at the top of every Check function.
//
//	Scope: cop.And(cop.UnderDir("pkg/config"), cop.NotBlackBoxTest()),
func NotBlackBoxTest() CheckScope {
	return func(p *Pass) bool { return !p.IsBlackBoxTest() }
}

// And returns a CheckScope that matches when every scope matches. An empty
// And matches every file, which is consistent with the identity element
// of logical conjunction.
func And(scopes ...CheckScope) CheckScope {
	return func(p *Pass) bool {
		for _, s := range scopes {
			if !s(p) {
				return false
			}
		}
		return true
	}
}

// Or returns a CheckScope that matches when any scope matches. An empty
// Or matches no file, mirroring the identity element of logical
// disjunction.
func Or(scopes ...CheckScope) CheckScope {
	return func(p *Pass) bool {
		for _, s := range scopes {
			if s(p) {
				return true
			}
		}
		return false
	}
}

// Not negates a CheckScope.
func Not(s CheckScope) CheckScope {
	return func(p *Pass) bool { return !s(p) }
}
