package ports

import (
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The ports boundary may depend on the agent domain's evidence vocabulary,
// but not on the application or any adapter. The package-local test fails
// before the broader depguard rule reports the import.
func TestProductionFilesImportOnlyTheDomainAndStandardLibrary(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, imported := range file.Imports {
			path, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if path == "panemux/internal/domain/agent" {
				continue
			}
			first, _, _ := strings.Cut(path, "/")
			if strings.HasPrefix(path, "panemux/") || strings.Contains(first, ".") {
				t.Errorf("%s imports %q; ports may import only the standard library and internal/domain/agent", name, path)
			}
		}
	}
}
