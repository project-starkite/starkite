package sandbox

import (
	"reflect"
	"strings"
	"testing"
)

// parseWindowsCommandLine implements Win32 CommandLineToArgvW tokenization rules
// in pure Go so FuzzBuildWindowsCommandLine executes on all host operating systems.
func parseWindowsCommandLine(cmdLine string) []string {
	var args []string
	n := len(cmdLine)
	i := 0

	// argv[0]: quote toggles literal quote mode without backslash unescaping.
	var first strings.Builder
	inQuotes := false
	for i < n {
		c := cmdLine[i]
		if c == '"' {
			inQuotes = !inQuotes
			i++
			continue
		}
		if (c == ' ' || c == '\t') && !inQuotes {
			break
		}
		first.WriteByte(c)
		i++
	}
	args = append(args, first.String())

	for {
		for i < n && (cmdLine[i] == ' ' || cmdLine[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}

		var cur strings.Builder
		inQuotes = false
		for i < n {
			c := cmdLine[i]
			if !inQuotes && (c == ' ' || c == '\t') {
				break
			}
			if c == '\\' {
				slashes := 0
				for i < n && cmdLine[i] == '\\' {
					slashes++
					i++
				}
				if i < n && cmdLine[i] == '"' {
					for range slashes / 2 {
						cur.WriteByte('\\')
					}
					if slashes%2 == 0 {
						inQuotes = !inQuotes
					} else {
						cur.WriteByte('"')
					}
					i++
					continue
				}
				for range slashes {
					cur.WriteByte('\\')
				}
				continue
			}
			if c == '"' {
				if inQuotes && i+1 < n && cmdLine[i+1] == '"' {
					cur.WriteByte('"')
					i += 2
					continue
				}
				inQuotes = !inQuotes
				i++
				continue
			}
			cur.WriteByte(c)
			i++
		}
		args = append(args, cur.String())
	}

	return args
}

// FuzzBuildWindowsCommandLine verifies that Win32 command line assembly enforces
// NUL/quote safety on argv[0] and losslessly round-trips arbitrary argument slices.
func FuzzBuildWindowsCommandLine(f *testing.F) {
	f.Add(`C:\Program Files\Starkite\kite.exe`, "run", `arg with spaces`, `tail\`)
	f.Add(`kite.exe`, "", `"quoted"`, `C:\dir\"sub"\file`)
	f.Add(`C:\bin\tool.exe`, `--var`, `x="a b" \ c\\`, `café`)
	f.Add(`"bad.exe`, "ok", "", "")
	f.Add("", "arg", "", "")
	f.Add("kite.exe", "bad\x00arg", "x", "y")

	f.Fuzz(func(t *testing.T, exePath, arg1, arg2, arg3 string) {
		args := []string{arg1, arg2, arg3}
		cmdLine, err := formatWindowsCommandLine(exePath, args)

		hasNul := strings.IndexByte(exePath, 0) != -1 ||
			strings.IndexByte(arg1, 0) != -1 ||
			strings.IndexByte(arg2, 0) != -1 ||
			strings.IndexByte(arg3, 0) != -1

		if exePath == "" || hasNul || strings.ContainsRune(exePath, '"') {
			if err == nil {
				t.Fatalf("expected error for invalid exePath=%q args=%q, got cmdLine=%q", exePath, args, cmdLine)
			}
			return
		}
		if err != nil {
			t.Fatalf("unexpected error for valid inputs exePath=%q args=%q: %v", exePath, args, err)
		}

		parsed := parseWindowsCommandLine(cmdLine)
		if len(parsed) != len(args)+1 {
			t.Fatalf("argument count mismatch: got %d (%q) from %q for args=%q", len(parsed), parsed, cmdLine, args)
		}
		if !reflect.DeepEqual(parsed[1:], args) {
			t.Fatalf("args round-trip mismatch:\n  cmdLine: %q\n  got:     %#v\n  want:    %#v", cmdLine, parsed[1:], args)
		}
		// Valid filesystem executable paths cannot end with a trailing backslash while containing spaces.
		if !(strings.ContainsAny(exePath, " \t") && strings.HasSuffix(exePath, `\`)) {
			if parsed[0] != exePath {
				t.Fatalf("exePath round-trip mismatch: got %q, want %q (cmdLine=%q)", parsed[0], exePath, cmdLine)
			}
		}
	})
}
