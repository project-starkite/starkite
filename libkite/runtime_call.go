package libkite

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

var fallbackCallMu sync.Mutex

// WithCallLock executes fn while holding the runtime call lock for thread
// (reentrantly on the same thread so nested middleware or callback invocations
// never self-deadlock).
func WithCallLock(thread *starlark.Thread, fn func() error) error {
	if thread != nil {
		if held, _ := thread.Local(callLockHeldKey).(bool); held {
			return fn()
		}
	}

	mu := &fallbackCallMu
	if rt := GetRuntime(thread); rt != nil {
		mu = &rt.callMu
	}
	mu.Lock()
	defer mu.Unlock()

	if thread != nil {
		prevHeld := thread.Local(callLockHeldKey)
		thread.SetLocal(callLockHeldKey, true)
		defer thread.SetLocal(callLockHeldKey, prevHeld)
	}
	return fn()
}

// CallSafe invokes a Starlark callable on thread, serializing non-Builtin
// callables via the runtime's callMu so concurrent callbacks (such as HTTP,
// webhook, controller, or MCP handlers) cannot race on shared Starlark state.
func CallSafe(thread *starlark.Thread, fn starlark.Callable, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if _, isBuiltin := fn.(*starlark.Builtin); isBuiltin {
		return starlark.Call(thread, fn, args, kwargs)
	}
	var res starlark.Value
	var err error
	_ = WithCallLock(thread, func() error {
		res, err = starlark.Call(thread, fn, args, kwargs)
		return err
	})
	return res, err
}

// Execute runs a script. The ctx parameter cancels a running script: when
// ctx.Done() fires, the Starlark thread receives Cancel() and execution exits
// at the next safe point.
func (rt *Runtime) Execute(ctx context.Context, code string) error {
	rt.setupSignalHandling()
	defer rt.stopSignalHandling()

	execCtx, releaseCtx := rt.bindExecContext(ctx)
	defer releaseCtx()

	scriptPath := rt.config.ScriptPath
	if scriptPath == "" {
		scriptPath = "<script>"
	}

	opts := &syntax.FileOptions{}

	// Parse once so the file can be inspected for an explicit entry-point call
	// and then executed without reparsing.
	file, err := opts.Parse(scriptPath, code, 0)
	if err != nil {
		return err
	}
	callsEntry := rt.config.EntryPoint != "" && topLevelCallsFunc(file, rt.config.EntryPoint)

	// A module run requires an entry point; a library (no main) is not runnable.
	if rt.config.RequireEntryPoint && rt.config.EntryPoint != "" && !topLevelDefinesFunc(file, rt.config.EntryPoint) {
		return &ScriptError{
			Message:  fmt.Sprintf("%s is a library (defines no %s()) and cannot be run directly", scriptPath, rt.config.EntryPoint),
			ExitCode: ExitScriptError,
		}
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
	prog, err := starlark.FileProgram(file, predecl.Has)
	if err != nil {
		stop()
		return err
	}

	// Init runs the top-level code and returns the (unfrozen) globals.
	globals, err := prog.Init(thread, predecl)

	// Auto-invoke the entry point before the globals freeze, so it observes the
	// same mutable top-level state an explicit call would. Skipped when the
	// script already calls it, when none is configured, or when the binding is
	// not callable.
	if err == nil && rt.config.EntryPoint != "" {
		if fn, ok := globals[rt.config.EntryPoint].(starlark.Callable); ok {
			if callsEntry {
				rt.logger.Info("skipping automatic entry-point invocation: script calls it at top level",
					"entrypoint", rt.config.EntryPoint, "script", scriptPath)
			} else {
				_, err = starlark.Call(thread, fn, nil, nil)
			}
		}
	}
	stop()

	globals.Freeze()

	// Drain signal listener deterministically before invoking Starlark signal and defer hooks.
	rt.stopSignalHandling()
	receivedSig := rt.takeReceivedSignal()
	if receivedSig != nil {
		rt.runSignalHandler(receivedSig)
	}

	// Run deferred functions in LIFO order
	rt.runDeferred()

	if err != nil {
		if code, ok := unwrapExit(err); ok {
			if code != 0 {
				return &ExitError{Code: code}
			}
			return nil
		}
		if sigCode := signalExitCode(receivedSig); sigCode != 0 {
			return &ExitError{Code: sigCode}
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(execCtx.Err(), context.DeadlineExceeded) {
			return NewScriptError("script timed out", ExitTimeout, err)
		}
		if evalErr, ok := errors.AsType[*starlark.EvalError](err); ok {
			return NewScriptError("script error", ExitScriptError, evalErr)
		}
		return err
	}
	if sigCode := signalExitCode(receivedSig); sigCode != 0 {
		return &ExitError{Code: sigCode}
	}

	return nil
}

// topLevelCallsFunc reports whether the file has a top-level statement that is
// a bare call to the named function, e.g. `main()`. It inspects only direct
// top-level statements; calls nested in control flow or made through an alias
// are not detected.
func topLevelCallsFunc(file *syntax.File, name string) bool {
	for _, stmt := range file.Stmts {
		exprStmt, ok := stmt.(*syntax.ExprStmt)
		if !ok {
			continue
		}
		call, ok := exprStmt.X.(*syntax.CallExpr)
		if !ok {
			continue
		}
		if ident, ok := call.Fn.(*syntax.Ident); ok && ident.Name == name {
			return true
		}
	}
	return false
}

// topLevelDefinesFunc reports whether the file defines a top-level `def name`.
func topLevelDefinesFunc(file *syntax.File, name string) bool {
	for _, stmt := range file.Stmts {
		if def, ok := stmt.(*syntax.DefStmt); ok && def.Name.Name == name {
			return true
		}
	}
	return false
}

// unwrapExit walks the error chain for *exitError and returns its code.
func unwrapExit(err error) (int, bool) {
	if ee, ok := errors.AsType[*exitError](err); ok {
		return ee.code, true
	}
	return 0, false
}

// ExecuteRepl runs code in REPL mode, preserving state between calls.
// An exit() call inside the REPL fragment surfaces as *ExitError.
func (rt *Runtime) ExecuteRepl(ctx context.Context, code string) error {
	execCtx, releaseCtx := rt.bindExecContext(ctx)
	defer releaseCtx()

	rt.mu.Lock()
	if rt.threadCancelled {
		rt.thread = rt.NewThread("libkite")
		rt.threadCancelled = false
	}
	thread := rt.thread
	rt.mu.Unlock()

	predecl := rt.snapshotPredecl()

	stop := watchCtx(execCtx, thread)
	defer stop()

	globals, err := starlark.ExecFileOptions(
		&syntax.FileOptions{},
		thread,
		"<repl>",
		code,
		predecl,
	)

	if err != nil {
		if exitCode, ok := unwrapExit(err); ok {
			if exitCode != 0 {
				return &ExitError{Code: exitCode}
			}
			return nil
		}
		return err
	}

	rt.mu.Lock()
	for k, v := range globals {
		rt.globals[k] = v
		rt.predecl[k] = v
	}
	rt.mu.Unlock()

	return nil
}

// Call invokes a top-level callable named `name` with positional and keyword
// arguments. Each value in args and kwargs is converted to a starlark.Value
// via startype before the call. Pass nil for either slot if unused.
//
// The ctx parameter cancels a running call: when ctx.Done() fires, the
// Starlark thread receives Cancel() and the execution loop exits at its next
// safe point. Pass context.Background() when no cancellation is desired.
//
// Call uses a fresh thread per invocation so concurrent callers do not share
// state. Values returned may wrap live runtime resources — consume them
// before calling Close.
func (rt *Runtime) Call(ctx context.Context, name string, args []any, kwargs map[string]any) (starlark.Value, error) {
	rt.mu.RLock()
	val, ok := rt.globals[name]
	rt.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("libkite: global %q not defined", name)
	}
	fn, ok := val.(starlark.Callable)
	if !ok {
		return nil, fmt.Errorf("libkite: global %q is not callable (type %s)", name, val.Type())
	}
	return rt.callCallable(ctx, "call:"+name, fn, args, kwargs)
}

// Eval evaluates src as a single Starlark expression against the runtime's
// predeclared symbols and accumulated globals. Returns the value of the
// expression.
//
// Errors if src is not a valid expression. Use ExecuteRepl for statements.
func (rt *Runtime) Eval(ctx context.Context, src string) (starlark.Value, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, NewScriptError("evaluation timed out", ExitTimeout, err)
			}
			return nil, err
		}
	}
	env := rt.snapshotPredecl()
	thread := rt.NewThread("eval")
	if ctx != nil {
		SetThreadContext(thread, ctx)
	}
	stop := watchCtx(ctx, thread)
	val, err := starlark.EvalOptions(&syntax.FileOptions{}, thread, "<eval>", src, env)
	stop()
	if err != nil && (errors.Is(err, context.DeadlineExceeded) || (ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded))) {
		return nil, NewScriptError("evaluation timed out", ExitTimeout, err)
	}
	return val, err
}

