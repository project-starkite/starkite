package libkite

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// TestResult represents the result of a test execution.
type TestResult struct {
	Name     string
	Passed   bool
	Skipped  bool
	Duration time.Duration
	Error    error
}

// TestConfig holds test execution configuration.
type TestConfig struct {
	// Filter is a substring to match test names (empty = run all)
	Filter string
	// Verbose enables verbose output
	Verbose bool
}

// ExecuteTests finds and runs all test_* functions.
func (rt *Runtime) ExecuteTests(ctx context.Context, code string) ([]TestResult, error) {
	return rt.ExecuteTestsWithConfig(ctx, code, TestConfig{})
}

// ExecuteTestsWithConfig finds and runs test_* functions with configuration.
// A module-level exit() returns *ExitError to the caller. An exit() inside a
// test function fails that test with a visible message (not a silent exit).
func (rt *Runtime) ExecuteTestsWithConfig(ctx context.Context, code string, cfg TestConfig) ([]TestResult, error) {
	execCtx, releaseCtx := rt.bindExecContext(ctx)
	defer releaseCtx()
	defer rt.runDeferred()

	scriptPath := rt.config.ScriptPath
	if scriptPath == "" {
		scriptPath = "<test>"
	}

	rt.mu.Lock()
	if rt.threadCancelled {
		rt.thread = rt.NewThread("libkite")
		rt.threadCancelled = false
	}
	thread := rt.thread
	rt.mu.Unlock()

	predecl := rt.snapshotPredecl()

	stop := watchCtx(execCtx, thread)
	globals, err := starlark.ExecFileOptions(
		&syntax.FileOptions{},
		thread,
		scriptPath,
		code,
		predecl,
	)
	stop()

	if err != nil {
		if exitCode, ok := unwrapExit(err); ok {
			if exitCode != 0 {
				return nil, &ExitError{Code: exitCode}
			}
			return nil, nil
		}
		return nil, err
	}

	// Collect test functions and sort by name for consistent ordering
	var testNames []string
	testFuncs := make(map[string]starlark.Callable)
	var setupFn, teardownFn starlark.Callable

	for name, val := range globals {
		if fn, ok := val.(starlark.Callable); ok {
			switch name {
			case "setup":
				setupFn = fn
			case "teardown":
				teardownFn = fn
			default:
				if len(name) > 5 && name[:5] == "test_" {
					// Apply filter if specified
					if cfg.Filter == "" || strings.Contains(name, cfg.Filter) {
						testNames = append(testNames, name)
						testFuncs[name] = fn
					}
				}
			}
		}
	}

	// Sort test names for consistent ordering
	slices.Sort(testNames)

	// Run tests
	var results []TestResult
	for _, name := range testNames {
		fn := testFuncs[name]
		result := rt.runTest(execCtx, name, fn, setupFn, teardownFn)
		results = append(results, result)
	}

	return results, nil
}

func (rt *Runtime) runTest(ctx context.Context, name string, fn, setupFn, teardownFn starlark.Callable) TestResult {
	start := time.Now()

	// Run setup if defined
	if setupFn != nil {
		setupThread := rt.NewThread("setup:" + name)
		SetThreadContext(setupThread, ctx)
		stopSetup := watchCtx(ctx, setupThread)
		_, setupErr := starlark.Call(setupThread, setupFn, nil, nil)
		stopSetup()
		if setupErr != nil {
			return TestResult{
				Name:     name,
				Passed:   false,
				Duration: time.Since(start),
				Error:    fmt.Errorf("setup failed: %w", setupErr),
			}
		}
	}

	// Run the test with ctx wired so a runaway or canceled test stops promptly.
	testThread := rt.NewThread("test:" + name)
	SetThreadContext(testThread, ctx)
	stopWatch := watchCtx(ctx, testThread)
	_, err := starlark.Call(testThread, fn, nil, nil)
	stopWatch()

	// Run teardown if defined (always runs, even if test failed or ctx timed out)
	if teardownFn != nil {
		baseCtx := ctx
		if baseCtx == nil {
			baseCtx = context.Background()
		}
		tdCtx, tdCancel := context.WithTimeout(context.WithoutCancel(baseCtx), 30*time.Second)
		tdThread := rt.NewThread("teardown:" + name)
		SetThreadContext(tdThread, tdCtx)
		stopTD := watchCtx(tdCtx, tdThread)
		_, teardownErr := starlark.Call(tdThread, teardownFn, nil, nil)
		stopTD()
		tdCancel()
		if teardownErr != nil {
			// If test passed but teardown failed, report teardown error
			if err == nil {
				err = fmt.Errorf("teardown failed: %w", teardownErr)
			}
		}
	}

	if err != nil {
		// exit() inside a test becomes a visible failure, not a silent exit.
		if exitCode, ok := unwrapExit(err); ok {
			return TestResult{
				Name:     name,
				Passed:   false,
				Duration: time.Since(start),
				Error:    fmt.Errorf("test called exit(%d): %w", exitCode, &ExitError{Code: exitCode}),
			}
		}
		if skipErr, ok := errors.AsType[*SkipError](err); ok {
			return TestResult{
				Name:     name,
				Passed:   true,
				Skipped:  true,
				Duration: time.Since(start),
				Error:    skipErr,
			}
		}
		// Check for wrapped skip error in Starlark error
		if strings.Contains(err.Error(), "test skipped") {
			return TestResult{
				Name:     name,
				Passed:   true,
				Skipped:  true,
				Duration: time.Since(start),
				Error:    err,
			}
		}
	}

	return TestResult{
		Name:     name,
		Passed:   err == nil,
		Duration: time.Since(start),
		Error:    err,
	}
}
