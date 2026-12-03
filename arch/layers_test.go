package arch_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dgageot/rubocop-go/arch"
	"github.com/dgageot/rubocop-go/config"
	"github.com/dgageot/rubocop-go/cop"
	"github.com/dgageot/rubocop-go/coptest"
	"github.com/dgageot/rubocop-go/runner"
)

const module = "example.test"

// model layers a small module: commands at the top, a runtime and its storage
// below, and the types they share at the bottom. The storage also holds a
// cache inside the runtime's tree, and the types one package of that tree.
func model() arch.Model {
	return arch.Model{Module: module, Layers: []arch.Layer{
		{Name: "Commands", Patterns: []string{".", "cmd/..."}, Allows: []string{"Runtime", "Storage", "Types"}},
		{Name: "Runtime", Purpose: " Runs tasks. It must not know where they are stored.\n", Patterns: []string{"pkg/runtime/..."}, Allows: []string{"Types"}},
		{Name: "Storage", Patterns: []string{"pkg/store", "pkg/runtime/cache/..."}, Allows: []string{"Types"}},
		{Name: "Types", Patterns: []string{"pkg/runtime/types", "pkg/types/..."}},
	}}
}

func layers(t *testing.T) *cop.Func {
	t.Helper()
	return layersOf(t, model().Layers...)
}

// layersOf returns the cop that keeps the packages of module in layers.
func layersOf(t *testing.T, layers ...arch.Layer) *cop.Func {
	t.Helper()
	c, err := arch.NewLayers(arch.Model{Module: module, Layers: layers})
	require.NoError(t, err)
	return c
}

// storage is a layer that holds the store, and the packages that patterns select.
func storage(patterns ...string) arch.Layer {
	return arch.Layer{Name: "Storage", Patterns: append([]string{"pkg/store"}, patterns...)}
}

// check runs the layers of model on one file of its module.
func check(t *testing.T, filename, src string) []cop.Offense {
	t.Helper()
	return coptest.RunInModule(t, layers(t), module, filename, src)
}

func messages(offenses []cop.Offense) []string {
	var out []string
	for _, o := range offenses {
		out = append(out, o.Message)
	}
	return out
}

const importsStore = "package x\n\nimport _ \"example.test/pkg/store\"\n"

func TestLayersReportAForbiddenImport(t *testing.T) {
	offenses := check(t, "pkg/runtime/run.go", `package runtime

import (
	"fmt"

	"example.test/pkg/store"
)

var _ = fmt.Sprint(store.Default)
`)

	require.Len(t, offenses, 1)
	o := offenses[0]
	assert.Equal(t, "Architecture/Layers", o.CopName)
	assert.Equal(t, cop.Error, o.Severity)
	assert.Equal(t, `layer "Runtime" must not import layer "Storage" (example.test/pkg/store)`, o.Message)
	assert.Equal(t, "Runtime: Runs tasks. It must not know where they are stored.", o.Reason)
	assert.Equal(t, 6, o.Pos.Line)
	assert.Equal(t, 2, o.Pos.Column)
}

func TestLayersGiveNoReasonWithoutAPurpose(t *testing.T) {
	offenses := check(t, "pkg/types/ids/ids.go", importsStore)

	require.Len(t, offenses, 1)
	assert.Equal(t, `layer "Types" must not import layer "Storage" (example.test/pkg/store)`, offenses[0].Message)
	assert.Empty(t, offenses[0].Reason)
}

func TestLayersAllowTheirOwnLayerAndTheLayersTheyList(t *testing.T) {
	offenses := check(t, "pkg/runtime/run.go", `package runtime

import (
	_ "example.test/pkg/runtime/scheduler"
	_ "example.test/pkg/types"
	_ "example.test/pkg/types/ids"
)
`)

	assert.Empty(t, offenses)
}

func TestLayersLeaveOtherModulesAndTheStandardLibraryAlone(t *testing.T) {
	offenses := check(t, "pkg/runtime/run.go", `package runtime

import (
	_ "fmt"

	_ "example.testing/pkg/store"
	_ "other.test/pkg/store"
)
`)

	assert.Empty(t, offenses, "a module whose path starts like this one is still another module")
}

