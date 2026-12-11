package cmd

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/project-starkite/starkite/basekite/varstore"
	"github.com/project-starkite/starkite/libkite"
	"github.com/project-starkite/starkite/libkite/sandbox"
	"github.com/spf13/cobra"
	"go.starlark.net/starlark"
)

var (
	testVerbose  bool
	testParallel int
	testFilter   string
)

var testCmd = &cobra.Command{
	Use:   "test <path>",
	Short: "Run starkite tests",
	Long: `Run test scripts in the specified directory.

Test files should end with _test.star and contain functions prefixed with test_.
Tests can optionally define setup() and teardown() functions that run before
and after each test.

Test functions:
  test_*()    - Test functions (required)
  setup()     - Runs before each test (optional)
  teardown()  - Runs after each test (optional)

Built-in test functions:
  assert(condition, message)  - Fail if condition is false
  skip()                      - Skip the current test
  skip("reason")              - Skip with a reason

Examples:
  # Run all tests in a directory
  kite test ./tests/

  # Run a single test file
  kite test ./tests/math_test.star

  # Run tests with verbose output
  kite test ./tests/ --verbose

  # Run tests matching a pattern
  kite test ./tests/ --run string

  # Run test files in parallel
  kite test ./tests/ --parallel 4
`,
	Args: cobra.ExactArgs(1),
	RunE: runTests,
}

func init() {
	testCmd.Flags().BoolVarP(&testVerbose, "verbose", "v", false, "Verbose test output")
	testCmd.Flags().IntVarP(&testParallel, "parallel", "p", 1, "Number of parallel test file runners")
	testCmd.Flags().StringVar(&testFilter, "run", "", "Run only tests matching this substring")
	rootCmd.AddCommand(testCmd)
}

type testResult struct {
	Name     string
	File     string
	Passed   bool
	Skipped  bool
	Duration time.Duration
	Error    string
}

func runTests(cmd *cobra.Command, args []string) error {
	testPath := args[0]

	// Find all test files
	testFiles, err := findTestFiles(testPath)
	if err != nil {
		return fmt.Errorf("failed to find test files: %w", err)
	}

	if len(testFiles) == 0 {
		fmt.Println("No test files found")
		return nil
	}

	fmt.Printf("Found %d test file(s)\n", len(testFiles))
	if testFilter != "" {
		fmt.Printf("Filter: %s\n", testFilter)
	}

	// Sandbox engagement for `kite test`: each test file runs in its own
	// sandbox process. When the parent invocation has a sandbox engaged
	// AND the user gave a directory of multiple files, fork one child
	// kite per file, each with the sandbox engaged via env var. The
	// single-file path is handled by MaybeHandoffToSandbox below — that
	// produces one sandbox for that one file, which is the same outcome.
	parentCtx := commandContext(cmd)

	profile, err := GetSandbox()
	if err != nil {
		return err
	}
	insideSandbox := os.Getenv(sandbox.InsideEnvVar) == "1"
	if !profile.IsZero() && !insideSandbox && len(testFiles) > 1 && !isRunningInTest() {
		return runTestFilesInSandbox(parentCtx, testFiles)
	}

	varStore, err := loadVarStore()
	if err != nil {
		return err
	}

	activeProfile, err := ResolveActiveProfile()
	if err != nil {
		return err
	}
	perms := activeProfile.CompilePermissions()

	if len(testFiles) == 1 {
		if handled, err := MaybeHandoffToSandboxWithScript(parentCtx, testFiles[0], nil); handled || err != nil {
			return err
		}
	} else {
		if handled, err := MaybeHandoffToSandbox(parentCtx); handled || err != nil {
			return err
		}
	}

	startTime := time.Now()
	var results []testResult

	if testParallel > 1 && len(testFiles) > 1 {
		// Run test files in parallel
		results = runTestFilesParallel(parentCtx, testFiles, testParallel, perms, varStore)
	} else {
		// Run test files sequentially
		for _, testFile := range testFiles {
			fileResults := runTestFile(parentCtx, testFile, perms, varStore, nil)
			results = append(results, fileResults...)
		}
	}

	// Print summary
	elapsed := time.Since(startTime)
	printTestSummary(results, elapsed)

	// Return error if any tests failed
	for _, r := range results {
		if !r.Passed && !r.Skipped {
			return fmt.Errorf("tests failed")
		}
	}

	return nil
}

