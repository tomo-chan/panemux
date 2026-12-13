package agent

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stateName is a state constant's name, in this package or re-exported.
var stateName = regexp.MustCompile(`^State(Busy|Wait|Idle|Run|Unknown|Stop)$`)

// Outside this package a state constant is only compared with (==, != or a
// switch case) or re-exported (a const declaration): Reduce is the one place
// that gives a session a state. Tests are not checked: they build states as
// fixtures.
func TestStatesAreDecidedOnlyHere(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	require.NoError(t, err)
	here, err := filepath.Abs(".")
	require.NoError(t, err)
	var found []string
	checked := 0
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path == here || name == "node_modules" || name == "testdata" || (path != root && strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		checked++
		rel, _ := filepath.Rel(root, path)
		for _, line := range stateProducers(t, path, nil) {
			found = append(found, rel+":"+strconv.Itoa(line))
		}
		return nil
	}))
	require.Greater(t, checked, 100, "the walk reached the repository's Go files")
	assert.Empty(t, found, "state constants used other than in a comparison, outside internal/domain/agent")
}

// stateProducers is the lines where a file, read from path or given as src,
// uses a state constant other than to compare with it or to re-export it.
func stateProducers(t *testing.T, path string, src any) []int {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	require.NoError(t, err)
	allowed := map[ast.Node]bool{}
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
			if n.Tok == token.CONST {
				for _, spec := range n.Specs {
					vs := spec.(*ast.ValueSpec)
					for _, name := range vs.Names {
						allowed[name] = true
					}
					for _, v := range vs.Values {
						allowed[v] = true
					}
				}
			}
		}
		return true
	})
	var lines []int
	ast.Inspect(f, func(n ast.Node) bool {
		var name *ast.Ident
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if stateName.MatchString(n.Sel.Name) && !allowed[n] {
				lines = append(lines, fset.Position(n.Pos()).Line)
			}
			return false
		case *ast.Ident:
			name = n
		default:
			return true
		}
		if stateName.MatchString(name.Name) && !allowed[name] {
			lines = append(lines, fset.Position(name.Pos()).Line)
		}
		return true
	})
	return lines
}

func TestStateProducers_FlagsEverythingButComparisonsAndReExports(t *testing.T) {
	src := `package p

const StateBusy = agent.StateBusy

func f(task Task) {
	if task.State == StateWait || agent.StateIdle != task.State {
	}
	switch task.State {
	case agent.StateRun, StateStop:
	}
	task.State = StateBusy
	task = Task{State: agent.StateWait}
	g(StateUnknown)
}

func h() State { return agent.StateStop }
`
	assert.Equal(t, []int{11, 12, 13, 16}, stateProducers(t, "p.go", src))
}
