# rubocop-go

A Go source code analyzer inspired by [RuboCop](https://rubocop.org/). The goal is to make it as easy as possible to implement custom checks (called "cops") for Go codebases.

## How it works

A cop is a piece of metadata (name, description, severity), an optional file
scope, and a function that inspects a Go file and reports offenses. The
recommended way to assemble one is `cop.New`:

```go
var LintOsExit = cop.New(cop.Meta{
    Name:        "Lint/OsExit",
    Description: "Avoid os.Exit outside of main()",
    Severity:    cop.Warning,
}, func(p *cop.Pass) {
    p.ForEachFunc(func(fn *ast.FuncDecl) {
        // ... inspect and report ...
    })
})
```

## Built-in cops

The bundled CLI runs these five file cops and the whole-program cop below by
default. `cops.All()` and `cops.AllProgram()` return the same default cops.

| Cop | Description |
|-----|-------------|
| `Lint/OsExit` | Detects direct calls to `os.Exit` |
| `Lint/FmtPrint` | Detects direct calls to `fmt.Print*` |
| `Lint/CloneCompleteness` | Checks that clone methods copy all fields |
| `Style/ErrorNaming` | Enforces error variable naming conventions |
| `Style/EmptyFunc` | Detects empty function bodies |

### Shared opt-in cops

42 additional cops cover context usage, logging, library output, errors,
constructor lifecycles, stream synchronization, channel safety, and Go
modernization.
They are deliberately **not** included in `All()` or `AllProgram()`, and the
CLI does not run them by default.
Select them by name in [`.rubocop-go.yml`](#configuration), or use their named
constructors in an embedded runner.
See the [shared cop catalog](docs/shared-cops.md) for brief descriptions,
examples, minimum Go versions, and limitations.

### Whole-program cops

These run once over the entire loaded program rather than once per file,
so they can answer inter-procedural, cross-package questions:

| Cop | Description |
|-----|-------------|
| `Lint/ContextConnectivity` | Proves every `context.Context` derives from the program's root context |

### Architecture cop

| Cop | Description |
|-----|-------------|
| `Architecture/Layers` | Keeps the packages of a module in the layers of a model |

The CLI runs it only when `.rubocop-go.yml` enables it and names its model. See
[checking the layers of a module](#checking-the-layers-of-a-module).

## Usage

```sh
# Analyze current directory
go run . .

# Analyze specific paths
go run . ./pkg ./cmd
```

## Development checks

CI runs `go test ./...` and uses rubocop-go to lint its own code. The repository's
`.rubocop-go.yml` enables all 42 shared rules alongside the default cops.
Run the same self-check from the repository root:

```sh
go run . "$PWD"/*.go \
  "$PWD"/{arch,config,cop,cops,coptest,prog,runner} \
  "$PWD"/examples/{clean,embed}
```

The self-check excludes `examples/violations`, which deliberately demonstrates
bad code. Absolute paths also ensure the program loader resolves local packages.
Rules requiring a newer Go version than the target module remain skipped.
CI fails if whole-program analysis cannot run, rather than accepting a partial
self-check.

## Configuration

The CLI reads `.rubocop-go.yml` from the current directory. Without this file,
the CLI runs the six default cops.

The `cops` map accepts the name of every shipped cop. Each entry can set these
keys:

- `enabled`: `true` runs the cop, and `false` disables it.
- `severity`: `convention`, `warning`, or `error` replaces the reported
  severity. The CLI ignores other values.
- `exclude`: a list of path patterns. The cop does not report offenses in the
  files that match. See [excluding paths](#excluding-paths).
- `model`: the file that holds the model of `Architecture/Layers`. The other
  cops ignore it. See
  [checking the layers of a module](#checking-the-layers-of-a-module).

```yaml
cops:
  Lint/OsExit:
    severity: error   # Default cop with a severity override
  Style/EmptyFunc:
    enabled: false    # Disabled default cop
  Lint/WrapErrors:
    enabled: true     # Selected shared opt-in cop
```

Set `default_cops: false` to make the `cops` map an allowlist. The CLI then runs
only the cops that have `enabled: true`:

```yaml
default_cops: false

cops:
  Lint/NoStdoutInLibraries:
    enabled: true
  Lint/NoFatalOutsideMain:
    enabled: true
  Lint/OsExit:
    enabled: true
    severity: error
```

The CLI applies these rules to each shipped cop, in this order:

1. An explicit `enabled` value wins.
2. Otherwise, `default_cops: false` disables the cop.
3. Otherwise, the cop runs only if it is a default cop.

An omitted `default_cops` value behaves like `true`. This value keeps the six
default cops. It does not enable the shared opt-in cops. An entry without
`enabled`, such as a severity-only entry, does not select an opt-in cop. An
allowlist without enabled cops runs zero cops.

| Configuration | Cops that the CLI runs |
| --- | --- |
| No file, an empty file, or `default_cops: true` | The six default cops |
| A default cop with `enabled: false` | The other default cops |
| An opt-in cop with `enabled: true` | The default cops and that cop |
| An opt-in cop with only `severity` | The default cops |
| `default_cops: false` | Only the cops with `enabled: true` |

The CLI ignores names that are not shipped cops, as earlier versions did. Names
are case-sensitive, so `lint/osexit` is also an unknown name. An entry with an
unknown name does not select or disable a cop, and it does not change a
severity. The CLI does not report unknown names, and they do not change the
exit status. With `default_cops: false`, a file that contains only unknown
names runs zero cops.

Because of this behavior, one file can also configure cops that only a custom
embedded runner supplies. The tradeoff is that the CLI does not find typos. An
entry with a misspelled name has no effect. It does not disable, select, or
change the severity of the intended cop. Copy names from the
[built-in cops](#built-in-cops) table or the
[shared cop catalog](docs/shared-cops.md). The first output line,
`Inspecting Go files with N cop(s)`, shows the number of cops that the CLI
runs.

The CLI exits with status 1 for invalid YAML or a value of the wrong type,
also in an entry with an unknown name. As before, it exits with status 1 when
the analysis finds offenses.

The configuration cannot pass constructor options such as `cop.WithScope`. Use
[path exclusions](#excluding-paths), `//rubocop:disable` comments, or an
embedded runner with named constructors.

### Excluding paths

Add an `exclude` list to a cop entry to stop that cop in some files. The list
applies only to the named cop. Other cops still inspect and report those files.

```yaml
cops:
  Lint/OsExit:
    exclude:
      - cmd/             # Every file below cmd
      - "**/*_test.go"   # Test files at any depth
  Lint/WrapErrors:
    enabled: true
    exclude:
      - internal/legacy/errors.go
```

An `exclude` list does not enable a cop. In this example, `Lint/OsExit` runs
because it is a default cop. `Lint/WrapErrors` runs because of `enabled: true`.

Patterns are relative to the directory that contains `.rubocop-go.yml`. For the
CLI, this is the current directory. Patterns use `/` as the separator on every
platform. In YAML, quote a pattern that starts with `*` or `[`.

| Pattern | Matches |
| --- | --- |
| `main.go` | The file `main.go` beside the configuration file |
| `cmd` or `cmd/` | Every file below the `cmd` directory |
| `*.go` | Each `.go` file beside the configuration file, and every file below a directory there with a `.go` name, such as `pkg.go/child.go`. Not `pkg/a.go` |
| `**/*_test.go` | Test files at any depth, also beside the configuration file |
| `internal/*/gen/` | Every file below `gen` in each direct subdirectory of `internal` |
| `pkg/**/zz_generated.go` | Each `zz_generated.go` file in `pkg` or below it |

The pattern rules are:

- Each component matches one path element. `*`, `?`, and character classes
  such as `[a-z]` follow Go's [`path.Match`](https://pkg.go.dev/path#Match).
- A `**` component matches zero or more path elements. `**` must be a complete
  component.
- A pattern that matches a directory also matches every file below it. This
  rule also applies to wildcards. For example, `*.go` matches the directory
  `pkg.go`, so it also matches `pkg.go/child.go`. A trailing `/` makes the
  pattern match only directories.
- Patterns are anchored at the configuration directory. `*.go` matches `a.go`,
  but not `pkg/a.go`.
- Matching is case-sensitive and lexical. It does not read the file system or
  resolve symbolic links. Files outside the configuration directory never
  match.

The CLI checks every pattern before it inspects files. It exits with status 1
for an invalid pattern, also in an entry with an unknown name or with
`enabled: false`. These patterns are invalid: an empty pattern, an absolute
path, a `..` component, a backslash, `**` in a longer component such as
`**.go`, `.` alone, and invalid `path.Match` syntax. Brace expansion, negation,
and regular expressions are not available.

The runner applies exclusions as follows:

- A file cop does not check a file that its patterns match.
- The runner still parses, loads, and type-checks the excluded files. Other
  files keep the type information and cross-file facts that come from them.
- Whole-program cops still analyze the complete program. The runner removes
  each offense that a cop reports in a file that its patterns match. This
  also applies when a file cop reports an offense in a file other than the
  checked file.
- The runner keeps offenses that have no filename.
- A `//line` directive changes the filename of the offenses after it. The
  patterns match that reported filename, as `//rubocop:disable` comments do.
- Severities, `//rubocop:disable` comments, and exit statuses work as before.
  The progress output, the offense list, and the offense count contain only
  the reported offenses.

Path exclusions do not select files by package name. For example, they cannot
exempt all `package main` files. Earlier versions ignored an `exclude` key. A
configuration file that contains one now applies its patterns, and an invalid
pattern stops the CLI.

## Checking the layers of a module

`Architecture/Layers` keeps the packages of a module in their layers. A model
names the layers, the packages that each layer holds, and the layers that each
layer may import. The cop reports the imports that the model does not allow.

```yaml
# architecture.yml
module: example.com/project
layers:
  - name: Commands
    purpose: The programs that users run. They hold no logic of their own.
    patterns: [cmd/...]
    allows: [Runtime, Storage]
  - name: Runtime
    purpose: Runs tasks. It must not know where they are stored.
    patterns: [pkg/runtime/...]
  - name: Storage
    patterns: [pkg/store, pkg/runtime/cache/...]
```

The cop is not a default cop, and it needs a model. Enable it and name the
model in `.rubocop-go.yml`:

```yaml
cops:
  Architecture/Layers:
    enabled: true
    model: architecture.yml
```

A relative `model` path starts at the directory of `.rubocop-go.yml`. The file
is YAML, or JSON when its name ends in `.json`. Both formats use the same keys.
A `model` without `enabled: true` has no effect.

The CLI exits with status 1, before it inspects files, when:

- the entry has `enabled: true` and no `model`;
- it cannot read the file;
- the file has a key that the cop does not know, so that a misspelled key
  cannot drop a rule;
- the model is invalid.

### The model

| Key | Meaning |
| --- | --- |
| `module` | The import path of the module that the layers describe. The cop checks the files of this module only |
| `layers` | The layers. Their order has no meaning |
| `name` | The name of the layer. Each layer has its own |
| `purpose` | What the layer is for, and what it must not know. The cop gives it as the reason of the imports that it forbids to the layer |
| `patterns` | The packages of the layer |
| `allows` | The other layers that the layer may import |

`module`, `layers` and the `name` of each layer are required.

A layer may always import itself. It may import no other layer than the ones
that it allows. The rule is not transitive: a layer that allows `Runtime` does
not get the layers that `Runtime` allows.

A pattern is a directory, relative to the root of the module and written the
way the `go` command writes it:

| Pattern | Selects |
| --- | --- |
| `pkg/api` | The package in that directory, and none below it |
| `pkg/api/...` | That package and every package below it |
| `.` | The package at the root of the module |
| `...` | Every package of the module |

When the patterns of several layers select a package, the directory of the
package wins over a tree, and a deeper tree wins over a shallower one. In the
model above, `pkg/runtime/cache` and the packages below it are in `Storage`,
and the other packages below `pkg/runtime` are in `Runtime`. A layer with the
pattern `...` holds every package that no other pattern selects.

A model is invalid when:

- it names no module or no layer;
- a layer has no name, or the name of another layer;
- a pattern appears twice, or is not a clean path of the forms above: no
  `./`, no trailing `/`, no `..` and no wildcard;
- a layer allows itself, an unknown layer, or the same layer twice.

### What the cop reports

The cop reports an import of a layer that the layer of the importing package
does not allow. It gives the purpose of that layer as the reason:

```text
pkg/runtime/run.go:6:2: E: Architecture/Layers: layer "Runtime" must not import layer "Storage" (example.com/project/pkg/store)
    Runtime: Runs tasks. It must not know where they are stored.
```

A package that no layer selects escapes the rules: the cop cannot check its
imports, and every layer may import it. The cop reports such a package once,
in the first of its files that is not a test:

```text
internal/x/x.go:1:9: E: Architecture/Layers: package example.com/project/internal/x is in no layer: add it to a layer of the model
```

A pattern that selects no package does nothing, and often names a package that
has moved. The cop reports it once the run has checked its last file, against
the `go.mod` of the module:

```text
go.mod:0:0: E: Architecture/Layers: pattern "pkg/runtime/cache/..." of layer "Storage" selects no package: remove it from the model
```

A pattern selects a package when a directory that it names holds a Go file. A
test file is one. The cop looks for that file on disk, where the runner finds
files: not in a nested module, and not below a directory named `vendor` or
`testdata`, or whose name starts with a dot. A run on a part of the module
therefore reports the same patterns as a run on all of it.

The cop leaves alone:

- test files, which may import any layer, and the directories that hold only
  test files;
- the files of every other module, also of a module nested in this one;
- the imports of other modules and of the standard library.

The cop reads imports only. It needs no type information, it works on code
that does not compile, and it checks the files of every platform and build
tag.

`severity`, `exclude` and `//rubocop:disable Architecture/Layers` comments work
as they do for the other cops.

### In an embedded runner

`arch.NewLayers` returns the cop for a model. `arch.LoadModel` reads a model
from a file. A program can also build an `arch.Model` value.

```go
model, err := arch.LoadModel("architecture.yml")
if err != nil {
    return err
}
layers, err := arch.NewLayers(model)
if err != nil {
    return err
}
r := runner.New(append(mine, layers), cfg, os.Stdout)
```

`Config.ModelFile(arch.LayersName)` returns the file that a configuration
names in its `model` key. As for `exclude` lists, only `config.Load` reads that
key. `Model.LayerOf(dir)` returns the layer that holds the package in a
directory of the module.

To adopt the cop in a module that already breaks its model, record the
existing offenses in a
[baseline](#tolerating-known-offenses-with-a-baseline).

## Writing a custom cop

There are two ways to ship a cop, depending on whether you want to use
rubocop-go as a CLI or embed it in your own program.

### As a library (recommended for project-specific cops)

Assemble your own slice of cops and pass them to `runner.New`. No globals,
no init order:

```go
package main

import (
    "go/ast"
    "os"

    "github.com/dgageot/rubocop-go/config"
    "github.com/dgageot/rubocop-go/cop"
    "github.com/dgageot/rubocop-go/cops"
    "github.com/dgageot/rubocop-go/runner"
)

var MyCop = cop.New(cop.Meta{
    Name:        "Style/MyCop",
    Description: "Checks something useful",
    Severity:    cop.Convention,
}, func(p *cop.Pass) {
    // Inspect p.File and call p.Report(node, message) or p.Reportf(node, format, args...) on offenses.
})

func main() {
    mine := []cop.Cop{
        cops.NewLintOsExit(),
        MyCop,
    }

    r := runner.New(mine, config.DefaultConfig(), os.Stdout)
    count, _ := r.Run([]string{"."})
    if count > 0 {
        os.Exit(1)
    }
}
```

See `examples/embed` for a runnable version of this pattern.

### Configuration in embedded runners

`runner.New` and `WithProgramCops` filter the cops that you supply with
`Config.IsEnabled`. The runner does not use the CLI catalog. It accepts any cop
name, and it ignores configured names that do not match a supplied cop. A
supplied cop runs unless the configuration disables it. With
`default_cops: false`, only supplied cops with `enabled: true` run.
`config.DefaultConfig()` and a zero-value `config.Config` run every supplied
cop.

To select shipped cops the way the CLI does, use `cops.Catalog()` with
`Config.IsEnabledWithDefault`. Then append your own cops:

```go
var files []cop.Cop
var programs []prog.Cop
for _, e := range cops.Catalog() {
    if !cfg.IsEnabledWithDefault(e.Name, e.Default) {
        continue
    }
    if e.File != nil {
        files = append(files, e.File())
    } else {
        programs = append(programs, e.Program())
    }
}
files = append(files, MyCop)
r := runner.New(files, cfg, os.Stdout).WithProgramCops(programs)
```

Catalog constructors take no options. Call a named constructor to add options
such as `cop.WithScope`.

`Runner.Run` applies the `exclude` lists that `config.Load` read, also for
custom cop names. The patterns are relative to the directory of the loaded
file. `config.Load` returns an error for an invalid pattern. `Run` resolves
relative filenames from the working directory when it starts.
`Config.Exclusions` and `Exclusions.Excludes` provide the same matching to
custom runners.

Only `config.Load` reads `exclude` lists. `Config` keeps them in an unexported
field, and `CopConfig` has no `Exclude` field. A configuration that you create
in Go, such as `config.DefaultConfig()` or a `config.Config` literal, has no
exclusions. A YAML decoder that fills a `config.Config` directly ignores
`exclude`, and a YAML encoder does not write it. To apply exclusions in an
embedded runner, read the file with `config.Load`. A copy of a loaded `Config`
keeps its exclusions. Changes to its `Cops` map do not add or remove them.

`Config` now has unexported fields, so positional `Config` literals no longer
compile. Use field names in `Config` literals. `CopConfig` keeps its two
fields. Its positional literals, `==` comparisons, and map keys work as before.

### Tolerating known offenses with a baseline

A baseline lets a cop guard a code base before its existing offenses are
fixed. It is a YAML file that records these offenses. A run tolerates them and
reports every other one. The bundled CLI does not read a baseline.

```go
r := runner.New(mine, cfg, os.Stdout).WithBaseline("rubocop-baseline.yml")

// Once: record the offenses that exist today.
count, err := r.UpdateBaseline([]string{"."})

// In CI: report the others.
count, err = r.Run([]string{"."})
```

`UpdateBaseline` replaces the file with the offenses that its run finds:

```yaml
# Offenses that predate the cops reporting them. A run tolerates each offense
# listed here, on any line of its file, and reports every other one. It also
# reports an entry that matches no offense: fix an offense, delete its entry.
Architecture/Layers:
  internal/x/x.go:
    - 'package example.com/project/internal/x is in no layer: add it to a layer of the model'
  pkg/runtime/run.go:
    - layer "Runtime" must not import layer "Storage" (example.com/project/pkg/store)
```

- An entry names a cop, a file and a message. It tolerates one offense of that
  cop with that message in that file, on any line. Code that moves in its file
  keeps its entry. Two offenses with the same message need two entries.
- Files are relative to the directory of the baseline. A baseline never
  tolerates an offense without a filename, or in a file outside that
  directory. `UpdateBaseline` reports these offenses and returns their count.
- A relative baseline path starts at the working directory when the run
  starts. A baseline that does not exist tolerates nothing.
- `Run` reports an entry that tolerated nothing as a `Baseline/StaleEntry`
  warning, so that a baseline only shrinks. It does so for the entries that
  the run could have matched: those of a cop that ran, in a file that the run
  inspected or that no longer exists. A run on a part of the code leaves the
  other entries alone.
- A run inspects Go files only. An entry in another file, such as the `go.mod`
  of a pattern that `Architecture/Layers` reports, is never stale while that
  file exists. Remove such an entry by hand.
- `UpdateBaseline` keeps no entry of the previous file. Give it the paths and
  the cops of the runs that read the baseline.

### Selecting execution modes

Keep file and whole-program cops in explicitly typed lists. Program cops share
one loaded program, and test-aware adapters share its lazy test-package cache:

```go
files := []cop.Cop{
    cops.NewLintSlogContextual(),
    runner.WithDirectoryTypes(cops.NewLintConstructorCommandExecFile()),
}
programs := []prog.Cop{
    prog.FromFileWithTests(cops.NewLintSlicesCloneFile()),
    cops.NewLintContextConnectivity(),
}
r := runner.New(files, config.DefaultConfig(), os.Stdout).WithProgramCops(programs)
```

`prog.FromFile` uses the production program's resolved files.
`prog.FromFileWithTests` includes internal/external tests and partially typed
packages, visiting the first in-scope variant of each physical filename. It is
not a replacement for modernization cops that require agreement across all
healthy variants.

`runner.WithDirectoryTypes` is a best-effort adapter for checks that must also
see inactive files. It checks all same-package Go siblings, including tests and
conflicting platform files, using the standard importer. It supplies partial
`Types`, `Defs`, and `Uses` information, not module-aware imports or a module Go
version. Use the normal runner or program adapters for checks requiring those.

File cops can define a pure `Candidate func(*ast.File) bool` prefilter, or use
`cop.WithCandidate`. Returning false must guarantee the full check cannot report
an offense. It runs before the check and directory preparation, independently
of policy `Scope`. It does not skip the normal runner's package loading.
The shared constructor-command and slog cops provide their own prefilters.

### Sharing production and test analysis

For read-only program cops that inspect both production and tests, opt into a
single type-checked snapshot:

```go
r := runner.New(files, config.DefaultConfig(), os.Stdout).
    WithProgramCops(programs).
    WithSharedProgramLoad()
```

Sharing is best-effort: discovery or combined-load failures retain the default
production load and lazy test loading. Otherwise the loader discovers production
roots, then type-checks their directories with
tests once. Production SSA excludes test variants; `PackagesWithTests` reuses
the loaded test view. File cops still run first with their existing all-files
and import-resolution behavior, including inactive files. This does not cache
results across runs or run cops concurrently.

Unlike the default lazy test load, test sources and errors are observed when
program analysis starts. Do not enable this for cops that modify source files,
package data, or the build environment between program checks. Use
`prog.LoadDirWithTests` for the same snapshot behavior without a runner.

### Restricting a cop to a subset of files

Most cops only apply to a specific area of the tree. Declare the scope
once on the cop and the runner will skip out-of-scope files for you —
no `if !p.FileMatches(...) { return }` boilerplate at the top of every
Check function:

```go
var TUIViewPurity = cop.New(cop.Meta{
    Name:        "Lint/TUIViewPurity",
    Description: "View() must not mutate the receiver",
    Severity:    cop.Warning,
}, func(p *cop.Pass) {
    /* ... */
}, cop.WithScope(cop.UnderDir("pkg/tui")))
```

The bundled scope helpers are:

| Helper | Matches |
|--------|---------|
| `cop.OnlyFile("pkg/runtime/event.go")` | a file with this path, at any depth |
| `cop.UnderDir("pkg/tui")` | every file under a directory with this path, at any depth |
| `cop.OnlyModuleFile("main.go")` | the file at this path from the module root |
| `cop.UnderModuleDir("pkg/tui")` | every file under this directory of the module |
| `cop.InModulePackage("pkg/api", "internal/...")` | the files of the packages of the module that a pattern selects |
| `cop.InPathSegment("pkg/config", pred)` | files whose path contains `parent/<seg>/...` and `pred(seg)` is true |
| `cop.NotBlackBoxTest()` | files whose package is not `<dir>_test` |
| `cop.And(a, b)` / `cop.Or(a, b)` / `cop.Not(a)` | logical composition |

`OnlyFile` matches its path at the end of the filename that the runner sees,
and `UnderDir` anywhere in it. `UnderDir("lib")` therefore also matches
`tests/lib/x.go`, and it misses the files of `lib` when the runner starts
inside `lib` with the path `.`.

`OnlyModuleFile` and `UnderModuleDir` compare the path from the module root:
the nearest directory, at or above the file, that holds a `go.mod`. The result
is the same wherever the runner starts and however its paths are spelled. A
file of a nested module is relative to that module, and a file outside a
module never matches. `Pass.ModuleRelPath` returns the same path inside a
check.

`InModulePackage` takes the package patterns of the `go` command, from the
module root: `pkg/api` selects that package and none below it, `pkg/api/...`
also selects the packages below it, `.` selects the root package and `...`
every package. `cop.MatchPackage` applies one pattern to a directory.
`Pass.ModulePath` and `Pass.PackagePath` return the import paths of the module
and of the package that hold the file. In a test, `coptest.RunInModule` runs a
cop on a file of a module with a given import path.

### Plugged into the bundled CLI

If you want your cop to ship inside the bundled `rubocop-go` CLI, add it to
the `cops/` package as a `NewMyCop()` constructor. Then add one entry, in name
order, to the slice that `cops.Catalog()` returns in `cops/register.go`:

```go
func Catalog() []Entry {
    return []Entry{
        // ... existing entries ...
        {Name: "Style/MyCop", File: func() cop.Cop { return NewMyCop() }},
    }
}
```

Use `Program: func() prog.Cop { ... }` for a whole-program cop. Register each
name once, in its canonical execution mode. An alternate `*File` constructor
for custom adapters does not get its own entry. Tests check that every other
exported constructor has exactly one entry.

Users select the new cop with `enabled: true` in `.rubocop-go.yml`. Set
`Default: true` only if every CLI user must run the cop without configuration.
`cops.All()` and `cops.AllProgram()` return the default entries, so a default
cop also reaches embedders that call them.

### Type-aware cops

For cops that need type information, use `cop.WithTypes()`:

```go
var LintCloneCompleteness = cop.New(cop.Meta{Name: "Lint/CloneCompleteness", ...},
    func(p *cop.Pass) { /* p.Info and p.Package are populated */ },
    cop.WithTypes(),
)
```

(Or, for a hand-rolled struct, implement the `cop.TypeAware` interface
with a `NeedsTypes() bool` method.)

Use `prog.FromFile(c)` when a file-shaped cop needs the program's fully resolved
imports and types. The adapter honors file scope without removing analysis
inputs and preserves diagnostic spans and runner severity overrides.

For language-dependent recommendations, use `cop.WithMinGoVersion("go1.26")`;
for standard-library APIs, use `cop.WithMinStdlibVersion("go1.27")`. The checks
use target module/file requirements, not the linter toolchain; older or unknown
targets are skipped. Both guards are independent of `cop.WithScope`.

### Reporting once every file is checked

No file alone breaks some rules: a flag that nothing reads, a pattern that
matches nothing. A file cop can keep state from one file to the next, and
report when the run has checked its last file. Give `cop.WithFinally` the
function that returns these offenses:

```go
func NewLintUnusedFlag() *cop.Func {
    declared := map[string]token.Position{} // Where each flag is declared.
    read := map[string]bool{}
    return cop.New(cop.Meta{
        Name:        "Lint/UnusedFlag",
        Description: "Every feature flag must be read somewhere",
        Severity:    cop.Warning,
    }, func(p *cop.Pass) {
        // Fill declared and read from p.File.
    }, cop.WithFinally(func() []cop.Offense {
        var offenses []cop.Offense
        for name, pos := range declared {
            if !read[name] {
                offenses = append(offenses, cop.Offense{
                    Pos: pos, End: pos,
                    Message: "flag " + name + " is never read",
                })
            }
        }
        clear(declared)
        clear(read)
        return offenses
    }))
}
```

(Or, for a hand-rolled struct, implement the `cop.Finisher` interface with a
`Finish() []cop.Offense` method.)

The runner calls the function once per run, after the last file. It gives the
offenses the name and the severity of the cop. Severity overrides, `exclude`
lists, `//rubocop:disable` comments and a baseline apply to them. The function
must leave the cop ready for another run. Build such a cop in a constructor,
so that each runner has its own state.

The cop sees the files of the run only. A run on a part of the code can make
a rule about something missing misfire, unless the cop looks for it on disk,
as `Architecture/Layers` does for its patterns.

An offense can name any file in `Pos.Filename`, such as the `go.mod` of
`Architecture/Layers`. `prog.FromFile` and `prog.FromFileWithTests` report
these offenses after the files of the program. The `coptest` helpers for file
cops check one file and do not call the function: call `Finish` in the test.

### Whole-program, inter-procedural cops

Some questions cannot be answered one file — or even one package — at a
time. "Does every `context.Context` consumed anywhere in the program
derive from the single root context?" requires following values across
parameters, returns, and package boundaries. The `prog` package provides
the substrate for those rules.

`prog.Load` type-checks the whole program with `go/packages`, lowers it to
SSA (`go/ssa`), and builds a CHA call graph. A whole-program cop is a
`prog.Cop`: like a normal cop it carries `cop.Meta`, but its `Check` takes
a `*prog.Pass` exposing the entire `*prog.Program` instead of a single
file.

The core dataflow primitive is `Program.Origins`, an inter-procedural
backward tracer. Given an SSA value, it walks def-use chains backwards —
looking through calls (to their callees' returns), parameters (to the
actual arguments at every call site in the call graph), phi nodes, and the
copy-like instructions — and returns the set of source values that flow
into it. Two hooks tune the walk:

- `Stop` halts at a domain boundary and records the value as an origin.
- `Redirect` looks *through* an otherwise-opaque call to a chosen
  argument (e.g. `context.WithCancel(parent)` → `parent`).

To trace many values, use `Program.OriginsOfAll`. It traces a value that
several of them reach once, where one `Origins` call per value traces it
each time.

```go
var MyProgramCop = prog.New(cop.Meta{
    Name:        "Lint/MyRule",
    Description: "...",
    Severity:    cop.Warning,
}, func(p *prog.Pass) {
    for _, fn := range p.Program.AllFunctions() {
        // inspect fn's SSA, call p.Program.Origins(v, opts),
        // and p.Reportf(pos, ...) on offenses.
    }
})
```

Run them by registering on the runner with `WithProgramCops`:

```go
r := runner.New(cops.All(), cfg, os.Stdout).
    WithProgramCops(cops.AllProgram())
```

Whole-program analysis is best-effort: if the program cannot be loaded
(e.g. outside a module) the runner prints a notice and skips the
program cops rather than failing. Offenses flow through the same
reporting, severity-override, `exclude`, and `//rubocop:disable` suppression
machinery as file cops.

`coptest.RunProgram` writes a multi-file program to a temp module, loads
it, and runs a whole-program cop against it — see
`cops/lint_context_connectivity_test.go` for cross-package examples.

## Helper toolbox

Cops never have to reinvent common AST plumbing — the `cop` package ships
helpers for the recurring shapes:

- **AST walking** — `Pass.ForEachFunc`, `ForEachCall`, `ForEachAssign`,
  `ForEachStruct`, `ForEachStructField`, `ForEachMethodCall`,
  `ForEachConst`, `ForEachImport`.
- **Symbol queries** — `Pass.IdentSetFromCalls`, `SelectorReceivers`,
  `StringConsts`, `StringConstNodes`, `Pass.FuncDecl(name)`,
  `Pass.StructType(name)`, `Pass.FirstMethodCall(name)`,
  `Pass.PointerReceiverMethods(name)` / `Pass.ValueReceiverMethods(name)`.
- **Path scope** — `Pass.FileMatches`, `FileUnder`, `PathSegment`,
  `ModuleRelPath`, `ModulePath`, `PackagePath`, `IsTestFile`,
  `IsBlackBoxTest` (plus the `cop.OnlyFile`/`UnderDir`/... scope helpers
  above).
- **Cross-file** — `Pass.ParseSibling(rel)` to read a sibling file,
  `Pass.ParseDir(rel, opts)` to scan a directory.
- **Diagnostics** — `Pass.Report(node, message)`,
  `Pass.Reportf(node, fmt, ...)`, `Pass.ReportAt(pos, end, message)`,
  `Pass.ReportAtf(pos, end, fmt, ...)`,
  `Pass.ReportMissing(anchor, fmt, names)` for the recurring "X is
  missing entries for: a, b, c" pattern. `Pass.ReportOffense(o)` reports an
  offense built with `cop.NewOffense`, for instance to set its `Reason`: why
  the rule exists, which the reporters print with the message.
- **Match helpers** — `cop.IsCallTo`, `cop.CallTo` (returns the matched
  name), `IsSelector`, `MatchSelector`, `Receiver`, `FieldNames`,
  `ImportPath`, `IsNullaryFunc` / `IsNullarySig`.
- **Composite literals** — `cop.StringField(cl, key)`,
  `cop.BasicLitField(cl, key, kind)`, `cop.CompositeLitField(cl, key)`
  for the recurring "extract a field's value out of a struct literal".
- **Struct tags** — `cop.ParseTagOptions(tag, "json")` returns a
  `TagOptions` with `Has`/`HasAny`/`HasName`/`IsSkipped` for clean
  modifier checks. `cop.FieldTag(field)` unquotes a field's tag literal
  into a `reflect.StructTag`.
- **Context-scope analysis** — `cop.WalkFuncWithContextScope`,
  `SignatureHasContext`, `BodyDeclaresContext`, `IsContextType`,
  `IsContextProducer` for "prefer the *Context variant" rules.
- **Suppression** — `//rubocop:disable Lint/Foo` (single line),
  `//rubocop:disable-file Lint/Foo` (whole file).
