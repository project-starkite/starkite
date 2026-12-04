package libkite

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.starlark.net/starlark"
)

func newTrustedRT(t *testing.T) *Runtime {
	t.Helper()
	rt, err := NewTrusted(nil)
	if err != nil {
		t.Fatalf("NewTrusted error: %v", err)
	}
	t.Cleanup(rt.Close)
	return rt
}

func TestRuntime_Call_InvokesDefinedFunction(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `def add(a, b): return a + b`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	v, err := rt.Call(context.Background(), "add", nil, map[string]any{"a": 2, "b": 3})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	got, ok := v.(starlark.Int)
	if !ok {
		t.Fatalf("return type = %T, want starlark.Int", v)
	}
	if n, _ := got.Int64(); n != 5 {
		t.Errorf("got %d, want 5", n)
	}
}

func TestRuntime_Call_UndefinedName_Errors(t *testing.T) {
	rt := newTrustedRT(t)

	_, err := rt.Call(context.Background(), "missing_fn", nil, nil)
	if err == nil {
		t.Fatal("want error for undefined name, got nil")
	}
	if !strings.Contains(err.Error(), "missing_fn") {
		t.Errorf("error %q does not mention name", err.Error())
	}
}

func TestRuntime_Call_NotCallable_Errors(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `x = 42`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	_, err := rt.Call(context.Background(), "x", nil, nil)
	if err == nil {
		t.Fatal("want error, got nil")
	}
	if !strings.Contains(err.Error(), "not callable") {
		t.Errorf("error %q does not say 'not callable'", err.Error())
	}
}

func TestRuntime_Call_PropagatesStarlarkError(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `
def boom():
    fail("boom")
`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	_, err := rt.Call(context.Background(), "boom", nil, nil)
	if err == nil {
		t.Fatal("want error, got nil")
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Errorf("error %q does not contain 'boom'", err.Error())
	}
}

func TestRuntime_Call_KwargConversion(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `
def echo(s, n, f, b, xs, obj):
    return {"s": s, "n": n, "f": f, "b": b, "xs": xs, "obj": obj}
`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	v, err := rt.Call(context.Background(), "echo", nil, map[string]any{
		"s":   "hi",
		"n":   int64(7),
		"f":   3.5,
		"b":   true,
		"xs":  []any{int64(1), int64(2), "x"},
		"obj": map[string]any{"k": "v"},
	})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	d, ok := v.(*starlark.Dict)
	if !ok {
		t.Fatalf("return type = %T, want *starlark.Dict", v)
	}
	if d.Len() != 6 {
		t.Errorf("dict len = %d, want 6", d.Len())
	}
}

func TestRuntime_Call_ConcurrentCalls(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `def sq(n): return n * n`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	const workers = 4
	const iters = 100
	var wg sync.WaitGroup
	var fail atomic.Int32
	for range workers {
		wg.Go(func() {
			for i := range iters {
				v, err := rt.Call(context.Background(), "sq", nil, map[string]any{"n": int64(i)})
				if err != nil {
					fail.Add(1)
					return
				}
				n, _ := v.(starlark.Int).Int64()
				if n != int64(i*i) {
					fail.Add(1)
					return
				}
			}
		})
	}
	wg.Wait()
	if fail.Load() != 0 {
		t.Fatalf("%d concurrent failures", fail.Load())
	}
}

func TestRuntime_Call_ContextCancel_StopsRunaway(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `
def spin():
    total = 0
    for i in range(10000000000):
        total += 1
    return total
`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := rt.Call(ctx, "spin", nil, nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("want cancel error, got nil")
	}
	if elapsed > 2*time.Second {
		t.Errorf("took %s to cancel, expected well under 1s", elapsed)
	}
	if !strings.Contains(err.Error(), "deadline") && !strings.Contains(err.Error(), "canceled") {
		t.Errorf("error %q does not mention deadline/canceled", err.Error())
	}
}

