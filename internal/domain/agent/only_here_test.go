package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// domainPath is this package's import path, which names its State type.
const domainPath = "panemux/internal/domain/agent"

// reexportFile is the one file outside this package that may declare constants
// of type State. There is none now that the API uses the application service
// directly; the hook remains so a temporary compatibility file could be named
// here without weakening the scan anywhere else.
const reexportFile = ""

// Outside this package, non-test code may use a value of type State that it
// did not read from somewhere else only to compare with it (==, != or a
// switch case). Assigning, returning, passing or declaring a constant of the
// type, a string literal standing for one, or a conversion to State all give
// a session a state, and Reduce is the one place that does. The empty
// string, the zero value, is no state. The packages are type-checked, so a
// literal or an alias is seen as the State it is. The fixture agent's tagged
// files are checked in a second pass.
//
// cmd/panemux is not checked: it is main, which only wires the packages
// together and names no state. Neither is panemux/frontend, which only embeds
// the built assets. Including either would make this test need a frontend build
// that a change to another package does not get from the pre-push hook.
func TestStatesAreDecidedOnlyHere(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	require.NoError(t, err)
	var found []string
	checked := 0
	for _, tags := range []string{"", "panemux_fixture_agent"} {
		pkgs, exports := listPackages(t, root, tags)
		for _, pkg := range pkgs {
			if pkg.ImportPath == domainPath {
				continue
			}
			fset := token.NewFileSet()
			files := make([]*ast.File, 0, len(pkg.GoFiles))
			for _, name := range pkg.GoFiles {
				f, err := parser.ParseFile(fset, filepath.Join(pkg.Dir, name), nil, parser.SkipObjectResolution)
				require.NoError(t, err)
				files = append(files, f)
			}
			info := typeCheck(t, fset, pkg.ImportPath, files, exportImporter(fset, exports))
			checked++
			for _, pos := range stateProducers(fset, files, info, domainPath, func(file string) bool {
				rel, err := filepath.Rel(root, file)
				return err == nil && filepath.ToSlash(rel) == reexportFile
			}) {
				rel, _ := filepath.Rel(root, pos.Filename)
				found = append(found, rel+":"+strconv.Itoa(pos.Line))
			}
		}
	}
	require.Greater(t, checked, 30, "the module's packages were checked")
	assert.Empty(t, dedupe(found), "values of type State made outside internal/domain/agent")
}

