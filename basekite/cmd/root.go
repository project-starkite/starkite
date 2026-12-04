package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/project-starkite/starkite/basekite/varstore"
	"github.com/project-starkite/starkite/basekite/version"
	"github.com/project-starkite/starkite/libkite"
	runtimemod "github.com/project-starkite/starkite/libkite/modules/runtime"
	"github.com/project-starkite/starkite/libkite/sandbox"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// ExecuteOptions configures edition-specific runtime hooks before running the CLI.
type ExecuteOptions struct {
	Edition                 string
	NewRegistry             func(*libkite.ModuleConfig) *libkite.Registry
	RegisterEditionCommands func(*cobra.Command)
}

var (
	// ErrSandboxNetRemoved is returned when the legacy --sandbox-net flag is passed.
	ErrSandboxNetRemoved = errors.New("flag '--sandbox-net' has been removed.\n  Network capabilities must be explicitly declared:\n    --sandbox-net-allow or --sandbox-net-allow=*  (allow unrestricted host network egress)\n    --sandbox-net-allow=<endpoint>                (allow specific destination host:port or CIDR)\n    --sandbox-net-deny or --sandbox-net-deny=*    (deny all network access / air-gapped)\n    --sandbox-net-deny=<endpoint>                 (deny specific destination host:port or CIDR)")

	// Global flags
	outputFormat   string
	debugMode      bool
	dryRun         bool
	timeout        int
	timeoutFromEnv bool
	variables      []string
	varFiles       []string

	// Sandbox flags
	sandboxEnabled   bool
	sandboxProfile   string
	sandboxDriver    string
	sandboxMounts    []string
	sandboxPathRead  []string
	sandboxPathWrite []string
	sandboxCallAllow []string
	sandboxCallDeny  []string
	sandboxExecAllow []string
	sandboxExecDeny  []string
	sandboxNetAllow  []string
	sandboxNetDeny   []string
	sandboxNetMode   string
	sandboxMaxMemory string

	// Environment flags
	envFlags   []string
	envInherit bool
)

var rootCmd = &cobra.Command{
	Use:   "kite [target]",
	Short: "Starkite - A powerful automation tool for cloud-native infrastructure",
	Long: `kite is the CLI for starkite, a powerful automation tool for cloud-native infrastructure.
It provides a unified scripting interface using Starlark, a Python-like language, to execute
commands across local machines, remote servers, containers, and Kubernetes clusters.

Examples:
  # Execute a script (these are equivalent)
  kite run ./deploy.star
  kite ./deploy.star
  ./deploy.star       # with shebang: #!/usr/bin/env kite

  # Run with sandboxing enabled (default)
  kite ./deploy.star
  kite ./deploy.star --sandbox-profile=sandbox-net
  kite ./deploy.star --sandbox-net-allow
  kite ./deploy.star --sandbox-path-read=/data

  # Run unconfined
  kite ./deploy.star --sandbox-enabled=false

  # Launch interactive REPL
  kite repl

  # Execute inline Starlark code
  kite eval 'print("Hello from Starlark!")'

  # Launch a native process under the sandbox engine
  kite exec -- /bin/echo "Hello from isolated sandbox"

  # Test starlark scripts
  kite test ./tests/
`,
	Version: version.String(),

	// SilenceUsage prevents cobra from printing usage text after RunE errors.
	// Cobra still prints usage for its own command-parsing errors (unknown
	// subcommand, missing args, unknown flags) because those are handled
	// before RunE runs.
	SilenceUsage: true,

	// SilenceErrors leaves error printing to Execute(), which suppresses
	// ExitError messages to avoid double-printing.
	SilenceErrors: true,
}