func TestRuntime_Call_ContextAlreadyCanceled(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `def one(): return 1`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := rt.Call(ctx, "one", nil, nil)
	if err == nil {
		t.Fatal("want cancel error, got nil")
	}
	if !strings.Contains(err.Error(), "canceled") {
		t.Errorf("error %q does not mention canceled", err.Error())
	}
}

func TestRuntime_Call_NilContext_Allowed(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `def one(): return 1`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	// nil ctx: no cancel wiring; watcher goroutine must not start.
	before := runtime.NumGoroutine()
	for range 20 {
		//lint:ignore SA1012 intentional nil context test
		if _, err := rt.Call(nil, "one", nil, nil); err != nil {
			t.Fatalf("Call(nil): %v", err)
		}
	}
	// Allow a tiny grace period for any stragglers.
	time.Sleep(10 * time.Millisecond)
	after := runtime.NumGoroutine()
	if after > before+2 {
		t.Errorf("goroutines grew: before=%d after=%d", before, after)
	}
}

func TestRuntime_Call_ContextGoroutineCleanup(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `def nop(): return 0`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	before := runtime.NumGoroutine()
	for range 500 {
		ctx, cancel := context.WithCancel(context.Background())
		if _, err := rt.Call(ctx, "nop", nil, nil); err != nil {
			cancel()
			t.Fatalf("Call: %v", err)
		}
		cancel()
	}
	time.Sleep(20 * time.Millisecond)
	after := runtime.NumGoroutine()
	if after > before+5 {
		t.Errorf("goroutine leak: before=%d after=%d", before, after)
	}
}

func TestRuntime_GetGlobalVal_ReturnsDefinedValue(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `x = 7`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	v, ok := rt.GetGlobalVal("x")
	if !ok {
		t.Fatal("GetGlobalVal(x) not found")
	}
	got, ok := v.(starlark.Int)
	if !ok {
		t.Fatalf("type = %T", v)
	}
	if n, _ := got.Int64(); n != 7 {
		t.Errorf("got %d, want 7", n)
	}
}

func TestRuntime_GetGlobalVal_UndefinedReturnsFalse(t *testing.T) {
	rt := newTrustedRT(t)
	if _, ok := rt.GetGlobalVal("nope"); ok {
		t.Error("GetGlobalVal returned ok=true for undefined name")
	}
}

func TestRuntime_ExecuteRepl_ConcurrentWithCall_NoRace(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `def seed(): return 1`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup

	wg.Go(func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			_ = rt.ExecuteRepl(context.Background(), fmt.Sprintf(`def f%d(): return %d`, i, i))
		}
	})

	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			_, _ = rt.Call(context.Background(), "seed", nil, nil)
			_, _ = rt.GetGlobalVal("seed")
		}
	})

	time.Sleep(100 * time.Millisecond)
	close(stop)
	wg.Wait()
	// Success = no panic / no race report under -race.
}

func TestRuntime_Eval_ExpressionReturnsValue(t *testing.T) {
	rt := newTrustedRT(t)
	v, err := rt.Eval(context.Background(), "1 + 2")
	if err != nil {
		t.Fatalf("Eval: %v", err)
	}
	got, ok := v.(starlark.Int)
	if !ok {
		t.Fatalf("type = %T", v)
	}
	if n, _ := got.Int64(); n != 3 {
		t.Errorf("got %d, want 3", n)
	}
}

func TestRuntime_Eval_SeesDefinedGlobal(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `def add(a, b): return a + b`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}
	v, err := rt.Eval(context.Background(), "add(1, 2)")
	if err != nil {
		t.Fatalf("Eval: %v", err)
	}
	if n, _ := v.(starlark.Int).Int64(); n != 3 {
		t.Errorf("got %d, want 3", n)
	}
}