type fileTestOutcome struct {
	results []testResult
	output  string
}

func runTestFilesParallel(ctx context.Context, testFiles []string, workers int, perms *libkite.PermissionConfig, varStore *varstore.Vars) []testResult {
	if workers <= 0 {
		workers = 1
	}
	if workers > len(testFiles) {
		workers = len(testFiles)
	}

	type indexedFile struct {
		idx  int
		path string
	}
	work := make(chan indexedFile, len(testFiles))
	for i, f := range testFiles {
		work <- indexedFile{idx: i, path: f}
	}
	close(work)

	outcomes := make([]fileTestOutcome, len(testFiles))
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for item := range work {
				var buf bytes.Buffer
				res := runTestFile(ctx, item.path, perms, varStore, &buf)
				outcomes[item.idx] = fileTestOutcome{
					results: res,
					output:  buf.String(),
				}
			}
		})
	}
	wg.Wait()

	var allResults []testResult
	for _, out := range outcomes {
		if out.output != "" {
			fmt.Print(out.output)
		}
		allResults = append(allResults, out.results...)
	}

	return allResults
}

func findTestFiles(path string) ([]string, error) {
	var files []string

	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}

	if !info.IsDir() {
		// Single file - allow any .star file for direct testing
		if strings.HasSuffix(path, ".star") {
			return []string{path}, nil
		}
		return nil, fmt.Errorf("not a .star file: %s", path)
	}

	// Walk directory
	err = filepath.Walk(path, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && strings.HasSuffix(p, "_test.star") {
			files = append(files, p)
		}
		return nil
	})

	return files, err
}

func runTestFile(parentCtx context.Context, testFile string, perms *libkite.PermissionConfig, varStore *varstore.Vars, out io.Writer) []testResult {
	if out == nil {
		out = os.Stdout
	}
	if testVerbose {
		fmt.Fprintf(out, "Running %s\n", testFile)
	}

	// Read file
	content, err := os.ReadFile(testFile)
	if err != nil {
		return []testResult{{
			Name:   testFile,
			File:   testFile,
			Passed: false,
			Error:  fmt.Sprintf("failed to read file: %v", err),
		}}
	}

	if varStore == nil {
		vs, err := loadVarStore()
		if err != nil {
			return []testResult{{
				Name:   testFile,
				File:   testFile,
				Passed: false,
				Error:  err.Error(),
			}}
		}
		varStore = vs
	}

	activeProf, err := ResolveActiveProfile()
	if err != nil {
		activeProf = sandbox.Profile{}
	}
	policy := activeProf.PolicySummary(envFlags, envInherit, testFile)
	envMap, _, _ := ResolveRuntimeEnv(&activeProf)

	var preloaded *libkite.StaticLoadClosure
	if testFile != "" {
		if closure, err := libkite.ResolveStaticLoadClosure(testFile, filepath.Dir(testFile), nil); err == nil {
			preloaded = closure
		}
	}

	// Create module config
	moduleConfig := &libkite.ModuleConfig{
		DryRun:   dryRun,
		Debug:    debugMode,
		TestMode: true,
		VarStore: varStore,
		Env:      envMap,
	}

	// Create registry with all modules
	registry := NewRegistry(moduleConfig)

	// Create runtime configuration
	cfg := &libkite.Config{
		ScriptPath:    testFile,
		Debug:         debugMode,
		DryRun:        dryRun,
		VarStore:      varStore,
		TestMode:      true,
		Permissions:   perms,
		SandboxPolicy: policy,
		Registry:      registry,
		Env:           envMap,
		Preloaded:     preloaded,
	}
	if out != os.Stdout {
		cfg.Print = func(_ *starlark.Thread, msg string) {
			fmt.Fprintln(out, msg)
		}
	}

	// Create runtime
	rt, err := libkite.New(cfg)
	if err != nil {
		return []testResult{{
			Name:   testFile,
			File:   testFile,
			Passed: false,
			Error:  fmt.Sprintf("failed to create runtime: %v", err),
		}}
	}
	defer rt.Close()

	ctx, cancel := execContext(parentCtx, timeout)
	defer cancel()

	// Execute and collect test results with filter
	testCfg := libkite.TestConfig{
		Filter:  testFilter,
		Verbose: testVerbose,
	}
	results, err := rt.ExecuteTestsWithConfig(ctx, string(content), testCfg)
	if err != nil {
		return []testResult{{
			Name:   testFile,
			File:   testFile,
			Passed: false,
			Error:  fmt.Sprintf("failed to execute tests: %v", err),
		}}
	}

	// Convert to testResult
	var testResults []testResult
	for _, r := range results {
		tr := testResult{
			Name:     r.Name,
			File:     testFile,
			Passed:   r.Passed,
			Skipped:  r.Skipped,
			Duration: r.Duration,
		}
		if r.Error != nil {
			tr.Error = r.Error.Error()
		}
		testResults = append(testResults, tr)

		// Print verbose output
		if testVerbose {
			if tr.Skipped {
				reason := ""
				if tr.Error != "" {
					reason = " (" + tr.Error + ")"
				}
				fmt.Fprintf(out, "  - %s [SKIPPED]%s\n", tr.Name, reason)
			} else if tr.Passed {
				fmt.Fprintf(out, "  ✓ %s (%s)\n", tr.Name, tr.Duration)
			} else {
				fmt.Fprintf(out, "  ✗ %s: %s\n", tr.Name, tr.Error)
			}
		}
	}

	return testResults
}

