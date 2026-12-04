package libkite

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
)

// runtimeKey is the thread.Local key for the Runtime reference.
const runtimeKey = "libkite.runtime"

// threadCtxKey is the thread.Local key for a per-thread context override.
const threadCtxKey = "libkite.ctx"

// callLockHeldKey tracks whether the current Starlark thread already holds the runtime call lock.
const callLockHeldKey = "libkite.call_lock_held"

// Runtime executes Starlark code with configured modules and permissions.
type Runtime struct {
	config      *Config
	registry    *Registry
	permissions *PermissionChecker
	globals     starlark.StringDict
	mu          sync.RWMutex

	// callMu serializes concurrent Starlark function callbacks (e.g., HTTP,
	// webhook, controller, and MCP handlers) that share mutable interpreter state.
	callMu sync.Mutex

	// Thread and predeclared symbols
	thread          *starlark.Thread
	threadCancelled bool
	predecl         starlark.StringDict

	// Signal handling
	signalHandlers map[string]starlark.Callable
	signalChan     chan os.Signal
	signalWG       sync.WaitGroup
	receivedSignal os.Signal
	signalMu       sync.RWMutex

	// Deferred functions
	deferredFuncs []starlark.Callable
	deferMu       sync.Mutex

	// goCleanups are Go-side cleanups (e.g. open DB connections) run when the
	// run ends, alongside Starlark defer().
	goCleanups []func()
	cleanupMu  sync.Mutex

	// Context for cancellation
	ctx     context.Context
	cancel  context.CancelFunc
	execCtx context.Context
	ctxMu   sync.RWMutex

	// Module cache for external modules
	moduleCache *ModuleCache

	// preloaded holds the pre-resolved static module dependency graph.
	preloaded *StaticLoadClosure

	// lock is the mod.lock governing this run, loaded lazily from the entry's
	// directory. When present it pins installed dependency revisions for
	// reproducible resolution.
	lock     *Lock
	lockOnce sync.Once

	// logger receives runtime session diagnostics.
	logger *slog.Logger
}

// activeLock returns the mod.lock for this run, loaded once from the directory of
// the entry script. Returns nil when there is no entry path or no lockfile.
func (rt *Runtime) activeLock() *Lock {
	rt.lockOnce.Do(func() {
		if rt.config == nil || rt.config.ScriptPath == "" {
			return
		}
		dir := filepath.Dir(rt.config.ScriptPath)
		lockPath := filepath.Join(dir, LockFile)
		if data, err := rt.readSourceFile(lockPath); err == nil {
			if l, parseErr := ParseLock(data); parseErr == nil {
				rt.lock = l
				return
			}
		}
		if l, err := LoadLock(dir); err == nil {
			rt.lock = l
		}
	})
	return rt.lock
}

// Debug reports whether debug logging is enabled on this runtime.
func (rt *Runtime) Debug() bool {
	if rt == nil || rt.config == nil {
		return false
	}
	return rt.config.Debug
}

// New creates a Runtime with the given config.
// If config is nil, uses secure defaults (trusted permissions for CLI tools).
func New(config *Config) (*Runtime, error) {
	if config == nil {
		config = &Config{}
	}

	ctx, cancel := context.WithCancel(context.Background())

	rt := &Runtime{
		config:         config,
		preloaded:      config.Preloaded,
		globals:        make(starlark.StringDict),
		signalHandlers: make(map[string]starlark.Callable),
		ctx:            ctx,
		cancel:         cancel,
		moduleCache:    NewModuleCache(),
		logger:         config.Logger,
	}
	if rt.logger == nil {
		rt.logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}

	// Create permission checker if permissions are configured
	if config.Permissions != nil {
		checker, err := NewPermissionChecker(config.Permissions)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("invalid permission config: %w", err)
		}
		rt.permissions = checker
	}

	// Convert user globals before loading modules so invalid globals fail fast
	// without initializing or leaking module resources.
	for k, v := range config.Globals {
		sv, err := toStarlarkValue(v)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("invalid global %q: %w", k, err)
		}
		rt.globals[k] = sv
	}

	// Create module config
	moduleConfig := config.ModuleConfig
	if moduleConfig == nil {
		moduleConfig = &ModuleConfig{
			DryRun:   config.DryRun,
			Debug:    config.Debug,
			TestMode: config.TestMode,
		}
		if config.VarStore != nil {
			moduleConfig.VarStore = config.VarStore
		}
	} else if config.TestMode && !moduleConfig.TestMode {
		cloned := *moduleConfig
		cloned.TestMode = true
		moduleConfig = &cloned
	}
	if moduleConfig.Env == nil && config.Env != nil {
		cloned := *moduleConfig
		cloned.Env = maps.Clone(config.Env)
		moduleConfig = &cloned
	}

	// Use provided registry or create new one
	registry := config.Registry
	ownsRegistry := false
	if registry == nil {
		registry = NewRegistry(moduleConfig)
		ownsRegistry = true
	} else if registry.config != nil && registry.config.Env == nil && config.Env != nil {
		registry.config.Env = maps.Clone(config.Env)
	}
	rt.registry = registry

	// Load all modules
	if _, err := rt.registry.LoadAll(); err != nil {
		cancel()
		if ownsRegistry {
			rt.registry.Close()
		}
		return nil, fmt.Errorf("failed to load modules: %w", err)
	}

	// Build predeclared symbols and overlay converted user globals
	rt.predecl = rt.buildPredeclared()
	maps.Copy(rt.predecl, rt.globals)

	// Create Starlark thread
	rt.thread = &starlark.Thread{
		Name: "libkite",
		Load: rt.loadModule,
		Print: func(thread *starlark.Thread, msg string) {
			if config.Print != nil {
				config.Print(thread, msg)
			} else {
				fmt.Println(msg)
			}
		},
	}

	// Set permissions on main thread if configured
	if rt.permissions != nil {
		SetPermissions(rt.thread, rt.permissions)
	}

	// Store runtime reference in thread.Local for modules that need it
	rt.thread.SetLocal(runtimeKey, rt)

	// Set script arguments in thread.Local
	SetScriptArgs(rt.thread, &ScriptArgsContext{
		RawArgs:    config.ScriptArgs,
		ScriptPath: config.ScriptPath,
	})

	return rt, nil
}

