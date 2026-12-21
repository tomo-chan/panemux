package store

import (
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The store adapter implements ports but must not depend on the task core:
// the core's use of persistence has to remain replaceable through the port.
func TestProductionFilesDoNotImportTheTaskCore(t *testing.T) {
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
			if path == "panemux/internal/tasks" || strings.HasPrefix(path, "panemux/internal/tasks/") {
				t.Errorf("%s imports %q; the store adapter must not import the task core", name, path)
			}
		}
	}
}