func TestLayersPreferAPackageOverATreeAndADeeperTreeOverAShallowerOne(t *testing.T) {
	importsRuntime := "package x\n\nimport _ \"example.test/pkg/runtime\"\n"

	assert.Equal(t,
		[]string{`layer "Types" must not import layer "Runtime" (example.test/pkg/runtime)`},
		messages(check(t, "pkg/runtime/types/types.go", importsRuntime)),
		"the package itself is in Types",
	)
	assert.Empty(t, check(t, "pkg/runtime/types/codec/codec.go", importsRuntime), "the packages below it stay in Runtime")
	assert.Equal(t,
		[]string{`layer "Storage" must not import layer "Runtime" (example.test/pkg/runtime)`},
		messages(check(t, "pkg/runtime/cache/lru/lru.go", importsRuntime)),
		"the cache tree is deeper than the runtime tree",
	)
}

func TestLayerOf(t *testing.T) {
	for dir, want := range map[string]string{
		".":                       "Commands",
		"cmd/tool/sub":            "Commands",
		"pkg/runtime":             "Runtime",
		"pkg/runtime/types":       "Types",
		"pkg/runtime/types/codec": "Runtime",
		"pkg/runtime/cache/lru":   "Storage",
		"pkg/store":               "Storage",
	} {
		layer, ok := model().LayerOf(dir)
		assert.True(t, ok, dir)
		assert.Equal(t, want, layer.Name, dir)
	}
}

func TestLayerOfAPackageThatNoLayerSelects(t *testing.T) {
	_, ok := model().LayerOf("pkg/store/sql")
	assert.False(t, ok, "pkg/store selects that package alone")
}

func TestLayersHoldTheRootPackage(t *testing.T) {
	assert.Empty(t, check(t, "main.go", importsStore))
	assert.Equal(t,
		[]string{`layer "Runtime" must not import layer "Commands" (example.test)`},
		messages(check(t, "pkg/runtime/run.go", "package runtime\n\nimport _ \"example.test\"\n")),
	)
}

func TestLayersCatchEveryOtherPackage(t *testing.T) {
	c, err := arch.NewLayers(arch.Model{Module: module, Layers: []arch.Layer{
		{Name: "Core", Patterns: []string{"core/..."}},
		{Name: "Tools", Patterns: []string{"..."}, Allows: []string{"Core"}},
	}})
	require.NoError(t, err)

	assert.Empty(t, coptest.RunInModule(t, c, module, "scripts/gen/main.go", "package main\n\nimport _ \"example.test/core\"\n"))
	assert.Equal(t,
		[]string{`layer "Core" must not import layer "Tools" (example.test/scripts/gen)`},
		messages(coptest.RunInModule(t, c, module, "core/core.go", "package core\n\nimport _ \"example.test/scripts/gen\"\n")),
	)
}

func TestLayersLeaveTestFilesAlone(t *testing.T) {
	assert.Empty(t, check(t, "pkg/runtime/run_test.go", importsStore))
}

func TestLayersLeaveTheFilesOfAnotherModuleAlone(t *testing.T) {
	assert.Empty(t, coptest.RunInModule(t, layers(t), "other.test", "pkg/runtime/run.go", importsStore))
}

func TestLayersLeaveAFileOutsideAModuleAlone(t *testing.T) {
	assert.Empty(t, coptest.RunNamed(t, layers(t), "pkg/runtime/run.go", importsStore))
}

const inNoLayer = "package example.test/internal/x is in no layer: add it to a layer of the model"

func TestLayersReportAPackageInNoLayer(t *testing.T) {
	offenses := check(t, "internal/x/x.go", importsStore)

	require.Len(t, offenses, 1, "its imports are not checked")
	assert.Equal(t, inNoLayer, offenses[0].Message)
	assert.Equal(t, 1, offenses[0].Pos.Line)
	assert.Equal(t, 9, offenses[0].Pos.Column)
}

func TestLayersAllowTheImportOfAPackageInNoLayer(t *testing.T) {
	assert.Empty(t, check(t, "pkg/runtime/run.go", "package runtime\n\nimport _ \"example.test/internal/x\"\n"))
}

// The files of a package are many, and the cop reports the package once: in
// the first file that it checks. A directory of tests needs no layer.
func TestLayersReportAPackageInNoLayerOnce(t *testing.T) {
	newModule(t, map[string]string{
		"pkg/store/store.go":       "package store\n",
		"internal/x/a_test.go":     "package x\n",
		"internal/x/b.go":          "package x\n",
		"internal/x/c.go":          "package x\n",
		"internal/tests/t_test.go": "package tests\n",
	})

	got := run(t, layersOf(t, storage()), ".")

	assert.Equal(t, []string{"internal/x/b.go: " + inNoLayer}, got)
}