// CallFn invokes an already-resolved Starlark callable with positional and
// keyword args. Skips the global-name lookup that Call does — useful when the
// caller already holds a callable (e.g., from GetGlobalVal).
func (rt *Runtime) CallFn(ctx context.Context, fn starlark.Callable, args []any, kwargs map[string]any) (starlark.Value, error) {
	if fn == nil {
		return nil, fmt.Errorf("libkite: CallFn: fn is nil")
	}
	return rt.callCallable(ctx, "callfn:"+fn.Name(), fn, args, kwargs)
}

func (rt *Runtime) callCallable(ctx context.Context, threadName string, fn starlark.Callable, args []any, kwargs map[string]any) (starlark.Value, error) {
	pos, err := convertArgs(args)
	if err != nil {
		return nil, err
	}
	kw, err := convertKwargs(kwargs)
	if err != nil {
		return nil, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	thread := rt.NewThread(threadName)
	if ctx != nil {
		SetThreadContext(thread, ctx)
	}
	stop := watchCtx(ctx, thread)
	defer stop()
	return CallSafe(thread, fn, pos, kw)
}

// GetGlobalVal returns the starlark.Value bound to `name` in the runtime's
// globals, or (nil, false) if no such global exists.
func (rt *Runtime) GetGlobalVal(name string) (starlark.Value, bool) {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	v, ok := rt.globals[name]
	return v, ok
}

// convertArgs converts a Go positional-arg slice to starlark.Tuple.
func convertArgs(in []any) (starlark.Tuple, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make(starlark.Tuple, 0, len(in))
	for i, v := range in {
		sv, err := startype.Go[any](v).ToStarlarkValue()
		if err != nil {
			return nil, fmt.Errorf("libkite: arg %d: %w", i, err)
		}
		out = append(out, sv)
	}
	return out, nil
}

// convertKwargs converts a Go keyword-arg map to the starlark.Tuple slice
// form expected by starlark.Call.
func convertKwargs(in map[string]any) ([]starlark.Tuple, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]starlark.Tuple, 0, len(in))
	for k, v := range in {
		sv, err := startype.Go[any](v).ToStarlarkValue()
		if err != nil {
			return nil, fmt.Errorf("libkite: kwarg %q: %w", k, err)
		}
		out = append(out, starlark.Tuple{starlark.String(k), sv})
	}
	return out, nil
}
