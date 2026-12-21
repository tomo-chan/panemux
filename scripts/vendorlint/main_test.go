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

func TestRejectsVendorDriverImportsOutsideDrivers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source string
		want   string
	}{
		{
			"explicit vendor-named alias",
			"package sample\n\nimport claudeDriver \"example.invalid/neutral\"\n\nvar neutral = claudeDriver.Driver{}\n",
			"claudeDriver",
		},
		{
			"review reproduction alias",
			"package sample\n\nimport claudedriver \"panemux/internal/adapters/drivers/claude\"\n\n" +
				"var neutral = claudedriver.Registration\n",
			"vendor driver import \"panemux/internal/adapters/drivers/claude\"",
		},
		{
			"unaliased qualifier",
			"package sample\n\nimport \"panemux/internal/adapters/drivers/claude\"\n\nvar neutral = claude.Registration\n",
			"vendor driver import \"panemux/internal/adapters/drivers/claude\"",
		},
		{
			"dot import",
			"package sample\n\nimport . \"panemux/internal/adapters/drivers/codex\"\n\nvar neutral = Registration\n",
			"vendor driver import \"panemux/internal/adapters/drivers/codex\"",
		},
		{
			"neutral alias",
			"package sample\n\nimport driver \"panemux/internal/adapters/drivers/devin\"\n\nvar neutral = driver.Registration\n",
			"vendor driver import \"panemux/internal/adapters/drivers/devin\"",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, _, stderr := runFixture(t, map[string]string{"sample.go": tc.source}, ptr(""))
			if status != 1 || !strings.Contains(stderr, tc.want) {
				t.Fatalf("status %d, want %q in stderr:\n%s", status, tc.want, stderr)
			}
		})
	}
}

func TestDriverCompositionInsideDriversMayImportVendorDrivers(t *testing.T) {
	status, stdout, stderr := runFixture(t, map[string]string{
		"internal/adapters/drivers/catalog.go": `package drivers

import (
	"panemux/internal/adapters/drivers/claude"
	"panemux/internal/adapters/drivers/codex"
	"panemux/internal/adapters/drivers/devin"
)

var neutral = []any{claude.Registration, codex.Registration, devin.Registration}
`,
	}, ptr(""))
	if status != 0 {
		t.Fatalf("status %d, stdout %s, stderr %s", status, stdout, stderr)
	}
}

func TestDriverRejectsAnotherVendorsDriverImport(t *testing.T) {
	status, _, stderr := runFixture(t, map[string]string{
		"internal/adapters/drivers/codex/cross_vendor_probe.go": `package codex

import claudedriver "panemux/internal/adapters/drivers/claude"

var crossVendorUse = claudedriver.Registration
`,
	}, ptr(""))
	if status != 1 || !strings.Contains(stderr, "crosses the vendor driver boundary") {
		t.Fatalf("status %d, stderr %s", status, stderr)
	}
}

func TestDriverCompositionPackageDoesNotExemptUnrelatedFiles(t *testing.T) {
	status, _, stderr := runFixture(t, map[string]string{
		"internal/adapters/drivers/cross_vendor_probe.go": `package drivers

import "panemux/internal/adapters/drivers/claude"

var crossVendorUse = claude.Registration
`,
	}, ptr(""))
	if status != 1 || !strings.Contains(stderr, "crosses the vendor driver boundary") {
		t.Fatalf("status %d, stderr %s", status, stderr)
	}
}

func TestDriverMayImportItsOwnVendorDriverPackage(t *testing.T) {
	status, stdout, stderr := runFixture(t, map[string]string{
		"internal/adapters/drivers/claude/helper/probe.go": `package helper

import "panemux/internal/adapters/drivers/claude"

var ownVendorUse = claude.Registration
`,
	}, ptr(""))
	if status != 0 {
		t.Fatalf("status %d, stdout %s, stderr %s", status, stdout, stderr)
	}
}