func TestRuntime_Eval_StatementErrors(t *testing.T) {
	rt := newTrustedRT(t)
	_, err := rt.Eval(context.Background(), "x = 1")
	if err == nil {
		t.Fatal("want error for statement, got nil")
	}
}

func TestRuntime_Eval_SyntaxErrorPropagates(t *testing.T) {
	rt := newTrustedRT(t)
	_, err := rt.Eval(context.Background(), "1 +")
	if err == nil {
		t.Fatal("want parse error, got nil")
	}
}

func TestRuntime_Eval_ContextCancel_StopsRunaway(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `
def spin():
    total = 0
    for i in range(10000000000):
        total += 1
    return total
`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := rt.Eval(ctx, "spin()")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("want cancel error, got nil")
	}
	if elapsed > 2*time.Second {
		t.Errorf("took %s, expected well under 1s", elapsed)
	}
}

// Ensure Unwrap chain includes a Starlark EvalError, not just a plain error.
// Sanity check for callers who want to distinguish types.
func TestRuntime_Call_PropagatesEvalErrorType(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `
def throw():
    fail("nope")
`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	_, err := rt.Call(context.Background(), "throw", nil, nil)
	if err == nil {
		t.Fatal("want error")
	}
	if _, ok := errors.AsType[*starlark.EvalError](err); !ok {
		t.Errorf("err not *starlark.EvalError chain: %T %v", err, err)
	}
}

func TestRuntime_Call_PositionalArgs(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `def mul(a, b): return a * b`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	v, err := rt.Call(context.Background(), "mul", []any{int64(4), int64(6)}, nil)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if n, _ := v.(starlark.Int).Int64(); n != 24 {
		t.Errorf("got %d, want 24", n)
	}
}

func TestRuntime_Call_MixedArgsAndKwargs(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `def mix(a, b, c=0): return a + b + c`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	v, err := rt.Call(context.Background(), "mix",
		[]any{int64(1), int64(2)},
		map[string]any{"c": int64(10)})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if n, _ := v.(starlark.Int).Int64(); n != 13 {
		t.Errorf("got %d, want 13", n)
	}
}

// ---------- ctx unification + CallFn + exit unwrap ----------

func TestRuntime_Execute_ContextCancel_StopsRunaway(t *testing.T) {
	rt := newTrustedRT(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := rt.Execute(ctx, `
for i in range(10000000000):
    pass
`)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("want cancel error, got nil")
	}
	if elapsed > 2*time.Second {
		t.Errorf("took %s to cancel, expected well under 1s", elapsed)
	}
}

func TestRuntime_Execute_ExitError(t *testing.T) {
	rt := newTrustedRT(t)
	err := rt.Execute(context.Background(), `exit(7)`)
	if err == nil {
		t.Fatal("want ExitError")
	}
	var ee *ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("err is not *ExitError: %T %v", err, err)
	}
	if ee.Code != 7 {
		t.Errorf("code = %d, want 7", ee.Code)
	}
}

func TestRuntime_Execute_ExitZeroReturnsNil(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.Execute(context.Background(), `exit(0)`); err != nil {
		t.Fatalf("want nil for exit(0), got %v", err)
	}
}

func TestRuntime_ExecuteRepl_ContextCancel_StopsRunaway(t *testing.T) {
	rt := newTrustedRT(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := rt.ExecuteRepl(ctx, `
total = 0
for i in range(10000000000):
    total += 1
`)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("want cancel error, got nil")
	}
	if elapsed > 2*time.Second {
		t.Errorf("took %s to cancel, expected well under 1s", elapsed)
	}
}

func TestRuntime_ExecuteRepl_ExitError(t *testing.T) {
	rt := newTrustedRT(t)
	err := rt.ExecuteRepl(context.Background(), `exit(3)`)
	if err == nil {
		t.Fatal("want ExitError")
	}
	var ee *ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("err is not *ExitError: %T %v", err, err)
	}
	if ee.Code != 3 {
		t.Errorf("code = %d, want 3", ee.Code)
	}
}

