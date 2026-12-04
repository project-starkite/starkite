package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/project-starkite/starkite/libkite"
	"go.starlark.net/syntax"
)

func TestParseStarlarkErrorsWindowsPath(t *testing.T) {
	// Fallback regex with Windows drive letter
	winErr := fmt.Errorf("C:\\projects\\app\\deploy.star:15:8: undefined: invalid_var")
	errs := parseStarlarkErrors("deploy.star", winErr)
	if len(errs) != 1 {
		t.Fatalf("expected 1 error, got %d", len(errs))
	}
	if errs[0].File != "C:\\projects\\app\\deploy.star" || errs[0].Line != 15 || errs[0].Column != 8 || errs[0].Message != "undefined: invalid_var" {
		t.Fatalf("unexpected error parsing Windows path: %+v", errs[0])
	}

	// syntax.Error direct extraction
	pos := syntax.MakePosition(nil, 42, 10)
	synErr := syntax.Error{Pos: pos, Msg: "got unexpected token"}
	errs = parseStarlarkErrors("test.star", synErr)
	if len(errs) != 1 {
		t.Fatalf("expected 1 error from syntax.Error, got %d", len(errs))
	}
	if errs[0].File != "test.star" || errs[0].Line != 42 || errs[0].Column != 10 || errs[0].Message != "got unexpected token" {
		t.Fatalf("unexpected error parsing syntax.Error: %+v", errs[0])
	}
}

func TestValidateExitCodes(t *testing.T) {
	dir := t.TempDir()

	validFile := filepath.Join(dir, "valid.star")
	if err := os.WriteFile(validFile, []byte("x = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}

	brokenFile := filepath.Join(dir, "broken.star")
	if err := os.WriteFile(brokenFile, []byte("x = ((\n"), 0644); err != nil {
		t.Fatal(err)
	}

	missingFile := filepath.Join(dir, "nonexistent.star")

	// Valid file -> nil error
	if err := runValidate(nil, []string{validFile}); err != nil {
		t.Fatalf("expected nil error for valid file, got: %v", err)
	}

	// Broken file -> ScriptError with ExitScriptError (1)
	err := runValidate(nil, []string{brokenFile})
	if err == nil {
		t.Fatal("expected error for syntax error file, got nil")
	}
	scriptErr, ok := errors.AsType[*libkite.ScriptError](err)
	if !ok {
		t.Fatalf("expected *libkite.ScriptError, got %T: %v", err, err)
	}
	if scriptErr.ExitCode != libkite.ExitScriptError {
		t.Fatalf("expected exit code %d (ExitScriptError), got %d", libkite.ExitScriptError, scriptErr.ExitCode)
	}

	// Missing file -> ScriptError with ExitFileError (2)
	err = runValidate(nil, []string{missingFile})
	if err == nil {
		t.Fatal("expected error for missing file, got nil")
	}
	scriptErr, ok = errors.AsType[*libkite.ScriptError](err)
	if !ok {
		t.Fatalf("expected *libkite.ScriptError, got %T: %v", err, err)
	}
	if scriptErr.ExitCode != libkite.ExitFileError {
		t.Fatalf("expected exit code %d (ExitFileError), got %d", libkite.ExitFileError, scriptErr.ExitCode)
	}
}

func TestWithinDirEdgeCases(t *testing.T) {
	dir := t.TempDir()

	// Child directory
	sub := filepath.Join(dir, "sub")
	if !withinDir(dir, sub) {
		t.Fatalf("withinDir(%q, %q) = false, want true", dir, sub)
	}

	// Same directory
	if !withinDir(dir, dir) {
		t.Fatalf("withinDir(%q, %q) = false, want true", dir, dir)
	}

	// Filename starting with .. inside dir (e.g. dir/..foo)
	dotDotFile := filepath.Join(dir, "..foo")
	if !withinDir(dir, dotDotFile) {
		t.Fatalf("withinDir(%q, %q) = false, want true for ..foo inside dir", dir, dotDotFile)
	}

	// Parent directory escape
	parentDir := filepath.Dir(dir)
	if withinDir(dir, parentDir) {
		t.Fatalf("withinDir(%q, %q) = true, want false for parent", dir, parentDir)
	}
}

func TestValidateLintAndStrict(t *testing.T) {
	dir := t.TempDir()

	cleanFile := filepath.Join(dir, "clean.star")
	if err := os.WriteFile(cleanFile, []byte("x = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}

	lintWarningFile := filepath.Join(dir, "lint_warn.star")
	if err := os.WriteFile(lintWarningFile, []byte("def main():\n    os.system(\"ls\")\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// 1. Without --lint: Warning file should pass validation without diagnostics
	validateLint = false
	validateStrict = false
	res, isFileErr := validateScript(lintWarningFile)
	if isFileErr || !res.Valid || len(res.Diagnostics) != 0 {
		t.Fatalf("expected clean pass without --lint, got %+v", res)
	}

	// 2. With --lint: Warning file should have diagnostics
	validateLint = true
	validateStrict = false
	res, isFileErr = validateScript(lintWarningFile)
	if isFileErr || !res.Valid || len(res.Diagnostics) == 0 {
		t.Fatalf("expected diagnostics with --lint, got %+v", res)
	}
	foundDeprecation := false
	for _, d := range res.Diagnostics {
		if d.Code == "L003" {
			foundDeprecation = true
			break
		}
	}
	if !foundDeprecation {
		t.Fatalf("expected L003 deprecation diagnostic, got %+v", res.Diagnostics)
	}

	// 3. With --lint (non-strict): runValidate should succeed (exit 0)
	validateLint = true
	validateStrict = false
	if err := runValidate(nil, []string{lintWarningFile}); err != nil {
		t.Fatalf("expected non-strict validate to succeed with warnings, got: %v", err)
	}

	// 4. With --lint --strict: runValidate should fail (exit 1) on warning
	validateLint = true
	validateStrict = true
	err := runValidate(nil, []string{lintWarningFile})
	if err == nil {
		t.Fatal("expected strict validate to fail on warnings, got nil")
	}
	scriptErr, ok := errors.AsType[*libkite.ScriptError](err)
	if !ok || scriptErr.ExitCode != libkite.ExitScriptError {
		t.Fatalf("expected ScriptError with ExitScriptError, got: %v", err)
	}

	// 4b. --strict without explicit --lint should imply --lint and fail on warning
	validateLint = false
	validateStrict = true
	if err := runValidate(nil, []string{lintWarningFile}); err == nil {
		t.Fatal("expected --strict without --lint to imply --lint and fail on warnings")
	}
	validateLint = true

	// 5. With --lint --strict on clean file: runValidate should succeed
	if err := runValidate(nil, []string{cleanFile}); err != nil {
		t.Fatalf("expected strict validate to pass on clean file, got: %v", err)
	}

	// 6. With --lint on file with error diagnostic: res.Valid should be false
	lintErrorFile := filepath.Join(dir, "lint_err.star")
	if err := os.WriteFile(lintErrorFile, []byte("load(\"bare.star\", \"x\")\n"), 0644); err != nil {
		t.Fatal(err)
	}
	validateLint = true
	validateStrict = false
	res, isFileErr = validateScript(lintErrorFile)
	if isFileErr || res.Valid || len(res.Diagnostics) == 0 {
		t.Fatalf("expected res.Valid=false on error diagnostic, got %+v", res)
	}
	err = runValidate(nil, []string{lintErrorFile})
	if err == nil {
		t.Fatal("expected runValidate to fail on error diagnostic, got nil")
	}

	// Reset flags
	validateLint = false
	validateStrict = false
}