func TestAuditedVendorDriverImportMayBeAllowlisted(t *testing.T) {
	allowlist := "sample.go\t@import:panemux/internal/adapters/drivers/claude\t1\t" +
		"Known parser reuse while the working-directory boundary is later work.\n" +
		"sample.go\t@use:driver.ParseState\t1\t" +
		"Known parser reuse while the working-directory boundary is later work.\n"
	status, stdout, stderr := runFixture(t, map[string]string{
		"sample.go": "package sample\n\nimport driver \"panemux/internal/adapters/drivers/claude\"\n\n" +
			"var neutral = driver.ParseState\n",
	}, &allowlist)
	if status != 0 {
		t.Fatalf("status %d, stdout %s, stderr %s", status, stdout, stderr)
	}
}

func TestAllowlistedDriverImportCountsQualifiedUses(t *testing.T) {
	allowlist := "sample.go\t@import:panemux/internal/adapters/drivers/claude\t1\tKnown parser reuse.\n" +
		"sample.go\t@use:claudedriver.Registration\t2\tKnown parser reuse.\n"
	status, stdout, stderr := runFixture(t, map[string]string{
		"sample.go": "package sample\n\nimport claudedriver \"panemux/internal/adapters/drivers/claude\"\n\n" +
			"var probeOne = claudedriver.Registration\n" +
			"var probeTwo = claudedriver.Registration\n",
	}, &allowlist)
	if status != 0 {
		t.Fatalf("status %d, stdout %s, stderr %s", status, stdout, stderr)
	}
}

func TestShadowedDriverQualifierUsesAreNotDriverAPI(t *testing.T) {
	allowlist := "sample.go\t@import:panemux/internal/adapters/drivers/claude\t1\tKnown parser reuse.\n" +
		"sample.go\t@use:driver.Registration\t1\tKnown parser reuse.\n"
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"sample.go": "package sample\n\nimport driver \"panemux/internal/adapters/drivers/claude\"\n\n" +
			"var actualDriverUse = driver.Registration\n\n" +
			"func localShadow() {\n" +
			"\tdriver := struct{ Registration int }{Registration: 1}\n" +
			"\t_ = driver.Registration\n" +
			"}\n",
		"scripts/vendorlint/allowlist.txt": allowlist,
	})
	runOnce := func() (int, string, string) {
		var stdout, stderr bytes.Buffer
		status := run([]string{root}, &stdout, &stderr)
		return status, stdout.String(), stderr.String()
	}
	status, stdout, stderr := runOnce()
	if status != 0 {
		t.Fatalf("shadowed use: status %d, stdout %s, stderr %s", status, stdout, stderr)
	}

	writeFiles(t, root, map[string]string{
		"sample.go": "package sample\n\nimport driver \"panemux/internal/adapters/drivers/claude\"\n\n" +
			"var actualDriverUse = driver.Registration\n" +
			"var secondActualDriverUse = driver.Registration\n",
	})
	status, _, stderr = runOnce()
	want := "@use:driver.Registration\" expects 1 occurrences but found 2"
	if status != 1 || !strings.Contains(stderr, want) {
		t.Fatalf("second real use: status %d, want %q in stderr:\n%s", status, want, stderr)
	}
}

func TestAddedQualifiedDriverUseFailsTheInventory(t *testing.T) {
	allowlist := "sample.go\t@import:panemux/internal/adapters/drivers/claude\t1\tKnown parser reuse.\n" +
		"sample.go\t@use:claudedriver.Registration\t1\tKnown parser reuse.\n"
	status, _, stderr := runFixture(t, map[string]string{
		"sample.go": "package sample\n\nimport claudedriver \"panemux/internal/adapters/drivers/claude\"\n\n" +
			"var probeOne = claudedriver.Registration\n" +
			"var probeTwo = claudedriver.Registration\n",
	}, &allowlist)
	want := "@use:claudedriver.Registration\" expects 1 occurrences but found 2"
	if status != 1 || !strings.Contains(stderr, want) {
		t.Fatalf("status %d, want %q in stderr:\n%s", status, want, stderr)
	}
}

