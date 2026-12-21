package main

import (
	"bytes"
	"errors"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func runFixture(t *testing.T, files map[string]string, allowlist *string, args ...string) (int, string, string) {
	t.Helper()
	root := t.TempDir()
	writeFiles(t, root, files)
	if allowlist != nil {
		writeFiles(t, root, map[string]string{"scripts/vendorlint/allowlist.txt": *allowlist})
	}
	if len(args) == 0 {
		args = []string{root}
	}
	var stdout, stderr bytes.Buffer
	status := run(args, &stdout, &stderr)
	return status, stdout.String(), stderr.String()
}

func TestRejectsTypeFunctionVariableConstantAndFieldNames(t *testing.T) {
	status, stdout, stderr := runFixture(t, map[string]string{
		"sample.go": `package sample

type codexType struct {
	claudeField string
}

const devinConst = "x"

func neutral() {
	_ = devinConst
	var CLAUDE = 1
	_ = CLAUDE
}
`,
	}, ptr(""))
	if status != 1 {
		t.Fatalf("status %d, stdout %s, stderr %s", status, stdout, stderr)
	}
	for _, want := range []string{
		"sample.go:3:6", "codexType", "claudeField", "devinConst", "CLAUDE",
		"outside internal/adapters/drivers",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
}

func TestRejectsUsesAsWellAsDeclarations(t *testing.T) {
	status, _, stderr := runFixture(t, map[string]string{
		"sample.go": "package sample\n\nfunc neutral(x any) {\n\t_ = x.CodexField\n\t_ = agentClaude\n}\n",
	}, ptr(""))
	if status != 1 {
		t.Fatalf("status %d, stderr %s", status, stderr)
	}
	for _, want := range []string{"CodexField", "agentClaude"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
}

func TestPackageNamesAndImportQualifiersAreOutsideTheIdentifierScope(t *testing.T) {
	status, stdout, stderr := runFixture(t, map[string]string{
		"sample.go": `package codexhook

import (
	claudedriver "example.invalid/drivers/claude"
	"example.invalid/drivers/devin"
)

var neutral = claudedriver.Driver{}
var other = devin.Driver{}
`,
	}, ptr(""))
	if status != 0 {
		t.Fatalf("status %d, stdout %s, stderr %s", status, stdout, stderr)
	}
}

func TestAddingThenRemovingAViolationChangesTheResult(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"sample.go":                        "package sample\n\nconst codexName = \"x\"\n",
		"scripts/vendorlint/allowlist.txt": "",
	})
	runOnce := func() (int, string, string) {
		var stdout, stderr bytes.Buffer
		status := run([]string{root}, &stdout, &stderr)
		return status, stdout.String(), stderr.String()
	}
	status, _, stderr := runOnce()
	if status != 1 || !strings.Contains(stderr, "codexName") {
		t.Fatalf("added violation: status %d, stderr %s", status, stderr)
	}
	writeFiles(t, root, map[string]string{"sample.go": "package sample\n\nconst neutralName = \"x\"\n"})
	status, stdout, stderr := runOnce()
	if status != 0 {
		t.Fatalf("removed violation: status %d, stdout %s, stderr %s", status, stdout, stderr)
	}
}

func TestIgnoresCommentsStringsTestsAndNonProductionTrees(t *testing.T) {
	status, stdout, stderr := runFixture(t, map[string]string{
		"sample.go": `package sample

// claude, codex and devin in a comment are prose, not identifiers.
const text = "claude codex devin"
`,
		"sample_test.go":                            "package sample\n\ntype codexTestOnly struct{}\n",
		"testdata/fixture.go":                       "package fixture\n\ntype codexFixture struct{}\n",
		".cache/scratch.go":                         "package scratch\n\ntype devinScratch struct{}\n",
		"frontend/node_modules/x/x.go":              "package x\n\ntype claudeDependency struct{}\n",
		"frontend/dist/generated.go":                "package dist\n\ntype codexGenerated struct{}\n",
		"vendor/example.com/x/x.go":                 "package x\n\ntype devinDependency struct{}\n",
		"internal/adapters/drivers/codex/driver.go": "package codex\n\ntype codexDriver struct{}\n",
	}, ptr(""))
	if status != 0 {
		t.Fatalf("status %d, stdout %s, stderr %s", status, stdout, stderr)
	}
	if !strings.Contains(stdout, "2 files checked") {
		t.Fatalf("unexpected stdout %q", stdout)
	}
}

func TestAllowlistPermitsOnlyNamedFiles(t *testing.T) {
	allowlist := "internal/agent/registry.go\tPublic stable agent ID constants.\n"
	status, _, stderr := runFixture(t, map[string]string{
		"internal/agent/registry.go": "package agent\n\nconst Claude = \"claude\"\n",
		"internal/tasks/other.go":    "package tasks\n\nconst Codex = \"codex\"\n",
	}, &allowlist)
	if status != 1 {
		t.Fatalf("status %d, stderr %s", status, stderr)
	}
	if strings.Contains(stderr, "registry.go") {
		t.Fatalf("allowlisted file reported:\n%s", stderr)
	}
	if !strings.Contains(stderr, "internal/tasks/other.go") || !strings.Contains(stderr, "Codex") {
		t.Fatalf("unlisted file missing from diagnostics:\n%s", stderr)
	}
}

func TestAllowlistValidation(t *testing.T) {
	neutral := map[string]string{"sample.go": "package sample\n"}
	for _, tc := range []struct {
		name      string
		allowlist *string
		want      string
	}{
		{"missing", nil, "allowlist"},
		{"reason required", ptr("sample.go\n"), "reason"},
		{"stale entry", ptr("absent.go\tKnown old file.\n"), "does not exist"},
		{"test file entry", ptr("sample_test.go\tTests are outside the check.\n"), "test"},
		{"driver entry", ptr("internal/adapters/drivers/claude/driver.go\tAlready allowed.\n"), "drivers"},
		{"duplicate", ptr("sample.go\tOne.\nsample.go\tTwo.\n"), "duplicate"},
		{"invalid path", ptr("../sample.go\tOutside the root.\n"), "invalid allowlist path"},
		{"not Go", ptr("sample.txt\tNot scanned.\n"), "not a Go file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, _, stderr := runFixture(t, neutral, tc.allowlist)
			if status != 1 || !strings.Contains(stderr, tc.want) {
				t.Fatalf("status %d, want %q in stderr:\n%s", status, tc.want, stderr)
			}
		})
	}
}

