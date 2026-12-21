// Command vendorlint keeps coding-agent vendor names inside their driver
// packages apart from the explicit compatibility and feature allowlist.
package main

import (
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

const (
	driversPrefix      = "internal/adapters/drivers/"
	allowlistName      = "scripts/vendorlint/allowlist.txt"
	importSymbolPrefix = "@import:"
	useSymbolPrefix    = "@use:"
	generatedReason    = "TODO: replace with the architectural reason this boundary exception is allowed"
)

var vendorWords = map[string]bool{
	"claude": true,
	"codex":  true,
	"devin":  true,
}

//coverage:exempt CLI process boundary; run is tested directly without terminating the test process
func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("vendorlint", flag.ContinueOnError)
	flags.SetOutput(stderr)
	writeList := flags.Bool("write-allowlist", false, "regenerate the allowlist inventory")
	if err := flags.Parse(args); err != nil {
		return 1
	}
	if flags.NArg() > 1 {
		fmt.Fprintln(stderr, "usage: vendorlint [-write-allowlist] [repository-root]")
		return 1
	}
	root := "."
	if flags.NArg() == 1 {
		root = flags.Arg(0)
	}
	if *writeList {
		entries, err := writeAllowlist(root)
		if err != nil {
			fmt.Fprintln(stderr, "vendorlint:", err)
			return 1
		}
		fmt.Fprintf(stdout, "vendorlint: wrote %s — %d entries\n", allowlistName, entries)
		return 0
	}
	findings, checked, err := checkRoot(root)
	if err != nil {
		fmt.Fprintln(stderr, "vendorlint:", err)
		return 1
	}
	for _, finding := range findings {
		fmt.Fprintf(stderr, "vendorlint: %s:%d:%d: %s\n",
			finding.path, finding.line, finding.column, finding.message())
	}
	if len(findings) != 0 {
		return 1
	}
	fmt.Fprintf(stdout, "vendorlint: ok — %d files checked\n", checked)
	return 0
}

type findingKind int

const (
	findIdentifier findingKind = iota
	findImport
	findCount
	findUse
	findCrossVendorImport
	findDotImport
)

type finding struct {
	path         string
	name         string
	line, column int
	kind         findingKind
	expected     int
	actual       int
}

func (f finding) message() string {
	switch f.kind {
	case findImport:
		return fmt.Sprintf("vendor driver import %q outside internal/adapters/drivers and %s", f.name, allowlistName)
	case findCount:
		noun := "identifier"
		if strings.HasPrefix(f.name, importSymbolPrefix) {
			noun = "vendor driver import"
			f.name = strings.TrimPrefix(f.name, importSymbolPrefix)
		}
		if strings.HasPrefix(f.name, useSymbolPrefix) {
			noun = "driver API use"
		}
		return fmt.Sprintf(
			"allowlist entry for %s %q expects %d occurrences but found %d; regenerate the allowlist after reviewing the change",
			noun, f.name, f.expected, f.actual,
		)
	case findUse:
		return fmt.Sprintf("driver API use %q outside internal/adapters/drivers and %s", f.name, allowlistName)
	case findCrossVendorImport:
		return fmt.Sprintf(
			"vendor driver import %q crosses the vendor driver boundary; "+
				"only the catalog composition files may combine vendors",
			f.name,
		)
	case findDotImport:
		return fmt.Sprintf(
			"vendor driver import %q uses a dot import, whose unqualified references cannot be inventoried",
			f.name,
		)
	default:
		return fmt.Sprintf("identifier %q outside internal/adapters/drivers and %s", f.name, allowlistName)
	}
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
	observed, hardFindings, checked, err := scanRoot(root)
	if err != nil {
		return nil, 0, err
	}
	findings := append(hardFindings, compareInventory(observed, allowed)...)
	sort.Slice(findings, func(i, j int) bool {
		return lessFinding(findings[i], findings[j])
	})
	return findings, checked, nil
}

func scanRoot(root *os.Root) (inventory, []finding, int, error) {
	scanner := scanner{root: root, fset: token.NewFileSet(), inventory: inventory{}}
	if err := fs.WalkDir(root.FS(), ".", scanner.walk); err != nil {
		return nil, nil, 0, fmt.Errorf("walk repository: %w", err)
	}
	if scanner.checked == 0 {
		return nil, nil, 0, errors.New("no production Go files found")
	}
	return scanner.inventory, scanner.hardFindings, scanner.checked, nil
}