func TestNewQualifiedDriverUseFailsWithoutAnInventoryRow(t *testing.T) {
	allowlist := "sample.go\t@import:panemux/internal/adapters/drivers/claude\t1\tKnown parser reuse.\n" +
		"sample.go\t@use:claudedriver.Registration\t1\tKnown parser reuse.\n"
	status, _, stderr := runFixture(t, map[string]string{
		"sample.go": "package sample\n\nimport claudedriver \"panemux/internal/adapters/drivers/claude\"\n\n" +
			"var probeOne = claudedriver.Registration\n" +
			"var probeTwo = claudedriver.ParseState\n",
	}, &allowlist)
	if status != 1 || !strings.Contains(stderr, "driver API use \"claudedriver.ParseState\"") {
		t.Fatalf("status %d, stderr %s", status, stderr)
	}
}

func TestStaleQualifiedDriverUseFailsTheInventory(t *testing.T) {
	allowlist := "sample.go\t@import:panemux/internal/adapters/drivers/claude\t1\tKnown parser reuse.\n" +
		"sample.go\t@use:claudedriver.Registration\t1\tKnown parser reuse.\n"
	status, _, stderr := runFixture(t, map[string]string{
		"sample.go": "package sample\n\nimport claudedriver \"panemux/internal/adapters/drivers/claude\"\n\n" +
			"var neutral = 1\n",
	}, &allowlist)
	want := "@use:claudedriver.Registration\" expects 1 occurrences but found 0"
	if status != 1 || !strings.Contains(stderr, want) {
		t.Fatalf("status %d, want %q in stderr:\n%s", status, want, stderr)
	}
}

func TestUnaliasedDriverQualifierUseIsInventoried(t *testing.T) {
	allowlist := "sample.go\t@import:panemux/internal/adapters/drivers/claude\t1\tKnown parser reuse.\n" +
		"sample.go\t@use:claude.Registration\t1\tKnown parser reuse.\n" +
		"sample.go\tclaude\t1\tKnown parser reuse.\n"
	status, stdout, stderr := runFixture(t, map[string]string{
		"sample.go": "package sample\n\nimport \"panemux/internal/adapters/drivers/claude\"\n\n" +
			"var neutral = claude.Registration\n",
	}, &allowlist)
	if status != 0 {
		t.Fatalf("status %d, stdout %s, stderr %s", status, stdout, stderr)
	}
}

func TestDotImportedVendorDriverCannotBeInventoried(t *testing.T) {
	allowlist := "sample.go\t@import:panemux/internal/adapters/drivers/codex\t1\tKnown parser reuse.\n"
	status, _, stderr := runFixture(t, map[string]string{
		"sample.go": "package sample\n\nimport . \"panemux/internal/adapters/drivers/codex\"\n\n" +
			"var neutral = Registration\n",
	}, &allowlist)
	if status != 1 || !strings.Contains(stderr, "cannot be inventoried") {
		t.Fatalf("status %d, stderr %s", status, stderr)
	}
}

func TestAllowlistRejectsIdentifiersMissingFromTheInventory(t *testing.T) {
	allowlist := "sample.go\texistingCodexAlias\t1\tExisting compatibility alias.\n"
	status, _, stderr := runFixture(t, map[string]string{
		"sample.go": `package sample

const existingCodexAlias = "old coupling"
const newlyAddedClaudeLaunchDetails = "new coupling"
`,
	}, &allowlist)
	if status != 1 || !strings.Contains(stderr, "newlyAddedClaudeLaunchDetails") {
		t.Fatalf("status %d, stderr %s", status, stderr)
	}
	if strings.Contains(stderr, "existingCodexAlias") {
		t.Fatalf("recorded identifier reported:\n%s", stderr)
	}
}

func TestAllowlistCountsMustMatchTheInventory(t *testing.T) {
	allowlist := "sample.go\texistingCodexAlias\t1\tExisting compatibility alias.\n"
	status, _, stderr := runFixture(t, map[string]string{
		"sample.go": "package sample\n\nconst existingCodexAlias = \"old coupling\"\nvar again = existingCodexAlias\n",
	}, &allowlist)
	if status != 1 || !strings.Contains(stderr, "expects 1 occurrences but found 2") {
		t.Fatalf("status %d, stderr %s", status, stderr)
	}
}