// NewTrusted creates a Runtime that allows ALL operations.
// Accepts an optional Config struct and/or functional options.
// Use for CLI tools, trusted scripts, or when you manage security externally.
func NewTrusted(config *Config, opts ...ConfigOption) (*Runtime, error) {
	if config == nil {
		config = &Config{}
	}
	for _, opt := range opts {
		opt(config)
	}
	config.Permissions = AllowAllPermissions()
	return New(config)
}

// NewSandboxed creates a Runtime with only safe modules allowed.
// Accepts an optional Config struct and/or functional options.
func NewSandboxed(config *Config, opts ...ConfigOption) (*Runtime, error) {
	if config == nil {
		config = &Config{}
	}
	for _, opt := range opts {
		opt(config)
	}
	config.Permissions = DenyAllPermissions()
	return New(config)
}

// buildPredeclared builds the predeclared symbol table.
func (rt *Runtime) buildPredeclared() starlark.StringDict {
	predecl := rt.registry.Predeclared()

	// Add runtime control functions and builtins
	predecl["fail"] = starlark.NewBuiltin("fail", rt.builtinFail)
	predecl["exit"] = starlark.NewBuiltin("exit", rt.builtinExit)
	predecl["defer"] = starlark.NewBuiltin("defer", rt.builtinDefer)
	predecl["on_signal"] = starlark.NewBuiltin("on_signal", rt.builtinOnSignal)
	predecl["Result"] = starlark.NewBuiltin("Result", rt.builtinResult)
	predecl["struct"] = starlark.NewBuiltin("struct", starlarkstruct.Make)

	return predecl
}

// Registry returns the module registry.
func (rt *Runtime) Registry() *Registry {
	return rt.registry
}

// Permissions returns the permission checker.
func (rt *Runtime) Permissions() *PermissionChecker {
	return rt.permissions
}

// NewThread creates a new Starlark thread with permissions set.
// This is used internally and can be used by embedders for custom execution.
func (rt *Runtime) NewThread(name string) *starlark.Thread {
	thread := &starlark.Thread{
		Name: name,
		Load: rt.loadModule,
	}

	// Set print function
	if rt.config.Print != nil {
		thread.Print = rt.config.Print
	} else {
		thread.Print = func(_ *starlark.Thread, msg string) {
			fmt.Println(msg)
		}
	}

	// Set permission checker in thread.Local
	if rt.permissions != nil {
		SetPermissions(thread, rt.permissions)
	}

	// Store runtime reference in thread.Local
	thread.SetLocal(runtimeKey, rt)

	// Set script arguments in thread.Local
	SetScriptArgs(thread, &ScriptArgsContext{
		RawArgs:    rt.config.ScriptArgs,
		ScriptPath: rt.config.ScriptPath,
	})

	return thread
}

// snapshotPredecl returns a shallow clone of rt.predecl under a read lock.
func (rt *Runtime) snapshotPredecl() starlark.StringDict {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	out := make(starlark.StringDict, len(rt.predecl))
	maps.Copy(out, rt.predecl)
	return out
}

// Thread returns the primary Starlark thread of the runtime.
func (rt *Runtime) Thread() *starlark.Thread {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	return rt.thread
}

// GetRuntime retrieves the Runtime from a thread's local storage.
// Returns nil if no runtime is set.
func GetRuntime(thread *starlark.Thread) *Runtime {
	if thread == nil {
		return nil
	}
	rt, _ := thread.Local(runtimeKey).(*Runtime)
	return rt
}

// AddCleanup registers a Go cleanup to run when the run ends (after the script
// body and Starlark defer()s). Modules use it to auto-release resources such as
// open database connections.
func (rt *Runtime) AddCleanup(fn func()) {
	rt.cleanupMu.Lock()
	rt.goCleanups = append(rt.goCleanups, fn)
	rt.cleanupMu.Unlock()
}