func TestRuntime_ExecuteTests_ScriptLevelExit(t *testing.T) {
	rt := newTrustedRT(t)
	results, err := rt.ExecuteTests(context.Background(), `
exit(4)
def test_a(): pass
`)
	if err == nil {
		t.Fatal("want ExitError at module level")
	}
	var ee *ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("err is not *ExitError: %T %v", err, err)
	}
	if ee.Code != 4 {
		t.Errorf("code = %d, want 4", ee.Code)
	}
	if len(results) != 0 {
		t.Errorf("want no results, got %d", len(results))
	}
}

func TestRuntime_ExecuteTests_TestLevelExit(t *testing.T) {
	rt := newTrustedRT(t)
	results, err := rt.ExecuteTests(context.Background(), `
def test_a(): pass
def test_b(): exit(5)
def test_c(): pass
`)
	if err != nil {
		t.Fatalf("ExecuteTests: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("want 3 results, got %d", len(results))
	}
	// test_a passes
	if !results[0].Passed {
		t.Errorf("test_a should pass: %v", results[0].Error)
	}
	// test_b fails with exit error
	if results[1].Passed {
		t.Errorf("test_b should fail")
	}
	if !strings.Contains(results[1].Error.Error(), "exit(5)") {
		t.Errorf("test_b error does not mention exit(5): %v", results[1].Error)
	}
	var ee *ExitError
	if !errors.As(results[1].Error, &ee) || ee.Code != 5 {
		t.Errorf("test_b error chain missing *ExitError{Code:5}: %v", results[1].Error)
	}
	// test_c still runs and passes
	if !results[2].Passed {
		t.Errorf("test_c should pass: %v", results[2].Error)
	}
}

func TestRuntime_CallFn_InvokesCallable(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `def add(a, b): return a + b`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}
	fnVal, ok := rt.GetGlobalVal("add")
	if !ok {
		t.Fatal("add not found")
	}
	fn, ok := fnVal.(starlark.Callable)
	if !ok {
		t.Fatalf("add is not Callable: %T", fnVal)
	}

	v, err := rt.CallFn(context.Background(), fn, []any{int64(2), int64(3)}, nil)
	if err != nil {
		t.Fatalf("CallFn: %v", err)
	}
	if n, _ := v.(starlark.Int).Int64(); n != 5 {
		t.Errorf("got %d, want 5", n)
	}
}

func TestRuntime_CallFn_NilFnErrors(t *testing.T) {
	rt := newTrustedRT(t)
	_, err := rt.CallFn(context.Background(), nil, nil, nil)
	if err == nil {
		t.Fatal("want error for nil fn")
	}
	if !strings.Contains(err.Error(), "nil") {
		t.Errorf("error %q does not mention nil", err.Error())
	}
}

func TestRuntime_CallFn_ContextCancel_StopsRunaway(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `
def spin():
    total = 0
    for i in range(10000000000):
        total += 1
    return total
`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}
	fnVal, _ := rt.GetGlobalVal("spin")
	fn := fnVal.(starlark.Callable)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := rt.CallFn(ctx, fn, nil, nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("want cancel error")
	}
	if elapsed > 2*time.Second {
		t.Errorf("took %s to cancel", elapsed)
	}
}