type inventoryKey struct {
	path   string
	symbol string
}

type sourcePosition struct {
	line   int
	column int
}

type observedSymbol struct {
	positions []sourcePosition
}

type inventory map[inventoryKey]*observedSymbol

type scanner struct {
	root         *os.Root
	fset         *token.FileSet
	inventory    inventory
	hardFindings []finding
	checked      int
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
	s.scanFile(path, file)
	return nil
}

func (s *scanner) scanFile(path string, file *ast.File) {
	inDrivers := strings.HasPrefix(path, driversPrefix)
	qualifiers := map[string]bool{}
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil || !vendorDriverImport(importPath) {
			continue
		}
		if inDrivers {
			s.scanDriverTreeImport(path, spec, importPath)
			continue
		}
		if spec.Name != nil && spec.Name.Name == "." {
			s.hardFinding(path, importPath, spec.Path.Pos(), findDotImport)
			continue
		}
		s.add(path, importSymbolPrefix+importPath, spec.Path.Pos())
		qualifiers[importQualifier(spec, importPath)] = true
	}
	if inDrivers {
		return
	}
	s.scanIdentifiers(path, file)
	s.scanQualifiedUses(path, file, qualifiers)
}

func (s *scanner) scanDriverTreeImport(path string, spec *ast.ImportSpec, importPath string) {
	if driverCompositionFile(path) || driverVendorForPath(path) == vendorDriverName(importPath) {
		return
	}
	s.hardFinding(path, importPath, spec.Path.Pos(), findCrossVendorImport)
}

func (s *scanner) scanIdentifiers(path string, file *ast.File) {
	packageName := file.Name.Pos()
	ast.Inspect(file, func(node ast.Node) bool {
		ident, ok := node.(*ast.Ident)
		if !ok || ident.Pos() == packageName || !hasVendorWord(ident.Name) {
			return true
		}
		s.add(path, ident.Name, ident.Pos())
		return true
	})
}

func (s *scanner) scanQualifiedUses(path string, file *ast.File, qualifiers map[string]bool) {
	ast.Inspect(file, func(node ast.Node) bool {
		selector, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		qualifier, ok := selector.X.(*ast.Ident)
		if ok && qualifiers[qualifier.Name] {
			s.add(path, useSymbolPrefix+qualifier.Name+"."+selector.Sel.Name, selector.Sel.Pos())
		}
		return true
	})
}

func (s *scanner) hardFinding(path, name string, pos token.Pos, kind findingKind) {
	position := s.fset.Position(pos)
	s.hardFindings = append(s.hardFindings, finding{
		path: path, name: name, line: position.Line, column: position.Column, kind: kind,
	})
}

func importQualifier(spec *ast.ImportSpec, importPath string) string {
	if spec.Name != nil {
		return spec.Name.Name
	}
	if slash := strings.LastIndexByte(importPath, '/'); slash >= 0 {
		return importPath[slash+1:]
	}
	return importPath
}

func driverCompositionFile(path string) bool {
	switch path {
	case driversPrefix + "catalog.go",
		driversPrefix + "catalog_fixture.go",
		driversPrefix + "catalog_fixture_off.go":
		return true
	}
	return false
}

func driverVendorForPath(path string) string {
	rest := strings.TrimPrefix(path, driversPrefix)
	first, _, _ := strings.Cut(rest, "/")
	return first
}

func vendorDriverName(importPath string) string {
	index := strings.Index(importPath, driversPrefix)
	if index < 0 {
		return ""
	}
	rest := importPath[index+len(driversPrefix):]
	first, _, _ := strings.Cut(rest, "/")
	return first
}

func (s *scanner) add(path, symbol string, pos token.Pos) {
	position := s.fset.Position(pos)
	key := inventoryKey{path: path, symbol: symbol}
	observed := s.inventory[key]
	if observed == nil {
		observed = &observedSymbol{}
		s.inventory[key] = observed
	}
	observed.positions = append(observed.positions, sourcePosition{line: position.Line, column: position.Column})
}

func hasVendorWord(identifier string) bool {
	for _, word := range identifierWords(identifier) {
		if vendorWords[strings.ToLower(word)] {
			return true
		}
	}
	return false
}