func TestAllowlistEntryForANowNeutralFileFails(t *testing.T) {
	allowlist := "sample.go\tUsed to own a compatibility alias.\n"
	status, _, stderr := runFixture(t, map[string]string{"sample.go": "package sample\n"}, &allowlist)
	if status != 1 || !strings.Contains(stderr, "no longer contains") {
		t.Fatalf("status %d, stderr %s", status, stderr)
	}
}

func TestAllowlistRejectsADirectory(t *testing.T) {
	allowlist := "sample.go\tA directory is not one production file.\n"
	status, _, stderr := runFixture(t, map[string]string{
		"sample.go/placeholder": "not Go source",
	}, &allowlist)
	if status != 1 || !strings.Contains(stderr, "is a directory") {
		t.Fatalf("status %d, stderr %s", status, stderr)
	}
}

func TestWalkErrorsFailClosed(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	scan := scanner{root: root, fset: token.NewFileSet(), allowed: map[string]string{}}
	walkErr := scan.walk("blocked", nil, errors.New("injected walk failure"))
	if walkErr == nil {
		t.Fatal("walk error did not fail")
	}
	if !strings.Contains(walkErr.Error(), "injected walk failure") {
		t.Fatalf("walk error: %v", walkErr)
	}
	readErr := scan.walk("missing.go", testDirEntry{name: "missing.go"}, nil)
	if readErr == nil {
		t.Fatal("read error did not fail")
	}
	if !strings.Contains(readErr.Error(), "read missing.go") {
		t.Fatalf("read error: %v", readErr)
	}
}

type testDirEntry struct {
	name string
}

func (e testDirEntry) Name() string               { return e.name }
func (e testDirEntry) IsDir() bool                { return false }
func (e testDirEntry) Type() fs.FileMode          { return 0 }
func (e testDirEntry) Info() (fs.FileInfo, error) { return testFileInfo(e.name), nil }

type testFileInfo string

func (i testFileInfo) Name() string       { return string(i) }
func (i testFileInfo) Size() int64        { return 0 }
func (i testFileInfo) Mode() fs.FileMode  { return 0 }
func (i testFileInfo) ModTime() time.Time { return time.Time{} }
func (i testFileInfo) IsDir() bool        { return false }
func (i testFileInfo) Sys() any           { return nil }

func TestFindingsSortByPathLineAndColumn(t *testing.T) {
	if !lessFinding(finding{path: "a.go"}, finding{path: "b.go"}) {
		t.Fatal("path ordering")
	}
	if !lessFinding(finding{path: "a.go", line: 1}, finding{path: "a.go", line: 2}) {
		t.Fatal("line ordering")
	}
	if !lessFinding(finding{path: "a.go", line: 1, column: 1}, finding{path: "a.go", line: 1, column: 2}) {
		t.Fatal("column ordering")
	}
	if lessFinding(finding{path: "a.go", line: 1, column: 2}, finding{path: "a.go", line: 1, column: 1}) {
		t.Fatal("reverse column ordering")
	}
}

func TestMalformedInputAndEmptyTreeFailClosed(t *testing.T) {
	t.Run("parse error", func(t *testing.T) {
		status, _, stderr := runFixture(t, map[string]string{"broken.go": "package broken\nfunc"}, ptr(""))
		if status != 1 || !strings.Contains(stderr, "parse") {
			t.Fatalf("status %d, stderr %s", status, stderr)
		}
	})
	t.Run("no Go files", func(t *testing.T) {
		status, _, stderr := runFixture(t, nil, ptr(""))
		if status != 1 || !strings.Contains(stderr, "no production Go files") {
			t.Fatalf("status %d, stderr %s", status, stderr)
		}
	})
	t.Run("missing root", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		status := run([]string{filepath.Join(t.TempDir(), "missing")}, &stdout, &stderr)
		if status != 1 || !strings.Contains(stderr.String(), "open repository root") {
			t.Fatalf("status %d, stderr %s", status, stderr.String())
		}
	})
	t.Run("usage", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		status := run([]string{"one", "two"}, &stdout, &stderr)
		if status != 1 || !strings.Contains(stderr.String(), "usage:") {
			t.Fatalf("status %d, stderr %s", status, stderr.String())
		}
	})
}

func ptr(s string) *string { return &s }