// newModule writes files to a module on disk, and makes its root the working
// directory.
func newModule(t *testing.T, files map[string]string) {
	t.Helper()
	root := t.TempDir()
	files["go.mod"] = "module example.test\n\ngo 1.22\n"
	for name, src := range files {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(src), 0o644))
	}
	t.Chdir(root)
}

// run runs c on paths, and returns "<file>: <message>" for each offense.
func run(t *testing.T, c cop.Cop, paths ...string) []string {
	t.Helper()
	var out bytes.Buffer
	r := runner.New([]cop.Cop{c}, config.DefaultConfig(), nil)
	r.Reporter = runner.NewJSONReporter(&out)
	count, err := r.Run(paths)
	require.NoError(t, err)

	var report struct {
		Offenses []struct{ File, Message string }
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &report))
	require.Len(t, report.Offenses, count)
	var reported []string
	for _, o := range report.Offenses {
		reported = append(reported, filepath.ToSlash(o.File)+": "+o.Message)
	}
	return reported
}

// A run on disk gives the cop every file: those of a nested module, which it
// leaves alone, and those that no platform builds, which it checks.
func TestLayersInARun(t *testing.T) {
	newModule(t, map[string]string{
		"pkg/store/store.go":            "package store\n",
		"pkg/runtime/run.go":            importsStore,
		"pkg/runtime/run_nowhere.go":    "//go:build plan9 && windows\n\n" + importsStore,
		"pkg/runtime/run_test.go":       importsStore,
		"tools/lint/go.mod":             "module example.test/tools/lint\n\ngo 1.22\n",
		"tools/lint/pkg/runtime/run.go": importsStore,
	})

	got := run(t, layersOf(t, arch.Layer{Name: "Runtime", Patterns: []string{"pkg/runtime/..."}}, storage()), ".")

	const forbidden = `: layer "Runtime" must not import layer "Storage" (example.test/pkg/store)`
	assert.Equal(t, []string{"pkg/runtime/run.go" + forbidden, "pkg/runtime/run_nowhere.go" + forbidden}, got)
}

// dead is what the cop says, in the go.mod at file, of a pattern of storage
// that selects no package.
func dead(file, pattern string) string {
	return fmt.Sprintf("%s: pattern %q of layer \"Storage\" selects no package: remove it from the model", file, pattern)
}

// A pattern selects a package when the runner can find a Go file of the
// module in a directory that the pattern names. A test file is one.
func TestLayersReportThePatternsThatSelectNoPackage(t *testing.T) {
	newModule(t, map[string]string{
		"pkg/store/store.go":        "package store\n",
		"pkg/tests/e2e/e2e_test.go": "package e2e\n",
		"docs/index.md":             "# Docs\n",
		"fixtures/testdata/f.go":    "package f\n",
		"tools/lint/go.mod":         "module example.test/tools/lint\n\ngo 1.22\n",
		"tools/lint/cmd/main.go":    "package main\n",
	})

	got := run(t, layersOf(t, storage(
		"pkg/tests/...", "pkg", "pkg/gone", "pkg/gone/...", "docs/...", "fixtures/...", "tools/...", "tools/lint/cmd",
	)), ".")

	assert.Equal(t, []string{
		dead("go.mod", "pkg"),
		dead("go.mod", "pkg/gone"),
		dead("go.mod", "pkg/gone/..."),
		dead("go.mod", "docs/..."),
		dead("go.mod", "fixtures/..."),
		dead("go.mod", "tools/..."),
		dead("go.mod", "tools/lint/cmd"),
	}, got)
}

// The cop looks for the packages on disk. A run on a part of the module, from
// any directory, reports the patterns that a run on all of it reports.
func TestLayersJudgeAPatternByTheModuleNotByTheRun(t *testing.T) {
	newModule(t, map[string]string{
		"pkg/store/store.go": "package store\n",
		"pkg/cache/cache.go": "package cache\n",
	})
	t.Chdir("pkg")

	got := run(t, layersOf(t, storage("pkg/cache", "pkg/gone")), "store")

	assert.Equal(t, []string{dead("../go.mod", "pkg/gone")}, got)
}