// runTestFilesInSandbox forks one child `kite test <file>` per test file,
// each running inside its own sandbox. This guarantees that test files do
// not share sandbox state (filesystem mutations in /tmp, in-sandbox
// listening ports, gVisor-internal kernel state).
//
// The sandbox profile value is forwarded via STARKITE_SANDBOX_PROFILE env var;
// the parent's --sandbox-profile flag (if any) is translated to the same env var
// on the child so the child's resolution path is identical to a direct invocation.
func runTestFilesInSandbox(ctx context.Context, testFiles []string) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolving kite binary: %w", err)
	}

	value := sandboxEngagementValue()
	if value == "" {
		// Defensive: the caller already checked profile.IsZero() == false.
		return fmt.Errorf("internal: sandbox profile resolved but no engagement value")
	}

	startTime := time.Now()
	failed := false

	workers := testParallel
	if workers <= 0 {
		workers = 1
	}
	if workers > len(testFiles) {
		workers = len(testFiles)
	}

	if workers == 1 {
		for _, file := range testFiles {
			if !runOneTestFileInSandbox(ctx, self, file, value, nil) {
				failed = true
			}
		}
	} else {
		type sandboxOutcome struct {
			ok     bool
			output string
		}
		outcomes := make([]sandboxOutcome, len(testFiles))
		sem := make(chan struct{}, workers)
		var wg sync.WaitGroup
		for idx, file := range testFiles {
			wg.Add(1)
			sem <- struct{}{}
			go func(i int, f string) {
				defer wg.Done()
				defer func() { <-sem }()
				var buf bytes.Buffer
				ok := runOneTestFileInSandbox(ctx, self, f, value, &buf)
				outcomes[i] = sandboxOutcome{ok: ok, output: buf.String()}
			}(idx, file)
		}
		wg.Wait()
		for _, out := range outcomes {
			if out.output != "" {
				fmt.Print(out.output)
			}
			if !out.ok {
				failed = true
			}
		}
	}

	elapsed := time.Since(startTime).Round(time.Millisecond)
	fmt.Println(strings.Repeat("=", 60))
	fmt.Printf("Total: %s across %d file(s)\n", elapsed, len(testFiles))
	fmt.Println(strings.Repeat("=", 60))

	if failed {
		return fmt.Errorf("tests failed")
	}
	return nil
}

func runOneTestFileInSandbox(ctx context.Context, kiteBin, file, sandboxValue string, out io.Writer) bool {
	if out == nil {
		fmt.Printf("\n--- %s ---\n", file)
	} else {
		fmt.Fprintf(out, "\n--- %s ---\n", file)
	}
	absFile, err := filepath.Abs(file)
	if err != nil {
		absFile = file
	}
	args := childTestArgs(absFile)
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, kiteBin, args...)
	cmd.Dir = filepath.Dir(absFile)
	if out == nil {
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
	} else {
		cmd.Stdout = out
		cmd.Stderr = out
	}
	cmd.Env = append(os.Environ(), sandbox.ProfileEnvVar+"="+sandboxValue)
	if sandboxDriver != "" {
		cmd.Env = append(cmd.Env, sandbox.DriverEnvVar+"="+sandboxDriver)
	}
	return cmd.Run() == nil
}