func identifierWords(identifier string) []string {
	var words []string
	for _, piece := range strings.Split(identifier, "_") {
		if piece == "" {
			continue
		}
		runes := []rune(piece)
		start := 0
		for i := 1; i < len(runes); i++ {
			if camelBoundary(runes, i) {
				words = append(words, string(runes[start:i]))
				start = i
			}
		}
		words = append(words, string(runes[start:]))
	}
	return words
}

func camelBoundary(runes []rune, i int) bool {
	previous, current := runes[i-1], runes[i]
	if unicode.IsLetter(previous) && unicode.IsDigit(current) || unicode.IsDigit(previous) && unicode.IsLetter(current) {
		return true
	}
	if (unicode.IsLower(previous) || unicode.IsDigit(previous)) && unicode.IsUpper(current) {
		return true
	}
	return unicode.IsUpper(previous) && unicode.IsUpper(current) && i+1 < len(runes) && unicode.IsLower(runes[i+1])
}

func vendorDriverImport(importPath string) bool {
	marker := driversPrefix
	index := strings.Index(importPath, marker)
	if index < 0 {
		return false
	}
	rest := importPath[index+len(marker):]
	first, _, _ := strings.Cut(rest, "/")
	return vendorWords[first]
}

func compareInventory(observed inventory, allowed allowances) []finding {
	var findings []finding
	for key, use := range observed {
		allowance, ok := allowed[key]
		if !ok {
			for _, position := range use.positions {
				findings = append(findings, unallowedFinding(key, position))
			}
			continue
		}
		if allowance.count != len(use.positions) {
			position := use.positions[0]
			findings = append(findings, countFinding(key, position, allowance.count, len(use.positions)))
		}
	}
	for key, allowance := range allowed {
		if _, ok := observed[key]; !ok {
			findings = append(findings, countFinding(key, sourcePosition{line: 1, column: 1}, allowance.count, 0))
		}
	}
	return findings
}

func unallowedFinding(key inventoryKey, position sourcePosition) finding {
	kind := findIdentifier
	name := key.symbol
	if strings.HasPrefix(name, importSymbolPrefix) {
		kind = findImport
		name = strings.TrimPrefix(name, importSymbolPrefix)
	}
	if strings.HasPrefix(name, useSymbolPrefix) {
		kind = findUse
		name = strings.TrimPrefix(name, useSymbolPrefix)
	}
	return finding{
		path: key.path, name: name, line: position.line, column: position.column, kind: kind,
	}
}

func countFinding(key inventoryKey, position sourcePosition, expected, actual int) finding {
	return finding{
		path: key.path, name: key.symbol, line: position.line, column: position.column,
		kind: findCount, expected: expected, actual: actual,
	}
}

func lessFinding(a, b finding) bool {
	if a.path != b.path {
		return a.path < b.path
	}
	if a.line != b.line {
		return a.line < b.line
	}
	if a.column != b.column {
		return a.column < b.column
	}
	return a.name < b.name
}

func skippedDir(name string) bool {
	switch name {
	case ".git", ".cache", "dist", "node_modules", "testdata", "vendor":
		return true
	}
	return false
}

type allowance struct {
	reason string
	count  int
}

type allowances map[inventoryKey]allowance

func readAllowlist(root *os.Root) (allowances, error) {
	data, err := root.ReadFile(allowlistName)
	if err != nil {
		return nil, fmt.Errorf("read allowlist: %w", err)
	}
	allowed := allowances{}
	for number, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) != 4 || strings.TrimSpace(parts[3]) == "" {
			return nil, fmt.Errorf(
				"%s:%d: allowlist entries need file, identifier, count, and reason separated by tabs",
				allowlistName, number+1,
			)
		}
		name := strings.TrimSpace(parts[0])
		symbol := parts[1]
		count, err := strconv.Atoi(strings.TrimSpace(parts[2]))
		if err != nil || count < 1 {
			return nil, fmt.Errorf("%s:%d: allowlist count for %q must be a positive integer", allowlistName, number+1, symbol)
		}
		reason := strings.TrimSpace(parts[3])
		if strings.HasPrefix(strings.ToUpper(reason), "TODO") {
			return nil, fmt.Errorf("%s:%d: replace the generated TODO reason for %q", allowlistName, number+1, symbol)
		}
		if nameErr := validAllowlistName(name); nameErr != nil {
			return nil, fmt.Errorf("%s:%d: %v", allowlistName, number+1, nameErr)
		}
		if symbolErr := validAllowlistSymbol(symbol); symbolErr != nil {
			return nil, fmt.Errorf("%s:%d: %v", allowlistName, number+1, symbolErr)
		}
		key := inventoryKey{path: name, symbol: symbol}
		if _, duplicate := allowed[key]; duplicate {
			return nil, fmt.Errorf("%s:%d: duplicate allowlist entry %q in %s", allowlistName, number+1, symbol, name)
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
		allowed[key] = allowance{count: count, reason: reason}
	}
	return allowed, nil
}