func TestLayersJudgeEachCopyOfTheModuleInARun(t *testing.T) {
	newModule(t, map[string]string{
		"pkg/store/store.go":      "package store\n",
		"pkg/cache/cache.go":      "package cache\n",
		"copy/go.mod":             "module example.test\n\ngo 1.22\n",
		"copy/pkg/store/store.go": "package store\n",
	})

	got := run(t, layersOf(t, storage("pkg/cache")), ".")

	assert.Equal(t, []string{dead("copy/go.mod", "pkg/cache")}, got)
}

func TestLayersForgetTheModuleOfAnEarlierRun(t *testing.T) {
	newModule(t, map[string]string{
		"pkg/store/store.go": "package store\n",
		"other/go.mod":       "module other.test\n\ngo 1.22\n",
		"other/other.go":     "package other\n",
	})
	c := layersOf(t, storage("pkg/gone"))

	assert.Equal(t, []string{dead("go.mod", "pkg/gone")}, run(t, c, "."))
	assert.Empty(t, run(t, c, "other"), "this run checks no file of the module")
}

func TestNewLayersRejectsAnInvalidModel(t *testing.T) {
	valid := []arch.Layer{{Name: "Core", Patterns: []string{"core/..."}}}
	holding := func(pattern string) arch.Model {
		return arch.Model{Module: module, Layers: []arch.Layer{{Name: "Core", Patterns: []string{pattern}}}}
	}
	allowing := func(allows ...string) arch.Model {
		return arch.Model{Module: module, Layers: []arch.Layer{{Name: "Core", Allows: allows}, {Name: "Tools"}}}
	}

	for _, tc := range []struct {
		name  string
		model arch.Model
		want  string
	}{
		{"no module", arch.Model{Layers: valid}, "names no module"},
		{"no layer", arch.Model{Module: module}, "has no layer"},
		{"layer without a name", arch.Model{Module: module, Layers: []arch.Layer{{}}}, `layer name ""`},
		{"layer name used twice", arch.Model{Module: module, Layers: []arch.Layer{{Name: "Core"}, {Name: "Core"}}}, `layer name "Core"`},
		{"pattern above the module", holding("../core"), `invalid package pattern "../core"`},
		{"rooted pattern", holding("/core"), `invalid package pattern "/core"`},
		{"unclean pattern", holding("core/"), `invalid package pattern "core/"`},
		{"tree inside a pattern", holding("core/.../db"), `invalid package pattern "core/.../db"`},
		{"go command spelling of every package", holding("./..."), `invalid package pattern "./..."`},
		{"wildcard", holding("core/*"), `invalid package pattern "core/*"`},
		{
			"pattern held by two layers",
			arch.Model{Module: module, Layers: []arch.Layer{{Name: "Core", Patterns: []string{"core"}}, {Name: "Tools", Patterns: []string{"core"}}}},
			`layers "Core" and "Tools" both hold package pattern "core"`,
		},
		{"unknown allowed layer", allowing("Missing"), `layer "Core": unknown, repeated or own layer "Missing"`},
		{"layer allowing itself", allowing("Core"), `layer "Core": unknown, repeated or own layer "Core"`},
		{"layer allowed twice", allowing("Tools", "Tools"), `layer "Core": unknown, repeated or own layer "Tools"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := arch.NewLayers(tc.model)
			require.ErrorContains(t, err, tc.want)
			assert.Nil(t, c)
		})
	}
}

func TestModelDecodesFromJSON(t *testing.T) {
	var m arch.Model
	require.NoError(t, json.Unmarshal([]byte(`{
		"module": "example.test",
		"layers": [
			{"name": "Runtime", "purpose": "Runs tasks.", "patterns": ["pkg/runtime/..."], "allows": ["Storage"]},
			{"name": "Storage", "patterns": ["pkg/store"], "allows": []}
		]
	}`), &m))

	assert.Equal(t, arch.Model{Module: module, Layers: []arch.Layer{
		{Name: "Runtime", Purpose: "Runs tasks.", Patterns: []string{"pkg/runtime/..."}, Allows: []string{"Storage"}},
		{Name: "Storage", Patterns: []string{"pkg/store"}, Allows: []string{}},
	}}, m)
	_, err := arch.NewLayers(m)
	require.NoError(t, err)
}
