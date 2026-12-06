package sandbox

import (
	"fmt"
	"strings"
)

// escapeWindowsArg formats s as a single Win32 CommandLineToArgvW argument.
func escapeWindowsArg(s string) string {
	if len(s) == 0 {
		return `""`
	}
	needsBackslash := false
	hasSpace := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '\\':
			needsBackslash = true
		case ' ', '\t':
			hasSpace = true
		}
	}
	if !needsBackslash && !hasSpace {
		return s
	}

	var b strings.Builder
	b.Grow(len(s) + 4)
	if !needsBackslash {
		b.WriteByte('"')
		b.WriteString(s)
		b.WriteByte('"')
		return b.String()
	}

	if hasSpace {
		b.WriteByte('"')
	}
	slashes := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		default:
			slashes = 0
		case '\\':
			slashes++
		case '"':
			for range slashes {
				b.WriteByte('\\')
			}
			slashes = 0
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	if hasSpace {
		for range slashes {
			b.WriteByte('\\')
		}
		b.WriteByte('"')
	}
	return b.String()
}

// formatWindowsCommandLine builds a Win32 CreateProcessW command line from exePath and args.
func formatWindowsCommandLine(exePath string, args []string) (string, error) {
	if exePath == "" {
		return "", fmt.Errorf("sandbox: windows executable path cannot be empty")
	}
	if strings.IndexByte(exePath, 0) != -1 {
		return "", fmt.Errorf("sandbox: windows executable path contains embedded NUL byte")
	}
	if strings.ContainsRune(exePath, '"') {
		return "", fmt.Errorf("sandbox: windows executable path contains double quote")
	}

	var b strings.Builder
	b.Grow(len(exePath) + len(args)*16 + 8)
	b.WriteString(escapeWindowsArg(exePath))
	for i, arg := range args {
		if strings.IndexByte(arg, 0) != -1 {
			return "", fmt.Errorf("sandbox: windows argument[%d] contains embedded NUL byte", i)
		}
		b.WriteByte(' ')
		b.WriteString(escapeWindowsArg(arg))
	}
	return b.String(), nil
}
