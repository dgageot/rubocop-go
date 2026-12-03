package arch_test

import (
	"bytes"
	"encoding/json"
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
	c, err := arch.NewLayers(model())
	require.NoError(t, err)
	return c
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

func TestLayersLeaveAPackageWithoutALayerAlone(t *testing.T) {
	assert.Empty(t, check(t, "internal/x/x.go", importsStore), "its imports are not checked")
	assert.Empty(t, check(t, "pkg/runtime/run.go", "package runtime\n\nimport _ \"example.test/internal/x\"\n"), "importing it is allowed")
}

// A run on disk gives the cop every file: those of a nested module, which it
// leaves alone, and those that no platform builds, which it checks.
func TestLayersInARun(t *testing.T) {
	root := t.TempDir()
	for name, src := range map[string]string{
		"go.mod":                        "module example.test\n\ngo 1.22\n",
		"pkg/store/store.go":            "package store\n",
		"pkg/runtime/run.go":            importsStore,
		"pkg/runtime/run_nowhere.go":    "//go:build plan9 && windows\n\n" + importsStore,
		"pkg/runtime/run_test.go":       importsStore,
		"tools/lint/go.mod":             "module example.test/tools/lint\n\ngo 1.22\n",
		"tools/lint/pkg/runtime/run.go": importsStore,
	} {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(src), 0o644))
	}
	t.Chdir(root)

	var out bytes.Buffer
	r := runner.New([]cop.Cop{layers(t)}, config.DefaultConfig(), nil)
	r.Reporter = runner.NewJSONReporter(&out)
	count, err := r.Run([]string{"."})
	require.NoError(t, err)

	var report struct {
		Offenses []struct{ File string }
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &report))
	var files []string
	for _, o := range report.Offenses {
		files = append(files, filepath.ToSlash(o.File))
	}
	assert.Equal(t, []string{"pkg/runtime/run.go", "pkg/runtime/run_nowhere.go"}, files)
	assert.Equal(t, 2, count)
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