func TestStateProducers_SeesThroughLiteralsConversionsAndConstants(t *testing.T) {
	src := `package p

type State string

const (
	StateBusy State = "busy"
	StateWait State = "wait"
)

type Alias = State

type Task struct{ State Alias }

func f(task Task, s string) State {
	if task.State == StateWait || task.State != "idle" {
	}
	switch task.State {
	case StateBusy, "run":
	}
	task.State = "wait"
	task.State = State("idle")
	task.State = State(s)
	task = Task{State: StateBusy}
	g(StateBusy); g("")
	task.State = sneaky
	return StateBusy
}

const sneaky = StateBusy

func g(State) {}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", src, parser.SkipObjectResolution)
	require.NoError(t, err)
	files := []*ast.File{f}
	info := typeCheck(t, fset, "p", files, importer.Default())
	lines := func(reexport bool) []int {
		var got []int
		for _, pos := range stateProducers(fset, files, info, "p", func(string) bool { return reexport }) {
			got = append(got, pos.Line)
		}
		return dedupeLines(got)
	}
	// 6 and 7 declare the constants; 20 to 26 make states, through a
	// field whose type is an alias; 29 renames one.
	assert.Equal(t, []int{6, 7, 20, 21, 22, 23, 24, 25, 26, 29}, lines(false))
	assert.Equal(t, []int{20, 21, 22, 23, 24, 25, 26}, lines(true), "a re-export may declare constants")
}

// stateProducers is where files make a value of the State type declared in
// statePkg: a constant (named or a literal) or a conversion, anywhere but an
// operand of == or != or a switch case. Constants declared in a file reexport
// allows are not reported.
func stateProducers(
	fset *token.FileSet, files []*ast.File, info *types.Info, statePkg string, reexport func(string) bool,
) []token.Position {
	isState := func(t types.Type) bool {
		named, ok := types.Unalias(t).(*types.Named)
		return ok && named.Obj().Name() == "State" && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == statePkg
	}
	var found []token.Position
	for _, f := range files {
		allowed := map[ast.Expr]bool{}
		declared := reexport(fset.Position(f.Pos()).Filename)
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.BinaryExpr:
				if n.Op == token.EQL || n.Op == token.NEQ {
					allowed[n.X], allowed[n.Y] = true, true
				}
			case *ast.CaseClause:
				for _, e := range n.List {
					allowed[e] = true
				}
			case *ast.GenDecl:
				if n.Tok == token.CONST && declared {
					for _, spec := range n.Specs {
						for _, v := range spec.(*ast.ValueSpec).Values {
							allowed[v] = true
						}
					}
				}
			}
			return true
		})
		ast.Inspect(f, func(n ast.Node) bool {
			e, ok := n.(ast.Expr)
			if !ok {
				return true
			}
			if allowed[e] {
				return false
			}
			tv, ok := info.Types[e]
			if !ok || !isState(tv.Type) {
				return true
			}
			conversion := false
			if call, ok := e.(*ast.CallExpr); ok {
				conversion = info.Types[call.Fun].IsType()
			}
			// "" is the zero value, no state: what a caller passes for "none".
			zero := tv.Value != nil && tv.Value.Kind() == constant.String && constant.StringVal(tv.Value) == ""
			if (tv.Value != nil && !zero) || conversion {
				found = append(found, fset.Position(e.Pos()))
				return false
			}
			return true
		})
	}
	return found
}

type listedPackage struct {
	Error      *struct{ Err string }
	ImportPath string
	Dir        string
	Export     string
	GoFiles    []string
	DepOnly    bool
}

// listPackages lists the module's packages built with tags, except the command
// and embed-only packages noted above, and the export data of every package
// they import, by `go list -export`.
func listPackages(t *testing.T, root, tags string) ([]listedPackage, map[string]string) {
	t.Helper()
	listed := strings.Fields(goList(t, root, "-e", "-tags="+tags, "-f", "{{.ImportPath}}", "./..."))
	patterns := listed[:0]
	for _, pkg := range listed {
		if pkg == "panemux/cmd/panemux" || pkg == "panemux/frontend" {
			continue
		}
		patterns = append(patterns, pkg)
	}
	require.NotEmpty(t, patterns)
	out := goList(t, root, append([]string{"-e", "-export", "-deps", "-json", "-tags=" + tags}, patterns...)...)
	var pkgs []listedPackage
	exports := map[string]string{}
	for dec := json.NewDecoder(strings.NewReader(out)); ; {
		var p listedPackage
		err := dec.Decode(&p)
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		require.Nil(t, p.Error, "%s does not build", p.ImportPath)
		exports[p.ImportPath] = p.Export
		if !p.DepOnly && strings.HasPrefix(p.ImportPath, "panemux") {
			pkgs = append(pkgs, p)
		}
	}
	return pkgs, exports
}

// goList runs go list in root with args.
func goList(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", append([]string{"list"}, args...)...) //nolint:gosec // the test's own fixed arguments
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, "go list: %s", stderr.String())
	return string(out)
}

func exportImporter(fset *token.FileSet, exports map[string]string) types.Importer {
	return importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		file, ok := exports[path]
		if !ok || file == "" {
			return nil, errors.New("no export data for " + path)
		}
		return os.Open(file) //nolint:gosec // a path go list printed for the module's own build
	})
}

func typeCheck(t *testing.T, fset *token.FileSet, path string, files []*ast.File, imp types.Importer) *types.Info {
	t.Helper()
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}}
	_, err := (&types.Config{Importer: imp}).Check(path, fset, files, info)
	require.NoError(t, err)
	return info
}

func dedupe(s []string) []string {
	sort.Strings(s)
	out := s[:0]
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}

func dedupeLines(s []int) []int {
	sort.Ints(s)
	out := s[:0]
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}