// childTestArgs constructs the argv for a child `kite test <file>`
// invocation, forwarding the parent's flags so per-file behavior matches
// what the user requested. The sandbox flags are forwarded explicitly
// while per-run engagement is synchronized via environment variables.
// --parallel is also dropped: each child runs a single file.
func childTestArgs(file string) []string {
	args := []string{"test", file}
	if testVerbose {
		args = append(args, "--verbose")
	}
	if testFilter != "" {
		args = append(args, "--run", testFilter)
	}
	if f := rootCmd.PersistentFlags().Lookup("sandbox-enabled"); f != nil && f.Changed {
		args = append(args, fmt.Sprintf("--sandbox-enabled=%v", sandboxEnabled))
	} else if !sandboxEnabled {
		args = append(args, "--sandbox-enabled=false")
	}
	if sandboxProfile != "" {
		args = append(args, "--sandbox-profile", sandboxProfile)
	}
	if sandboxDriver != "" {
		args = append(args, "--sandbox-driver", sandboxDriver)
	}
	for _, m := range sandboxMounts {
		args = append(args, "--sandbox-mount", m)
	}
	for _, p := range sandboxPathRead {
		args = append(args, "--sandbox-path-read", p)
	}
	for _, p := range sandboxPathWrite {
		args = append(args, "--sandbox-path-write", p)
	}
	for _, c := range sandboxCallAllow {
		args = append(args, "--sandbox-call-allow", c)
	}
	for _, c := range sandboxCallDeny {
		args = append(args, "--sandbox-call-deny", c)
	}
	for _, x := range sandboxExecAllow {
		args = append(args, "--sandbox-exec-allow", x)
	}
	for _, x := range sandboxExecDeny {
		args = append(args, "--sandbox-exec-deny", x)
	}
	for _, a := range sandboxNetAllow {
		args = append(args, "--sandbox-net-allow="+a)
	}
	for _, d := range sandboxNetDeny {
		args = append(args, "--sandbox-net-deny="+d)
	}
	if sandboxNetMode != "" {
		args = append(args, "--sandbox-net-mode="+sandboxNetMode)
	}
	if sandboxMaxMemory != "" {
		args = append(args, "--sandbox-max-memory="+sandboxMaxMemory)
	}
	if debugMode {
		args = append(args, "--debug")
	}
	if dryRun {
		args = append(args, "--dry-run")
	}
	if timeout != 300 {
		args = append(args, "--timeout="+strconv.Itoa(timeout))
	}
	for _, v := range variables {
		args = append(args, "--var="+v)
	}
	for _, vf := range varFiles {
		absVF, err := filepath.Abs(vf)
		if err != nil {
			absVF = vf
		}
		args = append(args, "--var-file="+absVF)
	}
	for _, envArg := range envFlags {
		args = append(args, "--env="+envArg)
	}
	if envInherit {
		args = append(args, "--env-inherit")
	}
	return args
}

// sandboxEngagementValue returns whatever the user supplied to engage the
// sandbox: the --sandbox-profile flag value, the env var if no flag, or "default".
// Mirrors GetSandbox()'s precedence so children see the exact value the parent resolved against.
func sandboxEngagementValue() string {
	if sandboxProfile != "" {
		return sandboxProfile
	}
	if v := os.Getenv(sandbox.ProfileEnvVar); v != "" {
		return v
	}
	return sandbox.DefaultProfileName
}

func printTestSummary(results []testResult, elapsed time.Duration) {
	passed := 0
	failed := 0
	skipped := 0

	for _, r := range results {
		if r.Skipped {
			skipped++
		} else if r.Passed {
			passed++
		} else {
			failed++
		}
	}

	fmt.Println(strings.Repeat("=", 60))
	if skipped > 0 {
		fmt.Printf("Tests: %d passed, %d failed, %d skipped, %d total\n", passed, failed, skipped, len(results))
	} else {
		fmt.Printf("Tests: %d passed, %d failed, %d total\n", passed, failed, len(results))
	}
	fmt.Printf("Time:  %s\n", elapsed.Round(time.Millisecond))
	fmt.Println(strings.Repeat("=", 60))

	// Print failed tests
	if failed > 0 {
		fmt.Println("\nFailed tests:")
		for _, r := range results {
			if !r.Passed && !r.Skipped {
				fmt.Printf("  ✗ %s (%s)\n", r.Name, r.File)
				if r.Error != "" {
					fmt.Printf("    Error: %s\n", r.Error)
				}
			}
		}
	}
}
