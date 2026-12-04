package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/project-starkite/starkite/basekite/version"
	"github.com/project-starkite/starkite/libkite"
	"github.com/spf13/cobra"
)

var replCmd = &cobra.Command{
	Use:   "repl",
	Short: "Start an interactive REPL",
	Long: `Start an interactive Read-Eval-Print-Loop (REPL) for starkite.

The REPL allows you to execute Starlark code interactively, test commands,
and explore the starkite API.

Special commands:
  .help     - Show help
  .exit     - Exit the REPL
  .clear    - Clear the screen
  .vars     - Show defined variables

Examples:
  # Start REPL
  kite repl

  # In REPL
  >>> result = exec("hostname")
  >>> print(result.value)
`,
	RunE: startRepl,
}

func init() {
	rootCmd.AddCommand(replCmd)
}

func startRepl(cmd *cobra.Command, args []string) error {
	// Create and populate variable store before sandboxing
	// (allows the Go runtime to load defaults from ~/.starkite/config.yaml).
	varStore, err := loadVarStore()
	if err != nil {
		return err
	}

	parentCtx := commandContext(cmd)
	if handled, err := MaybeHandoffToSandbox(parentCtx); handled || err != nil {
		return err
	}

	profile, err := ResolveActiveProfile()
	if err != nil {
		return err
	}
	perms := profile.CompilePermissions()
	envMap, _, err := ResolveRuntimeEnv(&profile)
	if err != nil {
		return err
	}

	// Create module config
	moduleConfig := &libkite.ModuleConfig{
		DryRun:   dryRun,
		Debug:    debugMode,
		VarStore: varStore,
		Env:      envMap,
	}

	// Create registry with all modules
	registry := NewRegistry(moduleConfig)

	// Create runtime configuration
	cfg := &libkite.Config{
		ScriptPath:  "<repl>",
		Debug:       debugMode,
		DryRun:      dryRun,
		VarStore:    varStore,
		Permissions: perms,
		Registry:    registry,
		Env:         envMap,
	}

	// Create runtime
	rt, err := libkite.New(cfg)
	if err != nil {
		return fmt.Errorf("failed to create runtime: %w", err)
	}
	defer rt.Close()

	// Print welcome message
	fmt.Printf("starkite %s - Starlark Controller\n", version.Version)
	fmt.Println("Type .help for help, .exit to quit")
	fmt.Println()

	reader := bufio.NewReader(cmd.InOrStdin())
	var multilineBuffer strings.Builder
	inMultiline := false

	for {
		// Print prompt
		if inMultiline {
			fmt.Print("... ")
		} else {
			fmt.Print(">>> ")
		}

		// Read line
		rawLine, err := reader.ReadString('\n')
		eof := errors.Is(err, io.EOF)
		if err != nil && !eof {
			fmt.Println()
			break
		}
		if eof && rawLine == "" {
			if inMultiline && multilineBuffer.Len() > 0 {
				code := multilineBuffer.String()
				multilineBuffer.Reset()
				inMultiline = false
				if fragErr := executeReplFragment(parentCtx, rt, code); fragErr != nil {
					return fragErr
				}
			}
			fmt.Println()
			break
		}
		line := strings.TrimRight(rawLine, "\r\n")

		// Handle special commands
		if !inMultiline {
			switch strings.TrimSpace(line) {
			case ".exit", ".quit":
				fmt.Println("Goodbye!")
				return nil
			case ".help":
				printReplHelp()
				if eof {
					fmt.Println()
					return nil
				}
				continue
			case ".clear":
				fmt.Print("\033[H\033[2J")
				if eof {
					fmt.Println()
					return nil
				}
				continue
			case ".vars":
				rt.PrintVariables()
				if eof {
					fmt.Println()
					return nil
				}
				continue
			case "":
				if eof {
					fmt.Println()
					return nil
				}
				continue
			}
		}

		// Handle multiline input
		if before, ok := strings.CutSuffix(line, "\\"); ok {
			multilineBuffer.WriteString(before)
			multilineBuffer.WriteString("\n")
			inMultiline = true
			if eof {
				code := multilineBuffer.String()
				multilineBuffer.Reset()
				inMultiline = false
				if fragErr := executeReplFragment(parentCtx, rt, code); fragErr != nil {
					return fragErr
				}
				fmt.Println()
				break
			}
			continue
		}

		// Check for block start (ends with unquoted, uncommented :)
		trimmed := strings.TrimSpace(line)
		if endsWithBlockColon(line) && !inMultiline {
			multilineBuffer.WriteString(line)
			multilineBuffer.WriteString("\n")
			inMultiline = true
			if eof {
				code := multilineBuffer.String()
				multilineBuffer.Reset()
				inMultiline = false
				if fragErr := executeReplFragment(parentCtx, rt, code); fragErr != nil {
					return fragErr
				}
				fmt.Println()
				break
			}
			continue
		}

		// In multiline mode, empty line (or EOF after last indented line) ends the block
		if inMultiline {
			if trimmed == "" {
				code := multilineBuffer.String()
				multilineBuffer.Reset()
				inMultiline = false
				if fragErr := executeReplFragment(parentCtx, rt, code); fragErr != nil {
					return fragErr
				}
				if eof {
					fmt.Println()
					break
				}
				continue
			}
			multilineBuffer.WriteString(line)
			multilineBuffer.WriteString("\n")
			if eof {
				code := multilineBuffer.String()
				multilineBuffer.Reset()
				inMultiline = false
				if fragErr := executeReplFragment(parentCtx, rt, code); fragErr != nil {
					return fragErr
				}
				fmt.Println()
				break
			}
			continue
		}

		// Execute single line
		if fragErr := executeReplFragment(parentCtx, rt, line); fragErr != nil {
			return fragErr
		}
		if eof {
			fmt.Println()
			break
		}
	}

	return nil
}

func executeReplFragment(parentCtx context.Context, rt *libkite.Runtime, code string) error {
	ctx, cancel := execContext(parentCtx, timeout)
	err := rt.ExecuteRepl(ctx, code)
	cancel()
	if err != nil {
		if exitErr, ok := errors.AsType[*libkite.ExitError](err); ok {
			return exitErr
		}
		fmt.Printf("Error: %v\n", err)
	}
	return nil
}

// endsWithBlockColon reports whether a REPL input line ends with a colon outside
// string literals and trailing comments.
func endsWithBlockColon(line string) bool {
	var quote byte
	escaped := false
	codeEnd := len(line)
	for i := range len(line) {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if ch == '\\' {
				escaped = true
			} else if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '#' {
			codeEnd = i
			break
		}
	}
	return strings.HasSuffix(strings.TrimSpace(line[:codeEnd]), ":")
}

func printReplHelp() {
	fmt.Print(`
starkite REPL Commands:
  .help     Show this help message
  .exit     Exit the REPL
  .quit     Exit the REPL
  .clear    Clear the screen
  .vars     Show all defined variables

Built-in Modules:
  os        Local system operations (exec, env, hostname)
  ssh       Execute commands on remote machines via SSH

Built-in Functions:
  print()           Print to stdout
  printf()          Formatted print
  sprintf()         Format a string
  env()             Get environment variable
  setenv()          Set environment variable
  json.encode()     Encode to JSON
  json.decode()     Decode from JSON
  yaml.encode()     Encode to YAML
  yaml.decode()     Decode from YAML
  strings.*         String manipulation functions
  time.*            Time functions
  fs.path()         Path object for file operations

Examples:
  >>> result = exec("hostname")
  >>> print(result.value)
  >>> hosts = ["host1", "host2"]
  >>> for h in hosts:
  ...     print(h)
  ...
`)
}
