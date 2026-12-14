package lsp

import (
	"bytes"
	"fmt"
	"path/filepath"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/M31-Labs/starlsp"
	"go.starlark.net/syntax"

	"github.com/project-starkite/starkite/libkite/lint"
)

// conventionLints executes dialect convention, security, and static analysis lints
// against the parsed Starlark document.
func (h *Host) conventionLints(doc *starlsp.Document, file *syntax.File) []starlsp.Diagnostic {
	if file == nil || doc == nil {
		return nil
	}

	docPath := doc.Path()
	callerDir := filepath.Dir(docPath)
	opts := lint.DefaultOptions(callerDir)

	findings := lint.Lint(file, docPath, opts)
	if len(findings) == 0 {
		return nil
	}

	lines := bytes.Split(doc.Text(), []byte("\n"))
	out := make([]starlsp.Diagnostic, len(findings))
	for i, f := range findings {
		out[i] = starlsp.Diagnostic{
			Range: starlsp.Range{
				Start: runePosToLSP(lines, f.Range.Start),
				End:   runePosToLSP(lines, f.Range.End),
			},
			Severity: toLspSeverity(f.Severity),
			Source:   f.Source,
			Message:  fmt.Sprintf("[%s] %s", f.Code, f.Message),
		}
	}
	return out
}

// runePosToLSP converts a 1-based line and 1-based rune column (go.starlark.net/syntax)
// to a 0-based line and 0-based UTF-16 code-unit column for LSP diagnostics.
func runePosToLSP(lines [][]byte, pos lint.Position) starlsp.Position {
	lineIdx := max(pos.Line-1, 0)
	targetRune := max(pos.Column-1, 0)
	if lineIdx >= len(lines) {
		return starlsp.Position{Line: lineIdx, Character: targetRune}
	}

	line := bytes.TrimSuffix(lines[lineIdx], []byte("\r"))
	utf16Col := 0
	runeIdx := 0
	for len(line) > 0 && runeIdx < targetRune {
		r, size := utf8.DecodeRune(line)
		if size == 0 {
			break
		}
		if units := utf16.RuneLen(r); units == 2 {
			utf16Col += 2
		} else {
			utf16Col++
		}
		line = line[size:]
		runeIdx++
	}
	if runeIdx < targetRune {
		utf16Col += targetRune - runeIdx
	}
	return starlsp.Position{Line: lineIdx, Character: utf16Col}
}

func toLspSeverity(s lint.Severity) starlsp.DiagnosticSeverity {
	switch s {
	case lint.SeverityError:
		return starlsp.SeverityError
	case lint.SeverityWarning:
		return starlsp.SeverityWarning
	case lint.SeverityInformation:
		return starlsp.SeverityInformation
	case lint.SeverityHint:
		return starlsp.SeverityHint
	default:
		return starlsp.SeverityInformation
	}
}