func TestRuntime_CallSafe_SerializesConcurrentStarlarkMutations(t *testing.T) {
	rt := newTrustedRT(t)
	if err := rt.ExecuteRepl(context.Background(), `
def append_item(items, x):
    items.append(x)
    return len(items)
`); err != nil {
		t.Fatalf("ExecuteRepl: %v", err)
	}

	fnVal, ok := rt.GetGlobalVal("append_item")
	if !ok {
		t.Fatal("append_item not found")
	}
	fn := fnVal.(starlark.Callable)
	sharedList := starlark.NewList(nil)

	const goroutines = 10
	const perGoroutine = 20
	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Go(func() {
			for i := range perGoroutine {
				th := rt.NewThread("worker")
				if _, err := CallSafe(th, fn, starlark.Tuple{sharedList, starlark.MakeInt(g*100 + i)}, nil); err != nil {
					t.Errorf("CallSafe failed: %v", err)
					return
				}
			}
		})
	}
	wg.Wait()

	if sharedList.Len() != goroutines*perGoroutine {
		t.Fatalf("sharedList len = %d, want %d", sharedList.Len(), goroutines*perGoroutine)
	}
}

func TestRuntime_Execute_PropagatesContextToRuntimeContext(t *testing.T) {
	reg := NewRegistry(&ModuleConfig{})
	rt, err := NewTrusted(nil, WithRegistry(reg))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	rt.predecl["get_ctx_cancelled"] = starlark.NewBuiltin("get_ctx_cancelled", func(thread *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		c := ThreadContext(thread)
		if c == nil {
			t.Fatal("expected non-nil ThreadContext inside Execute")
		}
		return starlark.Bool(c.Err() != nil), nil
	})

	if err := rt.Execute(context.Background(), `assert_not_cancelled = get_ctx_cancelled()`); err != nil {
		t.Fatalf("Execute with active ctx failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := rt.Execute(ctx, `x = 1`); err == nil {
		t.Fatal("expected canceled context error from Execute")
	}
}

type trackingCloseModule struct {
	fakeModule
	loaded atomic.Bool
	closed atomic.Bool
}

func (m *trackingCloseModule) Load(cfg *ModuleConfig) (starlark.StringDict, error) {
	m.loaded.Store(true)
	return m.fakeModule.Load(cfg)
}

func (m *trackingCloseModule) Close() error {
	m.closed.Store(true)
	return nil
}

func TestRuntimeNew_TestModeAndGlobalsFailFast(t *testing.T) {
	rt, err := New(&Config{TestMode: true})
	if err != nil {
		t.Fatalf("New with TestMode: %v", err)
	}
	defer rt.Close()
	if !rt.Registry().config.TestMode {
		t.Errorf("expected TestMode=true propagated to auto-created ModuleConfig")
	}

	mod := &trackingCloseModule{fakeModule: fakeModule{name: "tracker"}}
	reg := NewRegistry(&ModuleConfig{})
	reg.Register(mod)

	_, err = New(&Config{
		Registry: reg,
		Globals:  map[string]any{"unconvertible": func() {}},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid global") {
		t.Fatalf("expected invalid global error, got %v", err)
	}
	if mod.loaded.Load() {
		t.Errorf("expected invalid Globals to fail before Registry.LoadAll()")
	}
	if mod.closed.Load() {
		t.Errorf("expected caller-owned Registry not to be closed when Globals fails before LoadAll()")
	}
}

func TestRuntime_ExecuteAndEvalDeadlineTimeoutExitCode(t *testing.T) {
	rt := newTrustedRT(t)

	expiredCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	if _, err := rt.Eval(expiredCtx, "1 + 1"); err == nil {
		t.Fatal("expected Eval error on expired deadline")
	} else if se, ok := errors.AsType[*ScriptError](err); !ok || se.ExitCode != ExitTimeout {
		t.Fatalf("Eval expired deadline: got %T (%v), want ScriptError with ExitTimeout", err, err)
	}

	loopCtx, loopCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer loopCancel()
	err := rt.Execute(loopCtx, "def spin():\n    for _ in range(100000000):\n        pass\nspin()\n")
	if err == nil {
		t.Fatal("expected Execute error on deadline timeout")
	}
	if se, ok := errors.AsType[*ScriptError](err); !ok || se.ExitCode != ExitTimeout {
		t.Fatalf("Execute timeout: got %T (%v), want ScriptError with ExitTimeout", err, err)
	}
}