func TestVendorDriverImportCountsMustMatchTheInventory(t *testing.T) {
	allowlist := "sample.go\t@import:panemux/internal/adapters/drivers/claude\t2\tKnown parser reuse.\n"
	status, _, stderr := runFixture(t, map[string]string{
		"sample.go": "package sample\n\nimport driver \"panemux/internal/adapters/drivers/claude\"\n\n" +
			"var neutral = driver.ParseState\n",
	}, &allowlist)
	want := "vendor driver import \"panemux/internal/adapters/drivers/claude\" " +
		"expects 2 occurrences but found 1"
	if status != 1 || !strings.Contains(stderr, want) {
		t.Fatalf("status %d, stderr %s", status, stderr)
	}
}

func TestVendorNamesMatchWholeIdentifierWords(t *testing.T) {
	status, stdout, stderr := runFixture(t, map[string]string{
		"sample.go": "package sample\n\nfunc decodex() {}\nfunc devInfo() {}\n",
	}, ptr(""))
	if status != 0 {
		t.Fatalf("neutral lookalikes: status %d, stdout %s, stderr %s", status, stdout, stderr)
	}

	for _, name := range []string{
		"Claude", "CODEX", "devinSession", "agent_claude", "myCodexJob",
		"claude2Session", "codex3Runner", "claude2",
	} {
		t.Run(name, func(t *testing.T) {
			status, _, stderr := runFixture(t, map[string]string{
				"sample.go": "package sample\n\nfunc " + name + "() {}\n",
			}, ptr(""))
			if status != 1 || !strings.Contains(stderr, name) {
				t.Fatalf("status %d, want %q in stderr:\n%s", status, name, stderr)
			}
		})
	}
}

func TestWriteAllowlistRegeneratesCountsAndPreservesReasons(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"sample.go": "package sample\n\nimport claudedriver \"panemux/internal/adapters/drivers/claude\"\n\n" +
			"var registration = claudedriver.Registration\n" +
			"const existingCodexAlias = \"old coupling\"\n" +
			"var again = existingCodexAlias\n" +
			"const newlyAddedClaudeLaunchDetails = \"new coupling\"\n",
		"other.go": "package sample\n\nconst devinOther = \"other\"\n",
		"internal/adapters/drivers/codex/driver.go": "package codex\n\nconst codexDriver = \"driver\"\n",
		"scripts/vendorlint/allowlist.txt": "sample.go\texistingCodexAlias\t99\tExisting compatibility alias.\n" +
			"sample.go\t@use:claudedriver.Registration\t99\tKnown driver API reuse.\n" +
			"sample.go\tlegacy file-granular reason no longer read\n",
	})
	var stdout, stderr bytes.Buffer
	status := run([]string{"-write-allowlist", root}, &stdout, &stderr)
	if status != 0 {
		t.Fatalf("status %d, stdout %s, stderr %s", status, stdout.String(), stderr.String())
	}
	data, err := os.ReadFile(filepath.Join(root, "scripts/vendorlint/allowlist.txt"))
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	for _, want := range []string{
		"sample.go\t@import:panemux/internal/adapters/drivers/claude\t1\tTODO:",
		"sample.go\t@use:claudedriver.Registration\t1\tKnown driver API reuse.",
		"sample.go\texistingCodexAlias\t2\tExisting compatibility alias.",
		"sample.go\tnewlyAddedClaudeLaunchDetails\t1\tTODO:",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("generated allowlist lacks %q:\n%s", want, content)
		}
	}
	if strings.Contains(content, "codexDriver") {
		t.Fatalf("driver identifiers do not belong in the allowlist:\n%s", content)
	}
	if !strings.Contains(content, "other.go\tdevinOther\t1\tTODO:") {
		t.Errorf("generated allowlist lacks the second file's inventory:\n%s", content)
	}
}