func init() {
	syncVersionMetadata()

	// Persistent flags (available to all commands)
	rootCmd.PersistentFlags().StringVarP(&outputFormat, "output", "o", "text", "Output format (text, json, yaml)")
	rootCmd.PersistentFlags().BoolVar(&debugMode, "debug", false, "Enable debug mode with detailed logging")
	rootCmd.PersistentFlags().BoolVar(&dryRun, "dry-run", false, "Preview commands without executing")
	rootCmd.PersistentFlags().IntVar(&timeout, "timeout", 300, "Script execution timeout in seconds")
	rootCmd.PersistentFlags().StringArrayVar(&variables, "var", nil, "Set script variable: --var key=value")
	rootCmd.PersistentFlags().StringArrayVar(&varFiles, "var-file", nil, "Load variables from YAML file: --var-file=values.yaml")

	// Sandbox flags
	rootCmd.PersistentFlags().BoolVar(&sandboxEnabled, "sandbox-enabled", true,
		"Enable sandbox confinement (default true; pass --sandbox-enabled=false to run unconfined)")
	rootCmd.PersistentFlags().StringVar(&sandboxProfile, "sandbox-profile", "",
		"Sandbox profile name: a built-in (deny-all|sandbox-path|sandbox-exec|sandbox-net|unconfined) or a profile in config.yaml")
	rootCmd.PersistentFlags().StringVar(&sandboxDriver, "sandbox-driver", "",
		"Sandbox execution driver (auto|landlock|seatbelt|windows|appcontainer|podman|docker|nerdctl|gvisor). Overrides the driver configured in the sandbox profile.")
	rootCmd.PersistentFlags().StringArrayVar(&sandboxMounts, "sandbox-mount", nil,
		"Mount host path or tmpfs into sandbox: <source>[:<dest>[:ro|rw]] or tmpfs:<dest> (repeatable)")
	rootCmd.PersistentFlags().StringArrayVar(&sandboxPathRead, "sandbox-path-read", nil,
		"Grant read access to host path (repeatable)")
	rootCmd.PersistentFlags().StringArrayVar(&sandboxPathWrite, "sandbox-path-write", nil,
		"Grant read and write access to host path (repeatable)")
	rootCmd.PersistentFlags().StringArrayVar(&sandboxCallAllow, "sandbox-call-allow", nil,
		"Allow Starlark API call pattern, e.g. os.env or http.* (repeatable)")
	rootCmd.PersistentFlags().StringArrayVar(&sandboxCallDeny, "sandbox-call-deny", nil,
		"Deny Starlark API call pattern (repeatable)")
	rootCmd.PersistentFlags().StringArrayVar(&sandboxExecAllow, "sandbox-exec-allow", nil,
		"Allow execution of binary name/path or '*' (repeatable, comma-separated)")
	rootCmd.PersistentFlags().StringArrayVar(&sandboxExecDeny, "sandbox-exec-deny", nil,
		"Deny execution of binary name/path (repeatable, comma-separated)")

	// SetFlagErrorFunc intercepts legacy removed flags like --sandbox-net and provides actionable guidance.
	rootCmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		if err == nil {
			return nil
		}
		errStr := err.Error()
		if strings.Contains(errStr, "--sandbox-net") || strings.Contains(errStr, "unknown flag: --sandbox-net") {
			return ErrSandboxNetRemoved
		}
		return err
	})

	rootCmd.PersistentFlags().StringArrayVar(&sandboxNetAllow, "sandbox-net-allow", nil,
		"Allow outbound network egress to endpoint(s) or '*' for unrestricted host networking (repeatable, comma-separated)")
	rootCmd.PersistentFlags().Lookup("sandbox-net-allow").NoOptDefVal = "*"

	rootCmd.PersistentFlags().StringArrayVar(&sandboxNetDeny, "sandbox-net-deny", nil,
		"Deny outbound network egress to endpoint(s) or '*' for complete air-gapping (repeatable, comma-separated)")
	rootCmd.PersistentFlags().Lookup("sandbox-net-deny").NoOptDefVal = "*"

	rootCmd.PersistentFlags().StringVar(&sandboxNetMode, "sandbox-net-mode", "",
		"Network confinement mode (host|loopback|none). Overrides sandbox profile network mode.")

	rootCmd.PersistentFlags().StringVar(&sandboxMaxMemory, "sandbox-max-memory", "",
		"Maximum memory limit for sandboxed process (e.g. 512MB, 2GB). Overrides sandbox profile max_memory.")

	// Environment flags
	rootCmd.PersistentFlags().StringArrayVarP(&envFlags, "env", "e", nil,
		"Set or forward environment variables (KEY=VALUE or KEY)")
	rootCmd.PersistentFlags().BoolVar(&envInherit, "env-inherit", false,
		"Inherit all host environment variables (bypasses zero-trust env scrubbing)")

	rootCmd.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		if cmd != nil && cmd.DisableFlagParsing {
			// Commands with DisableFlagParsing (run, exec) parse known root flags
			// inside RunE and invoke applyEnvDefaults() immediately afterwards.
			return nil
		}
		applyEnvDefaults()
		return nil
	}
}

