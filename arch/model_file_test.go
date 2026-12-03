package arch_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dgageot/rubocop-go/arch"
)

// fileModel is the model that the YAML and JSON files of these tests hold.
func fileModel() arch.Model {
	return arch.Model{Module: module, Layers: []arch.Layer{
		{Name: "Commands", Purpose: "The programs that users run.", Patterns: []string{"cmd/..."}, Allows: []string{"Runtime"}},
		{Name: "Runtime", Patterns: []string{"pkg/runtime/..."}},
	}}
}

func writeModel(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

func TestLoadModelFromYAML(t *testing.T) {
	m, err := arch.LoadModel(writeModel(t, "layers.yml", `module: example.test
layers:
  - name: Commands
    purpose: The programs that users run.
    patterns: [cmd/...]
    allows: [Runtime]
  - name: Runtime
    patterns:
      - pkg/runtime/...
`))

	require.NoError(t, err)
	assert.Equal(t, fileModel(), m)
}

func TestLoadModelFromJSON(t *testing.T) {
	m, err := arch.LoadModel(writeModel(t, "layers.json", `{
	"module": "example.test",
	"layers": [
		{"name": "Commands", "purpose": "The programs that users run.", "patterns": ["cmd/..."], "allows": ["Runtime"]},
		{"name": "Runtime", "patterns": ["pkg/runtime/..."]}
	]
}`))

	require.NoError(t, err)
	assert.Equal(t, fileModel(), m)
}

func TestLoadModelRejectsAFileThatItCannotTrust(t *testing.T) {
	for _, tc := range []struct {
		name, file, content, want string
	}{
		{
			"misspelled key in YAML", "layers.yml",
			"module: example.test\nlayers:\n  - name: Core\n    pattern: [core/...]\n",
			"field pattern not found",
		},
		{
			"misspelled key in JSON", "layers.json",
			`{"module": "example.test", "layers": [{"name": "Core", "pattern": ["core/..."]}]}`,
			`unknown field "pattern"`,
		},
		{"model that names no module", "layers.yml", "layers:\n  - name: Core\n", "the model names no module"},
		{"layer that allows an unknown one", "layers.yml", "module: example.test\nlayers:\n  - name: Core\n    allows: [Tools]\n", `own layer "Tools"`},
		{"empty file", "layers.yml", "", "EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeModel(t, tc.file, tc.content)

			_, err := arch.LoadModel(path)

			require.ErrorContains(t, err, "arch: invalid model "+path+": ")
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestLoadModelReportsAFileThatItCannotRead(t *testing.T) {
	_, err := arch.LoadModel(filepath.Join(t.TempDir(), "missing.yml"))

	require.ErrorContains(t, err, "arch: reading the model: ")
	assert.ErrorIs(t, err, os.ErrNotExist)
}
