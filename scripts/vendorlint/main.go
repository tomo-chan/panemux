// Command vendorlint keeps coding-agent vendor names inside their driver
// packages apart from the explicit compatibility and feature allowlist.
package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	driversPrefix = "internal/adapters/drivers/"
	allowlistName = "scripts/vendorlint/allowlist.txt"
)

var restrictedName = regexp.MustCompile(`(?i)(claude|codex|devin)`)

//coverage:exempt CLI process boundary; run is tested directly without terminating the test process
func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 1 {
		fmt.Fprintln(stderr, "usage: vendorlint [repository-root]")
		return 1
	}
	root := "."
	if len(args) == 1 {
		root = args[0]
	}
	findings, checked, err := checkRoot(root)
	if err != nil {
		fmt.Fprintln(stderr, "vendorlint:", err)
		return 1
	}
	for _, finding := range findings {
		fmt.Fprintf(stderr, "vendorlint: %s:%d:%d: identifier %q outside internal/adapters/drivers and %s\n",
			finding.path, finding.line, finding.column, finding.name, allowlistName)
	}
	if len(findings) != 0 {
		return 1
	}
	fmt.Fprintf(stdout, "vendorlint: ok — %d files checked\n", checked)
	return 0
}

type finding struct {
	path         string
	name         string
	line, column int
}

func checkRoot(rootName string) ([]finding, int, error) {
	root, err := os.OpenRoot(filepath.Clean(rootName))
	if err != nil {
		return nil, 0, fmt.Errorf("open repository root: %w", err)
	}
	defer func() { _ = root.Close() }()
	allowed, err := readAllowlist(root)
	if err != nil {
		return nil, 0, err
	}

	scanner := scanner{root: root, fset: token.NewFileSet(), allowed: allowed}
	if err := fs.WalkDir(root.FS(), ".", scanner.walk); err != nil {
		return nil, 0, fmt.Errorf("walk repository: %w", err)
	}
	if scanner.checked == 0 {
		return nil, 0, errors.New("no production Go files found")
	}
	sort.Slice(scanner.findings, func(i, j int) bool {
		return lessFinding(scanner.findings[i], scanner.findings[j])
	})
	return scanner.findings, scanner.checked, nil
}

type scanner struct {
	root     *os.Root
	fset     *token.FileSet
	allowed  map[string]string
	findings []finding
	checked  int
}

func (s *scanner) walk(path string, entry fs.DirEntry, walkErr error) error {
	if walkErr != nil {
		return fmt.Errorf("walk %s: %w", path, walkErr)
	}
	if entry.IsDir() {
		if skippedDir(entry.Name()) {
			return filepath.SkipDir
		}
		return nil
	}
	if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
		return nil
	}
	data, err := s.root.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	file, err := parser.ParseFile(s.fset, path, data, 0)
	if err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	s.checked++
	if strings.HasPrefix(path, driversPrefix) {
		return nil
	}
	ignored := packageIdentifierPositions(file)
	var uses []finding
	ast.Inspect(file, func(node ast.Node) bool {
		ident, ok := node.(*ast.Ident)
		if !ok || ignored[ident.Pos()] || !restrictedName.MatchString(ident.Name) {
			return true
		}
		position := s.fset.Position(ident.Pos())
		uses = append(uses, finding{
			path: path, name: ident.Name, line: position.Line, column: position.Column,
		})
		return true
	})
	if s.allowed[path] != "" {
		if len(uses) == 0 {
			return fmt.Errorf("allowlisted file %s no longer contains a vendor identifier", path)
		}
		return nil
	}
	s.findings = append(s.findings, uses...)
	return nil
}

func packageIdentifierPositions(file *ast.File) map[token.Pos]bool {
	positions := map[token.Pos]bool{file.Name.Pos(): true}
	imports := map[string]bool{}
	for _, spec := range file.Imports {
		if spec.Name != nil {
			positions[spec.Name.Pos()] = true
			imports[spec.Name.Name] = true
			continue
		}
		importPath, _ := strconv.Unquote(spec.Path.Value)
		imports[pathpkg.Base(importPath)] = true
	}
	ast.Inspect(file, func(node ast.Node) bool {
		selector, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		qualifier, ok := selector.X.(*ast.Ident)
		if ok && imports[qualifier.Name] {
			positions[qualifier.Pos()] = true
		}
		return true
	})
	return positions
}

func lessFinding(a, b finding) bool {
	if a.path != b.path {
		return a.path < b.path
	}
	if a.line != b.line {
		return a.line < b.line
	}
	return a.column < b.column
}

func skippedDir(name string) bool {
	switch name {
	case ".git", ".cache", "dist", "node_modules", "testdata", "vendor":
		return true
	}
	return false
}

func readAllowlist(root *os.Root) (map[string]string, error) {
	data, err := root.ReadFile(allowlistName)
	if err != nil {
		return nil, fmt.Errorf("read allowlist: %w", err)
	}
	allowed := map[string]string{}
	for number, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[1]) == "" {
			return nil, fmt.Errorf("%s:%d: allowlist entries need a reason after a tab", allowlistName, number+1)
		}
		name := strings.TrimSpace(parts[0])
		reason := strings.TrimSpace(parts[1])
		if err := validAllowlistName(name); err != nil {
			return nil, fmt.Errorf("%s:%d: %v", allowlistName, number+1, err)
		}
		if _, duplicate := allowed[name]; duplicate {
			return nil, fmt.Errorf("%s:%d: duplicate allowlist entry %q", allowlistName, number+1, name)
		}
		info, err := root.Stat(name)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: allowlisted file %s does not exist", allowlistName, number+1, name)
		}
		if info.IsDir() {
			return nil, fmt.Errorf(
				"%s:%d: allowlisted path %s is a directory; name one file per line",
				allowlistName, number+1, name,
			)
		}
		allowed[name] = reason
	}
	return allowed, nil
}

func validAllowlistName(name string) error {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") {
		return fmt.Errorf("invalid allowlist path %q", name)
	}
	if strings.HasPrefix(name, driversPrefix) {
		return fmt.Errorf("%s is always allowed; do not list files under internal/adapters/drivers", name)
	}
	if strings.HasSuffix(name, "_test.go") {
		return fmt.Errorf("%s is a test file; tests are outside this check", name)
	}
	if !strings.HasSuffix(name, ".go") {
		return fmt.Errorf("%s is not a Go file", name)
	}
	return nil
}