func syncVersionMetadata() {
	rootCmd.Version = version.String()
	if runtimemod.Version == "dev" && version.Version != "" && version.Version != "0.0.1" {
		runtimemod.Version = version.Version
	}
}

// applyEnvDefaults applies STARKITE_* environment variables for any flag
// that wasn't explicitly set on the command line.
// Priority: CLI flags > env vars > defaults.
func applyEnvDefaults() {
	flags := rootCmd.PersistentFlags()
	timeoutFromEnv = false

	if !flags.Lookup("debug").Changed {
		if v := os.Getenv("STARKITE_DEBUG"); v == "1" || v == "true" {
			debugMode = true
			fmt.Fprintln(os.Stderr, "[DEBUG] Debug mode enabled via STARKITE_DEBUG")
		}
	}

	if !flags.Lookup("output").Changed {
		if v := os.Getenv("STARKITE_OUTPUT"); v != "" {
			outputFormat = v
		}
	}

	if !flags.Lookup("timeout").Changed {
		if v := os.Getenv("STARKITE_TIMEOUT"); v != "" {
			if t, err := strconv.Atoi(v); err == nil && t > 0 {
				timeout = t
				timeoutFromEnv = true
			}
		}
	}

	if !flags.Lookup("sandbox-profile").Changed {
		if v := os.Getenv(sandbox.ProfileEnvVar); v != "" {
			sandboxProfile = v
		}
	}

	if !flags.Lookup("sandbox-driver").Changed {
		if v := os.Getenv(sandbox.DriverEnvVar); v != "" {
			sandboxDriver = v
		}
	}
}

// RootCmd returns the root cobra command for edition command registration.
func RootCmd() *cobra.Command {
	return rootCmd
}

// isSubcommandName reports whether arg matches a registered subcommand or alias.
func isSubcommandName(arg string) bool {
	for _, c := range rootCmd.Commands() {
		if c.Name() == arg || c.HasAlias(arg) {
			return true
		}
	}
	return arg == "help" || arg == "completion"
}

func lookupPersistentFlag(flagSet *pflag.FlagSet, rawArg string) *pflag.Flag {
	name := strings.TrimLeft(strings.SplitN(rawArg, "=", 2)[0], "-")
	f := flagSet.Lookup(name)
	if f == nil && len(name) == 1 {
		f = flagSet.ShorthandLookup(name)
	}
	return f
}

func flagTakesNextArg(f *pflag.Flag, rawArg string) bool {
	return f != nil && !strings.Contains(rawArg, "=") && f.Value.Type() != "bool" && f.NoOptDefVal == ""
}

// needsImplicitRun reports whether args contain a run target as their first
// positional argument without an explicit subcommand.
func needsImplicitRun(args []string) bool {
	if len(args) <= 1 {
		return false
	}
	flags := rootCmd.PersistentFlags()
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return i+1 < len(args) && looksLikeRunTarget(args[i+1])
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			if flagTakesNextArg(lookupPersistentFlag(flags, arg), arg) {
				i++
			}
			continue
		}
		if isSubcommandName(arg) {
			return false
		}
		return looksLikeRunTarget(arg)
	}
	return false
}

// ExecuteWithOptions configures edition metadata/hooks and runs the CLI.
func ExecuteWithOptions(opts ExecuteOptions) int {
	if opts.Edition != "" {
		version.Edition = opts.Edition
	}
	if opts.NewRegistry != nil {
		NewRegistry = opts.NewRegistry
	}
	if opts.RegisterEditionCommands != nil {
		RegisterEditionCommands = opts.RegisterEditionCommands
	}
	syncVersionMetadata()
	return Execute()
}