func TestWriteAllowlistFailsClosed(t *testing.T) {
	t.Run("missing root", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		status := run([]string{"-write-allowlist", filepath.Join(t.TempDir(), "missing")}, &stdout, &stderr)
		if status != 1 || !strings.Contains(stderr.String(), "open repository root") {
			t.Fatalf("status %d, stderr %s", status, stderr.String())
		}
	})
	t.Run("no Go files", func(t *testing.T) {
		root := t.TempDir()
		var stdout, stderr bytes.Buffer
		status := run([]string{"-write-allowlist", root}, &stdout, &stderr)
		if status != 1 || !strings.Contains(stderr.String(), "no production Go files") {
			t.Fatalf("status %d, stderr %s", status, stderr.String())
		}
	})
	t.Run("missing allowlist directory", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{"sample.go": "package sample\n\nconst codexName = \"x\"\n"})
		var stdout, stderr bytes.Buffer
		status := run([]string{"-write-allowlist", root}, &stdout, &stderr)
		if status != 1 || !strings.Contains(stderr.String(), "write allowlist") {
			t.Fatalf("status %d, stderr %s", status, stderr.String())
		}
	})
	t.Run("unknown flag", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		status := run([]string{"-unknown"}, &stdout, &stderr)
		if status != 1 || !strings.Contains(stderr.String(), "flag provided but not defined") {
			t.Fatalf("status %d, stderr %s", status, stderr.String())
		}
	})
}

func TestPackageClausesAreOutsideTheIdentifierScope(t *testing.T) {
	status, stdout, stderr := runFixture(t, map[string]string{
		"sample.go": "package codex\n\nfunc neutral() {}\n",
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

func TestAllowlistPermitsOnlyInventoriedSymbols(t *testing.T) {
	allowlist := "internal/agent/registry.go\tClaude\t1\tPublic stable agent ID constants.\n"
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
		{"reason required", ptr("sample.go\tClaude\t1\n"), "reason"},
		{"invalid count", ptr("sample.go\tClaude\tone\tKnown compatibility alias.\n"), "positive integer"},
		{"stale entry", ptr("absent.go\tClaude\t1\tKnown old file.\n"), "does not exist"},
		{"test file entry", ptr("sample_test.go\tCodex\t1\tTests are outside the check.\n"), "test"},
		{"driver entry", ptr("internal/adapters/drivers/claude/driver.go\tClaude\t1\tAlready allowed.\n"), "drivers"},
		{"duplicate", ptr("sample.go\tClaude\t1\tOne.\nsample.go\tClaude\t1\tTwo.\n"), "duplicate"},
		{"invalid path", ptr("../sample.go\tClaude\t1\tOutside the root.\n"), "invalid allowlist path"},
		{"not Go", ptr("sample.txt\tClaude\t1\tNot scanned.\n"), "not a Go file"},
		{"not an identifier", ptr("sample.go\tnot-an-identifier\t1\tNot Go syntax.\n"), "not a Go identifier"},
		{"not a vendor word", ptr("sample.go\tneutral\t1\tNo exception is needed.\n"), "vendor-name"},
		{
			"not a vendor driver import",
			ptr("sample.go\t@import:example.invalid/claude\t1\tNot the repository driver.\n"),
			"driver import",
		},
		{
			"use without a referenced name",
			ptr("sample.go\t@use:driver\t1\tNot a qualified reference.\n"),
			"qualifier and referenced name",
		},
		{
			"use with an invalid referenced name",
			ptr("sample.go\t@use:driver.not-an-identifier\t1\tNot a qualified reference.\n"),
			"qualifier and referenced name",
		},
		{"generated TODO reason", ptr("sample.go\tClaude\t1\tTODO: explain later.\n"), "TODO"},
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
	allowlist := "sample.go\tClaude\t1\tUsed to own a compatibility alias.\n"
	status, _, stderr := runFixture(t, map[string]string{"sample.go": "package sample\n"}, &allowlist)
	if status != 1 || !strings.Contains(stderr, "expects 1 occurrences but found 0") {
		t.Fatalf("status %d, stderr %s", status, stderr)
	}
}

func TestAllowlistRejectsADirectory(t *testing.T) {
	allowlist := "sample.go\tClaude\t1\tA directory is not one production file.\n"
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
	scan := scanner{root: root, fset: token.NewFileSet(), inventory: inventory{}}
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
	claude := finding{path: "a.go", line: 1, column: 1, name: "Claude"}
	codex := finding{path: "a.go", line: 1, column: 1, name: "Codex"}
	if !lessFinding(claude, codex) {
		t.Fatal("name ordering")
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
