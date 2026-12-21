package tasks

import (
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The vendor collection implementations still in this package speak in
// ports values rather than the task core's own assembly types. Parsing the
// files keeps that true while the remaining drivers are moved one at a time;
// Claude's, Codex's and Devin CLI's implementations are already in their
// driver packages.
func TestVendorCollectionSignaturesDoNotUseTaskInternals(t *testing.T) {
	forbidden := regexp.MustCompile(`\b(?:taskBuilder|Task|rawSnapshot)\b`)
	for _, name := range []string{"../adapters/drivers/fixture/collect.go", "fixture_agent_adapters.go", "fixture_agent_off.go"} {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, nil, 0)
		require.NoError(t, err, name)
		for _, declaration := range file.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok {
				continue
			}
			var signature strings.Builder
			require.NoError(t, format.Node(&signature, fset, function.Type), name)
			require.False(t, forbidden.MatchString(signature.String()),
				"%s: %s%s uses a task-core type", name, function.Name.Name, signature.String())
		}
	}
}