func validAllowlistName(name string) error {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") {
		return fmt.Errorf("invalid allowlist path %q", name)
	}
	if strings.HasPrefix(name, driversPrefix) {
		return fmt.Errorf("%s is inside the driver tree; driver files are not inventory exceptions", name)
	}
	if strings.HasSuffix(name, "_test.go") {
		return fmt.Errorf("%s is a test file; tests are outside this check", name)
	}
	if !strings.HasSuffix(name, ".go") {
		return fmt.Errorf("%s is not a Go file", name)
	}
	return nil
}

func validAllowlistSymbol(symbol string) error {
	if strings.HasPrefix(symbol, importSymbolPrefix) {
		importPath := strings.TrimPrefix(symbol, importSymbolPrefix)
		if !vendorDriverImport(importPath) {
			return fmt.Errorf("%q is not a direct claude, codex, or devin driver import", importPath)
		}
		return nil
	}
	if strings.HasPrefix(symbol, useSymbolPrefix) {
		return validUseSymbol(strings.TrimPrefix(symbol, useSymbolPrefix))
	}
	if !token.IsIdentifier(symbol) {
		return fmt.Errorf("%q is not a Go identifier", symbol)
	}
	if !hasVendorWord(symbol) {
		return fmt.Errorf("%q does not contain a vendor-name identifier word", symbol)
	}
	return nil
}

func validUseSymbol(reference string) error {
	qualifier, name, found := strings.Cut(reference, ".")
	if !found || !token.IsIdentifier(qualifier) || !token.IsIdentifier(name) {
		return fmt.Errorf("@use:%q is not a qualifier and referenced name", reference)
	}
	return nil
}

func writeAllowlist(rootName string) (int, error) {
	root, err := os.OpenRoot(filepath.Clean(rootName))
	if err != nil {
		return 0, fmt.Errorf("open repository root: %w", err)
	}
	defer func() { _ = root.Close() }()
	observed, _, _, err := scanRoot(root)
	if err != nil {
		return 0, err
	}
	reasons := readAllowlistReasons(root)
	keys := sortedInventoryKeys(observed)
	var content strings.Builder
	content.WriteString("# Generated inventory of vendor-name identifiers and direct vendor-driver imports\n")
	content.WriteString("# outside the drivers.\n")
	content.WriteString("# Regenerate counts with: go run ./scripts/vendorlint -write-allowlist\n")
	content.WriteString("# Replace every generated TODO reason with the architectural reason for that exception.\n")
	content.WriteString("# <file><TAB><identifier, @import:path, or @use:qualifier.name><TAB><occurrences><TAB><reason>\n")
	for _, key := range keys {
		reason := reasons[key]
		if reason == "" {
			reason = generatedReason
		}
		fmt.Fprintf(&content, "%s\t%s\t%d\t%s\n", key.path, key.symbol, len(observed[key].positions), reason)
	}
	if err := root.WriteFile(allowlistName, []byte(content.String()), 0600); err != nil {
		return 0, fmt.Errorf("write allowlist: %w", err)
	}
	return len(keys), nil
}

func readAllowlistReasons(root *os.Root) map[inventoryKey]string {
	reasons := map[inventoryKey]string{}
	data, err := root.ReadFile(allowlistName)
	if err != nil {
		return reasons
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) != 4 {
			continue
		}
		key := inventoryKey{path: strings.TrimSpace(parts[0]), symbol: parts[1]}
		reasons[key] = strings.TrimSpace(parts[3])
	}
	return reasons
}

func sortedInventoryKeys(observed inventory) []inventoryKey {
	keys := make([]inventoryKey, 0, len(observed))
	for key := range observed {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].path != keys[j].path {
			return keys[i].path < keys[j].path
		}
		return keys[i].symbol < keys[j].symbol
	})
	return keys
}