// runGoCleanups runs and clears registered Go cleanups in LIFO order. Safe to
// call more than once (the second call finds an empty list).
func (rt *Runtime) runGoCleanups() {
	rt.cleanupMu.Lock()
	fns := rt.goCleanups
	rt.goCleanups = nil
	rt.cleanupMu.Unlock()
	for _, fn := range slices.Backward(fns) {
		fn()
	}
}

// RegisterCleanup registers a Go cleanup with the runtime bound to thread. A
// no-op if thread has no runtime.
func RegisterCleanup(thread *starlark.Thread, fn func()) {
	if rt := GetRuntime(thread); rt != nil {
		rt.AddCleanup(fn)
	}
}

// Context returns the execution context for this runtime session, or context.Background() if nil.
func (rt *Runtime) Context() context.Context {
	if rt == nil {
		return context.Background()
	}
	rt.ctxMu.RLock()
	execCtx := rt.execCtx
	baseCtx := rt.ctx
	rt.ctxMu.RUnlock()
	if execCtx != nil {
		return execCtx
	}
	if baseCtx != nil {
		return baseCtx
	}
	return context.Background()
}

// bindExecContext derives an execution context that cancels when either the
// caller's ctx or the runtime's base context is canceled, and stores it as the
// active runtime context for the duration of the execution.
func (rt *Runtime) bindExecContext(ctx context.Context) (context.Context, func()) {
	if ctx == nil {
		ctx = context.Background()
	}
	mergedCtx, cancel := context.WithCancel(ctx)
	var stopAfter func() bool
	if rt.ctx != nil {
		stopAfter = context.AfterFunc(rt.ctx, cancel)
	}

	rt.ctxMu.Lock()
	prev := rt.execCtx
	rt.execCtx = mergedCtx
	rt.ctxMu.Unlock()

	return mergedCtx, func() {
		if stopAfter != nil {
			stopAfter()
		}
		cancel()
		rt.ctxMu.Lock()
		rt.execCtx = prev
		rt.ctxMu.Unlock()
	}
}

// SetThreadContext binds a context to a specific Starlark thread.
func SetThreadContext(thread *starlark.Thread, ctx context.Context) {
	if thread == nil {
		return
	}
	thread.SetLocal(threadCtxKey, ctx)
}

// ThreadContext returns the context bound to thread, falling back to the
// thread's Runtime.Context() or context.Background().
func ThreadContext(thread *starlark.Thread) context.Context {
	if thread != nil {
		if ctx, ok := thread.Local(threadCtxKey).(context.Context); ok && ctx != nil {
			return ctx
		}
		if rt := GetRuntime(thread); rt != nil {
			return rt.Context()
		}
	}
	return context.Background()
}

// WatchContext wires ctx.Done() to thread.Cancel. Returns a stop func that must
// be called when Starlark execution completes so the watcher goroutine exits
// cleanly.
func WatchContext(ctx context.Context, thread *starlark.Thread) func() {
	return watchCtx(ctx, thread)
}

// watchCtx wires ctx.Done() to thread.Cancel. Returns a stop func that must
// be called when Starlark execution completes so the watcher goroutine exits
// cleanly.
func watchCtx(ctx context.Context, thread *starlark.Thread) func() {
	if ctx == nil || thread == nil || ctx.Done() == nil {
		return func() {}
	}
	rt := GetRuntime(thread)
	markPrimaryCancelled := func() {
		if rt != nil {
			rt.mu.Lock()
			if rt.thread == thread {
				rt.threadCancelled = true
			}
			rt.mu.Unlock()
		}
	}
	if err := ctx.Err(); err != nil {
		thread.Cancel(err.Error())
		markPrimaryCancelled()
		return func() {}
	}
	done := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		select {
		case <-done:
			return
		case <-ctx.Done():
			select {
			case <-done:
				return
			default:
				thread.Cancel(ctx.Err().Error())
				markPrimaryCancelled()
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			<-exited
		})
	}
}

// PrintVariables prints all currently loaded variables to stdout.
func (rt *Runtime) PrintVariables() {
	if rt.config.VarStore == nil {
		fmt.Println("No variables loaded")
		return
	}

	// Use the All() method if available
	type allProvider interface {
		All() map[string]any
	}

	if ap, ok := rt.config.VarStore.(allProvider); ok {
		vars := ap.All()
		if len(vars) == 0 {
			fmt.Println("No variables loaded")
			return
		}

		fmt.Println("Variables:")
		for k, v := range vars {
			fmt.Printf("  %s = %v\n", k, v)
		}
	} else {
		fmt.Println("Variable store does not support listing all variables")
	}
}

// Close cleans up runtime resources.
func (rt *Runtime) Close() {
	rt.cancel()
	rt.stopSignalHandling()
	rt.runGoCleanups()
	rt.registry.Close()
}

// toStarlarkValue converts a Go value to a Starlark value.
func toStarlarkValue(v any) (starlark.Value, error) {
	return startype.Go[any](v).ToStarlarkValue()
}
