package cmd

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/project-starkite/starkite/libkite"
	"github.com/spf13/cobra"
)

func TestReplExit(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(".exit\n"))
	cmd.SetOut(&bytes.Buffer{})

	err := startRepl(cmd, nil)
	if err != nil {
		t.Fatalf("expected nil error on .exit, got: %v", err)
	}
}

func TestReplQuit(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(".quit\n"))
	cmd.SetOut(&bytes.Buffer{})

	err := startRepl(cmd, nil)
	if err != nil {
		t.Fatalf("expected nil error on .quit, got: %v", err)
	}
}

func TestReplEvalLines(t *testing.T) {
	cmd := &cobra.Command{}
	input := "x = 10\ny = 20\nz = x + y\n.exit\n"
	cmd.SetIn(strings.NewReader(input))
	cmd.SetOut(&bytes.Buffer{})

	err := startRepl(cmd, nil)
	if err != nil {
		t.Fatalf("expected nil error during evaluation, got: %v", err)
	}
}

func TestReplExitError(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader("exit(3)\n"))
	cmd.SetOut(&bytes.Buffer{})

	err := startRepl(cmd, nil)
	if err == nil {
		t.Fatal("expected ExitError, got nil")
	}
	var exitErr *libkite.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected *libkite.ExitError, got %T: %v", err, err)
	}
	if exitErr.Code != 3 {
		t.Fatalf("expected exit code 3, got %d", exitErr.Code)
	}
}

func TestReplMultiline(t *testing.T) {
	cmd := &cobra.Command{}
	input := "def add(a, b):\n    return a + b\n\nres = add(2, 3)\n.exit\n"
	cmd.SetIn(strings.NewReader(input))
	cmd.SetOut(&bytes.Buffer{})

	err := startRepl(cmd, nil)
	if err != nil {
		t.Fatalf("expected nil error in multiline execution, got: %v", err)
	}
}

func TestReplEOFWithoutNewline(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader("exit(7)"))
	cmd.SetOut(&bytes.Buffer{})

	err := startRepl(cmd, nil)
	exitErr, ok := errors.AsType[*libkite.ExitError](err)
	if !ok || exitErr.Code != 7 {
		t.Fatalf("expected *libkite.ExitError with code 7 on EOF without newline, got %T (%v)", err, err)
	}
}

func TestReplEndsWithBlockColon(t *testing.T) {
	tests := []struct {
		line string
		want bool
	}{
		{`def f():`, true},
		{`def f(): # open block:`, true},
		{`x = "a:"`, false},
		{`x = 'a:'`, false},
		{`x = "escaped \":" # end`, false},
		{`x = 1 # note:`, false},
		{`if cond: return 1`, false},
	}
	for _, tc := range tests {
		if got := endsWithBlockColon(tc.line); got != tc.want {
			t.Errorf("endsWithBlockColon(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}