// Execute runs the root command and returns the exit code.
func Execute() int {
	syncVersionMetadata()

	// Let edition binaries register their commands before execution.
	if RegisterEditionCommands != nil {
		RegisterEditionCommands(rootCmd)
	}

	// Implicit run: if a run target is specified without an explicit subcommand,
	// insert "run" so flag placement before or after the target works seamlessly.
	if needsImplicitRun(os.Args) {
		os.Args = append([]string{os.Args[0], "run"}, os.Args[1:]...)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := rootCmd.ExecuteContext(ctx); err != nil {
		// ExitError with code 0 — silent success (e.g. exit(0))
		if exitErr, ok := errors.AsType[*libkite.ExitError](err); ok {
			return exitErr.Code
		}

		// All other errors — print to stderr
		fmt.Fprintf(os.Stderr, "Error: %s\n", err)
		return exitCodeFromError(err)
	}
	return 0
}

// looksLikeRunTarget reports whether arg is something `kite run` can execute —
// a path reference (./, ../, /, .\, ..\, \), an installed namespace/name identity, or a
// .star argument — so it can be run without an explicit "run". Subcommand names
// never contain a slash or backslash, and malformed forms (e.g. a bare "file.star" missing
// its path prefix) still route to run so resolveRunTarget can produce the
// precise error.
func looksLikeRunTarget(arg string) bool {
	return libkite.IsPathRef(arg) || strings.Contains(arg, "/") || strings.Contains(arg, "\\") || strings.HasSuffix(arg, ".star")
}

// exitCodeFromError extracts an exit code from an error.
func exitCodeFromError(err error) int {
	if scriptErr, ok := errors.AsType[*libkite.ScriptError](err); ok {
		return scriptErr.ExitCode
	}
	if exitErr, ok := errors.AsType[*libkite.ExitError](err); ok {
		return exitErr.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return libkite.ExitTimeout
	}
	return 1
}

// GetOutputFormat returns the current output format.
func GetOutputFormat() string {
	return outputFormat
}

// IsDebugMode returns whether debug mode is enabled.
func IsDebugMode() bool {
	return debugMode
}

// IsDryRun returns whether dry-run mode is enabled.
func IsDryRun() bool {
	return dryRun
}

// GetTimeout returns the configured timeout.
func GetTimeout() int {
	return timeout
}

// CommandContext returns the command's context when available, or context.Background.
func CommandContext(cmd *cobra.Command) context.Context {
	if cmd != nil && cmd.Context() != nil {
		return cmd.Context()
	}
	return context.Background()
}

// CommandOut returns the command's output writer when available, or os.Stdout.
func CommandOut(cmd *cobra.Command) io.Writer {
	if cmd != nil {
		return cmd.OutOrStdout()
	}
	return os.Stdout
}

func commandContext(cmd *cobra.Command) context.Context {
	return CommandContext(cmd)
}

func execContextDuration(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if d <= 0 {
		return parent, func() {}
	}
	return context.WithTimeout(parent, d)
}

// execContext returns a context and cancel func derived from parent with the
// given timeout in seconds. A timeout of 0 or less preserves parent without a deadline.
func execContext(parent context.Context, timeoutSec int) (context.Context, context.CancelFunc) {
	return execContextDuration(parent, time.Duration(timeoutSec)*time.Second)
}

// GetVariables returns the configured variables.
func GetVariables() []string {
	return variables
}

// GetVarFiles returns the configured variable files.
func GetVarFiles() []string {
	return varFiles
}

// PrintDebug prints debug messages if debug mode is enabled.
func PrintDebug(format string, args ...any) {
	if debugMode {
		fmt.Fprintf(os.Stderr, "[DEBUG] "+format+"\n", args...)
	}
}

// loadVarStore builds the variable store every script-executing command uses,
// applying the documented priority order: environment (lowest), config-file
// defaults (~/.starkite/config.yaml, ./config.yaml), --var-file files, then
// --var flags (highest).
func loadVarStore() (*varstore.Vars, error) {
	vs := varstore.New()
	vs.LoadFromEnv()
	if err := vs.LoadDefaults(); err != nil {
		return nil, fmt.Errorf("failed to load default config: %w", err)
	}
	if err := vs.LoadFromFiles(varFiles); err != nil {
		return nil, fmt.Errorf("failed to load var files: %w", err)
	}
	if err := vs.LoadFromCLI(variables); err != nil {
		return nil, fmt.Errorf("failed to parse variables: %w", err)
	}
	return vs, nil
}
