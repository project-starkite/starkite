package k8s

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.starlark.net/starlark"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
	"k8s.io/client-go/util/workqueue"

	"github.com/vladimirvivien/startype"

	"github.com/project-starkite/starkite/libkite"
)

// ============================================================================
// Controller — composable k8s.controller() implementation
// ============================================================================

// queueItem holds the event info for work queue dispatch.
type queueItem struct {
	key       string                     // "namespace/name" or "name"
	eventType string                     // "ADDED", "MODIFIED", "DELETED"
	old       *unstructured.Unstructured // previous version (for MODIFIED events)
}

type childEntry struct {
	namespace string
	name      string
	ownerUIDs map[string]struct{}
}

type relatedWatcher struct {
	kind       string
	gvr        schema.GroupVersionResource
	namespaced bool
	mapFn      starlark.Callable
}

var (
	_ starlark.Value    = (*K8sController)(nil)
	_ starlark.HasAttrs = (*K8sController)(nil)
)

var controllerMethods = []string{
	"on_reconcile",
	"on_finalize",
	"on_create",
	"on_update",
	"on_delete",
	"watch",
	"filter",
	"leader_election",
	"retry",
	"run",
	"start",
	"stop",
}

// K8sController implements a composable Kubernetes watch-and-reconcile controller.
type K8sController struct {
	kind              string
	gvr               schema.GroupVersionResource
	namespaced        bool
	namespace         string
	labels            string
	fieldSelector     string
	poll              time.Duration
	workers           int
	maxRetries        int
	backoff           time.Duration
	generationChanged bool
	autoStatus        bool

	reconcileFn   starlark.Callable
	onCreateFn    starlark.Callable
	onUpdateFn    starlark.Callable
	onDeleteFn    starlark.Callable
	finalizeFn    starlark.Callable
	finalizerName string
	predicateFn   starlark.Callable
	watchOwned    []string
	watchRelated  []relatedWatcher

	healthPort             int
	enableLeaderElection   bool
	leaderElectionID       string
	leaderElectionNS       string
	leaderElectionIdentity string

	mu      sync.Mutex
	frozen  atomic.Bool
	running bool
	done    chan struct{}
	loopWG  sync.WaitGroup

	leading atomic.Bool
	client  *K8sClient
	thread  *starlark.Thread
	queue   workqueue.RateLimitingInterface
	cache   map[string]*unstructured.Unstructured
	cacheMu sync.RWMutex
	ctx     context.Context
	cancel  context.CancelFunc

	echoMu   sync.RWMutex
	echoKeys map[string]time.Time

	autoWatchMu          sync.Mutex
	watchedGVRs          map[schema.GroupVersionResource]context.CancelFunc
	watchedGVRNamespaced map[schema.GroupVersionResource]bool
	stopping             bool
	watchWG              sync.WaitGroup

	childMu     sync.RWMutex
	childIndex  map[schema.GroupVersionResource]map[string]childEntry
	childSynced map[schema.GroupVersionResource]bool

	workerMu        sync.Mutex
	workersStopping bool
	workerWG        sync.WaitGroup
}

func (c *K8sController) String() string       { return "<k8s.controller>" }
func (c *K8sController) Type() string         { return "k8s.controller" }
func (c *K8sController) Freeze()              { c.frozen.Store(true) }
func (c *K8sController) Truth() starlark.Bool { return starlark.True }
func (c *K8sController) Hash() (uint32, error) {
	return 0, fmt.Errorf("unhashable type: k8s.controller")
}

func (c *K8sController) resolveMethod(name string) *starlark.Builtin {
	switch name {
	case "on_reconcile":
		return starlark.NewBuiltin("k8s.controller.on_reconcile", c.onReconcileMethod)
	case "on_finalize":
		return starlark.NewBuiltin("k8s.controller.on_finalize", c.onFinalizeMethod)
	case "on_create":
		return starlark.NewBuiltin("k8s.controller.on_create", c.onCreateMethod)
	case "on_update":
		return starlark.NewBuiltin("k8s.controller.on_update", c.onUpdateMethod)
	case "on_delete":
		return starlark.NewBuiltin("k8s.controller.on_delete", c.onDeleteMethod)
	case "watch":
		return starlark.NewBuiltin("k8s.controller.watch", c.watchMethod)
	case "filter":
		return starlark.NewBuiltin("k8s.controller.filter", c.filterMethod)
	case "leader_election":
		return starlark.NewBuiltin("k8s.controller.leader_election", c.leaderElectionMethod)
	case "retry":
		return starlark.NewBuiltin("k8s.controller.retry", c.retryMethod)
	case "run":
		return starlark.NewBuiltin("k8s.controller.run", c.runMethod)
	case "start":
		return starlark.NewBuiltin("k8s.controller.start", c.startMethod)
	case "stop":
		return starlark.NewBuiltin("k8s.controller.stop", c.stopMethod)
	default:
		return nil
	}
}

func (c *K8sController) Attr(name string) (starlark.Value, error) {
	if val, handled, err := libkite.TryAttr("k8s.controller", name, c.resolveMethod); handled {
		return val, err
	}
	if b := c.resolveMethod(name); b != nil {
		return b, nil
	}
	return nil, nil
}

func (c *K8sController) AttrNames() []string {
	return libkite.AttrNamesWithTry(nil, controllerMethods)
}

// controllerBuiltin constructs a composable K8sController bound to the module's default client.
// Signature: k8s.controller(kind, namespace="", labels="", field_selector="", poll="", workers=1, health_port=0, generation_changed=True, auto_status=True)
func (m *Module) controllerBuiltin(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	client, err := m.ensureDefaultClient(thread)
	if err != nil {
		return nil, fmt.Errorf("k8s.controller: %w", err)
	}
	return newK8sController(client, args, kwargs)
}

// controllerMethod constructs a composable K8sController bound to an explicit K8sClient.
// Signature: client.controller(kind, namespace="", labels="", field_selector="", poll="", workers=1, health_port=0, generation_changed=True, auto_status=True)
func (c *K8sClient) controllerMethod(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return newK8sController(c, args, kwargs)
}

func newK8sController(client *K8sClient, args starlark.Tuple, kwargs []starlark.Tuple) (*K8sController, error) {
	var p struct {
		Kind              string `name:"kind" position:"0" required:"true"`
		Namespace         string `name:"namespace"`
		Labels            string `name:"labels"`
		FieldSelector     string `name:"field_selector"`
		Poll              string `name:"poll"`
		Workers           int    `name:"workers"`
		HealthPort        int    `name:"health_port"`
		GenerationChanged *bool  `name:"generation_changed"`
		AutoStatus        *bool  `name:"auto_status"`
	}
	p.Workers = 1
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, fmt.Errorf("k8s.controller: %w", err)
	}

	if p.Kind == "" {
		return nil, fmt.Errorf("k8s.controller: kind must not be empty")
	}
	if p.Workers < 1 {
		return nil, fmt.Errorf("k8s.controller: workers must be >= 1, got %d", p.Workers)
	}
	if p.HealthPort < 0 || p.HealthPort > 65535 {
		return nil, fmt.Errorf("k8s.controller: health_port must be between 0 and 65535, got %d", p.HealthPort)
	}

	var pollInterval time.Duration
	if p.Poll != "" {
		d, err := libkite.ParseDuration(p.Poll, "k8s.controller", "poll")
		if err != nil {
			return nil, err
		}
		if d <= 0 {
			return nil, fmt.Errorf("k8s.controller: poll must be positive, got %s", p.Poll)
		}
		pollInterval = d
	}

	gvr, namespaced, err := client.resolver.Resolve(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.controller: %w", err)
	}

	genChanged := true
	if p.GenerationChanged != nil {
		genChanged = *p.GenerationChanged
	}
	autoStatus := true
	if p.AutoStatus != nil {
		autoStatus = *p.AutoStatus
	}

	ns := p.Namespace
	if ns == "" && namespaced {
		ns = client.namespace
	}

	return &K8sController{
		kind:                 p.Kind,
		gvr:                  gvr,
		namespaced:           namespaced,
		namespace:            ns,
		labels:               p.Labels,
		fieldSelector:        p.FieldSelector,
		poll:                 pollInterval,
		workers:              p.Workers,
		maxRetries:           5,
		backoff:              5 * time.Second,
		generationChanged:    genChanged,
		autoStatus:           autoStatus,
		healthPort:           p.HealthPort,
		client:               client,
		cache:                make(map[string]*unstructured.Unstructured),
		echoKeys:             make(map[string]time.Time),
		watchedGVRs:          make(map[schema.GroupVersionResource]context.CancelFunc),
		watchedGVRNamespaced: make(map[schema.GroupVersionResource]bool),
		childIndex:           make(map[schema.GroupVersionResource]map[string]childEntry),
		childSynced:          make(map[schema.GroupVersionResource]bool),
	}, nil
}

func (c *K8sController) ensureMutable(method string) error {
	if c.frozen.Load() {
		return fmt.Errorf("k8s.controller.%s: cannot mutate frozen controller", method)
	}
	if c.running {
		return fmt.Errorf("k8s.controller.%s: cannot mutate running controller", method)
	}
	return nil
}

func unpackCallableArg(method string, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Callable, error) {
	var raw starlark.Value
	if err := starlark.UnpackArgs("k8s.controller."+method, args, kwargs, "fn", &raw); err != nil {
		return nil, err
	}
	cb, ok := raw.(starlark.Callable)
	if !ok {
		return nil, fmt.Errorf("k8s.controller.%s: fn must be callable, got %s", method, raw.Type())
	}
	return cb, nil
}

func (c *K8sController) onReconcileMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	cb, err := unpackCallableArg("on_reconcile", args, kwargs)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureMutable("on_reconcile"); err != nil {
		return nil, err
	}
	c.reconcileFn = cb
	return starlark.None, nil
}

func (c *K8sController) onFinalizeMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var raw starlark.Value
	var name string
	if err := starlark.UnpackArgs("k8s.controller.on_finalize", args, kwargs, "fn", &raw, "name?", &name); err != nil {
		return nil, err
	}
	cb, ok := raw.(starlark.Callable)
	if !ok {
		return nil, fmt.Errorf("k8s.controller.on_finalize: fn must be callable, got %s", raw.Type())
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureMutable("on_finalize"); err != nil {
		return nil, err
	}

	if name == "" {
		res := strings.ToLower(c.gvr.Resource)
		if c.gvr.Group != "" {
			name = fmt.Sprintf("%s.%s/finalizer", res, c.gvr.Group)
		} else {
			name = fmt.Sprintf("%s/finalizer", res)
		}
	}

	c.finalizeFn = cb
	c.finalizerName = name
	return starlark.None, nil
}

func (c *K8sController) onCreateMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	cb, err := unpackCallableArg("on_create", args, kwargs)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureMutable("on_create"); err != nil {
		return nil, err
	}
	c.onCreateFn = cb
	return starlark.None, nil
}

func (c *K8sController) onUpdateMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	cb, err := unpackCallableArg("on_update", args, kwargs)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureMutable("on_update"); err != nil {
		return nil, err
	}
	c.onUpdateFn = cb
	return starlark.None, nil
}

func (c *K8sController) onDeleteMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	cb, err := unpackCallableArg("on_delete", args, kwargs)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureMutable("on_delete"); err != nil {
		return nil, err
	}
	c.onDeleteFn = cb
	return starlark.None, nil
}

func (c *K8sController) filterMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	cb, err := unpackCallableArg("filter", args, kwargs)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureMutable("filter"); err != nil {
		return nil, err
	}
	c.predicateFn = cb
	return starlark.None, nil
}

func (c *K8sController) watchMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var kind string
	var mapVal starlark.Value = starlark.None
	if err := starlark.UnpackArgs("k8s.controller.watch", args, kwargs, "kind", &kind, "map?", &mapVal); err != nil {
		return nil, err
	}
	if kind == "" {
		return nil, fmt.Errorf("k8s.controller.watch: kind must not be empty")
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureMutable("watch"); err != nil {
		return nil, err
	}
	if c.client == nil {
		return nil, fmt.Errorf("k8s.controller.watch: no client bound")
	}

	if mapVal != nil && mapVal != starlark.None {
		mapFn, ok := mapVal.(starlark.Callable)
		if !ok {
			return nil, fmt.Errorf("k8s.controller.watch: map must be callable, got %s", mapVal.Type())
		}
		rgvr, rnamespaced, err := c.client.resolver.Resolve(kind)
		if err != nil {
			return nil, fmt.Errorf("k8s.controller.watch: resolve %q: %w", kind, err)
		}
		c.watchRelated = append(c.watchRelated, relatedWatcher{
			kind:       kind,
			gvr:        rgvr,
			namespaced: rnamespaced,
			mapFn:      mapFn,
		})
		return starlark.None, nil
	}

	if _, _, err := c.client.resolver.Resolve(kind); err != nil {
		return nil, fmt.Errorf("k8s.controller.watch: resolve %q: %w", kind, err)
	}
	if !slices.Contains(c.watchOwned, kind) {
		c.watchOwned = append(c.watchOwned, kind)
	}
	return starlark.None, nil
}

func (c *K8sController) leaderElectionMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		ID        string `name:"id"`
		Namespace string `name:"namespace"`
		Identity  string `name:"identity"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, fmt.Errorf("k8s.controller.leader_election: %w", err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureMutable("leader_election"); err != nil {
		return nil, err
	}

	id := p.ID
	if id == "" {
		id = c.kind + "-controller"
	}
	ns := p.Namespace
	if ns == "" {
		ns = c.namespace
		if ns == "" && c.client != nil {
			ns = c.client.namespace
		}
	}

	c.enableLeaderElection = true
	c.leaderElectionID = id
	c.leaderElectionNS = ns
	c.leaderElectionIdentity = p.Identity
	return starlark.None, nil
}

func (c *K8sController) retryMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		MaxRetries int    `name:"max_retries"`
		Backoff    string `name:"backoff"`
	}
	p.MaxRetries = 5
	p.Backoff = "5s"
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, fmt.Errorf("k8s.controller.retry: %w", err)
	}
	if p.MaxRetries < 0 {
		return nil, fmt.Errorf("k8s.controller.retry: max_retries must be >= 0, got %d", p.MaxRetries)
	}
	backoffDur, err := libkite.ParseDuration(p.Backoff, "k8s.controller.retry", "backoff")
	if err != nil {
		return nil, err
	}
	if backoffDur <= 0 {
		return nil, fmt.Errorf("k8s.controller.retry: backoff must be positive, got %s", p.Backoff)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureMutable("retry"); err != nil {
		return nil, err
	}

	c.maxRetries = p.MaxRetries
	c.backoff = backoffDur
	return starlark.None, nil
}

func (c *K8sController) startMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs("k8s.controller.start", args, kwargs); err != nil {
		return nil, err
	}
	if _, err := c.startInternal(thread, "start"); err != nil {
		return nil, err
	}
	return starlark.None, nil
}

func (c *K8sController) stopMethod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs("k8s.controller.stop", args, kwargs); err != nil {
		return nil, err
	}
	c.stopInternal()
	return starlark.None, nil
}

func (c *K8sController) runMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs("k8s.controller.run", args, kwargs); err != nil {
		return nil, err
	}
	done, err := c.startInternal(thread, "run")
	if err != nil {
		return nil, err
	}

	rt := libkite.GetRuntime(thread)
	var registeredInterrupt, registeredTerminated bool
	if rt != nil {
		defaultStop := starlark.NewBuiltin("k8s.controller.default_stop", func(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
			c.stopInternal()
			return starlark.None, nil
		})
		if !rt.HasSignalHandler("interrupt") {
			rt.RegisterSignalHandler("interrupt", defaultStop)
			registeredInterrupt = true
		}
		if !rt.HasSignalHandler("terminated") {
			rt.RegisterSignalHandler("terminated", defaultStop)
			registeredTerminated = true
		}
		defer func() {
			if registeredInterrupt {
				rt.UnregisterSignalHandler("interrupt")
			}
			if registeredTerminated {
				rt.UnregisterSignalHandler("terminated")
			}
		}()
	}

	ctx := libkite.ThreadContext(thread)
	select {
	case <-done:
	case <-ctx.Done():
		c.stopInternal()
	}
	return starlark.None, nil
}

func newChildThread(parent *starlark.Thread, name string, ctx context.Context) (*starlark.Thread, func()) {
	var th *starlark.Thread
	if rt := libkite.GetRuntime(parent); rt != nil {
		th = rt.NewThread(name)
	} else {
		th = &starlark.Thread{Name: name}
		if parent != nil {
			th.Print = parent.Print
			if perms := libkite.GetPermissions(parent); perms != nil {
				libkite.SetPermissions(th, perms)
			}
		}
	}
	if ctx != nil {
		libkite.SetThreadContext(th, ctx)
		return th, libkite.WatchContext(ctx, th)
	}
	return th, func() {}
}

func (c *K8sController) startInternal(thread *starlark.Thread, caller string) (chan struct{}, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.running {
		return nil, fmt.Errorf("k8s.controller.%s: controller is already running", caller)
	}
	if c.client == nil {
		return nil, fmt.Errorf("k8s.controller.%s: no client bound", caller)
	}
	if c.reconcileFn == nil && c.finalizeFn == nil && c.onCreateFn == nil && c.onUpdateFn == nil && c.onDeleteFn == nil {
		return nil, fmt.Errorf("k8s.controller.%s: at least one handler required (on_reconcile, on_finalize, on_create, on_update, or on_delete)", caller)
	}

	permRes := c.client.permResource()
	if err := libkite.Check(thread, "k8s", "read", "controller", permRes); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "k8s", "write", "controller", permRes); err != nil {
		return nil, err
	}
	if c.healthPort > 0 {
		if err := libkite.Check(thread, "http", "server", "controller_health", fmt.Sprintf(":%d", c.healthPort)); err != nil {
			return nil, err
		}
	}

	ctx, cancel := context.WithCancel(libkite.ThreadContext(thread))

	var healthLn net.Listener
	if c.healthPort > 0 {
		var err error
		healthLn, err = net.Listen("tcp", fmt.Sprintf(":%d", c.healthPort))
		if err != nil {
			cancel()
			return nil, fmt.Errorf("k8s.controller.%s: health server listen: %w", caller, err)
		}
	}

	var elector *leaderelection.LeaderElector
	if c.enableLeaderElection {
		var err error
		elector, err = c.newLeaderElector(cancel)
		if err != nil {
			if healthLn != nil {
				_ = healthLn.Close()
			}
			cancel()
			return nil, fmt.Errorf("k8s.controller.%s: leader election: %w", caller, err)
		}
	}

	done := make(chan struct{})

	c.thread = thread
	c.ctx = ctx
	c.cancel = cancel
	c.done = done
	c.running = true
	c.leading.Store(false)

	c.autoWatchMu.Lock()
	c.stopping = false
	c.watchedGVRs = make(map[schema.GroupVersionResource]context.CancelFunc)
	c.watchedGVRNamespaced = make(map[schema.GroupVersionResource]bool)
	c.autoWatchMu.Unlock()

	c.workerMu.Lock()
	c.workersStopping = false
	c.workerMu.Unlock()

	c.queue = workqueue.NewRateLimitingQueue(workqueue.NewItemExponentialFailureRateLimiter(c.backoff, 5*time.Minute))

	// Primary resource watch
	c.loopWG.Go(func() {
		c.watchLoop()
	})

	// Upfront owned resource watches
	for _, ownedKind := range c.watchOwned {
		if gvr, childNS, err := c.client.resolver.Resolve(ownedKind); err == nil {
			c.autoWatchWithScope(gvr, childNS)
		} else {
			kind := ownedKind
			c.loopWG.Go(func() {
				c.watchOwnedLoop(kind)
			})
		}
	}

	// Related unowned resource watches
	for _, rw := range c.watchRelated {
		watcher := rw
		c.loopWG.Go(func() {
			c.watchRelatedLoop(watcher)
		})
	}

	// Health server
	if healthLn != nil {
		c.loopWG.Go(func() {
			c.runHealthServer(ctx, healthLn)
		})
	}

	// Workers or leader-elected workers
	if elector != nil {
		c.loopWG.Go(func() {
			elector.Run(ctx)
		})
	} else {
		c.startWorkers(&c.workerWG)
	}

	go func() {
		<-ctx.Done()

		c.autoWatchMu.Lock()
		c.stopping = true
		for _, cancelWatch := range c.watchedGVRs {
			cancelWatch()
		}
		c.autoWatchMu.Unlock()

		c.workerMu.Lock()
		c.workersStopping = true
		c.workerMu.Unlock()

		c.queue.ShutDown()
		c.watchWG.Wait()
		c.workerWG.Wait()
		c.loopWG.Wait()

		c.mu.Lock()
		c.running = false
		c.mu.Unlock()
		close(done)
	}()

	libkite.RegisterCleanup(thread, c.stopInternal)
	return done, nil
}

func (c *K8sController) stopInternal() {
	c.mu.Lock()
	cancel := c.cancel
	done := c.done
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// startWorkers launches worker goroutines that process the queue.
func (c *K8sController) startWorkers(wg *sync.WaitGroup) {
	c.workerMu.Lock()
	defer c.workerMu.Unlock()
	if c.workersStopping {
		return
	}
	c.leading.Store(true)
	for range c.workers {
		wg.Go(func() {
			c.workerLoop()
		})
	}
}

// newLeaderElector creates the distributed Lease-based leader elector before
// starting controller loops so initialization errors surface immediately.
func (c *K8sController) newLeaderElector(cancel context.CancelFunc) (*leaderelection.LeaderElector, error) {
	clientset, err := c.client.getClientset()
	if err != nil {
		return nil, fmt.Errorf("failed to create clientset: %w", err)
	}

	id := c.leaderElectionIdentity
	if id == "" {
		host, err := os.Hostname()
		if err != nil {
			id = fmt.Sprintf("controller-%d", os.Getpid())
		} else {
			id = fmt.Sprintf("%s_%d", host, os.Getpid())
		}
	}

	lock := &resourcelock.LeaseLock{
		LeaseMeta: metav1.ObjectMeta{
			Name:      c.leaderElectionID,
			Namespace: c.leaderElectionNS,
		},
		Client: clientset.CoordinationV1(),
		LockConfig: resourcelock.ResourceLockConfig{
			Identity: id,
		},
	}

	return leaderelection.NewLeaderElector(leaderelection.LeaderElectionConfig{
		Lock:            lock,
		LeaseDuration:   15 * time.Second,
		RenewDeadline:   10 * time.Second,
		RetryPeriod:     2 * time.Second,
		ReleaseOnCancel: true,
		Callbacks: leaderelection.LeaderCallbacks{
			OnStartedLeading: func(ctx context.Context) {
				if ctx.Err() != nil {
					return
				}
				fmt.Fprintf(os.Stderr, "k8s.controller: started leading (%s)\n", id)
				c.startWorkers(&c.workerWG)
			},
			OnStoppedLeading: func() {
				c.leading.Store(false)
				fmt.Fprintf(os.Stderr, "k8s.controller: stopped leading\n")
				cancel()
			},
			OnNewLeader: func(identity string) {
				if identity != id {
					fmt.Fprintf(os.Stderr, "k8s.controller: new leader: %s\n", identity)
				}
			},
		},
	})
}

func (c *K8sController) healthHandler(ctx context.Context) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if ctx != nil && ctx.Err() != nil {
			http.Error(w, "shutting down", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if ctx != nil && ctx.Err() != nil {
			http.Error(w, "shutting down", http.StatusServiceUnavailable)
			return
		}
		if c.enableLeaderElection && !c.leading.Load() {
			http.Error(w, "standby (not leader)", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	return mux
}

func (c *K8sController) runHealthServer(parentCtx context.Context, ln net.Listener) {
	srv := &http.Server{
		Handler:           c.healthHandler(parentCtx),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	var wg sync.WaitGroup
	wg.Go(func() {
		<-ctx.Done()
		shutdownCtx, sdCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer sdCancel()
		_ = srv.Shutdown(shutdownCtx)
	})

	fmt.Fprintf(os.Stderr, "k8s.controller: health server listening on %s\n", ln.Addr().String())
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "k8s.controller: health server error: %v\n", err)
	}
	cancel()
	wg.Wait()
}

func (c *K8sController) emitEvent(obj *unstructured.Unstructured, eventType, reason, message string) {
	if c.client == nil {
		return
	}
	cs, err := c.client.getClientset()
	if err != nil || cs == nil {
		return
	}

	ns := obj.GetNamespace()
	if ns == "" {
		ns = c.namespace
	}
	if ns == "" {
		ns = "default"
	}

	t := metav1.Now()
	ev := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:      newEventName(obj.GetName(), t),
			Namespace: ns,
		},
		InvolvedObject: corev1.ObjectReference{
			APIVersion: obj.GetAPIVersion(),
			Kind:       obj.GetKind(),
			Name:       obj.GetName(),
			Namespace:  obj.GetNamespace(),
			UID:        obj.GetUID(),
		},
		Reason:         reason,
		Message:        message,
		Type:           eventType,
		FirstTimestamp: t,
		LastTimestamp:  t,
		Count:          1,
		Source: corev1.EventSource{
			Component: "starkite-controller",
		},
	}

	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()

	_, _ = cs.CoreV1().Events(ns).Create(ctx, ev, metav1.CreateOptions{})
}

func keyForObject(obj *unstructured.Unstructured) string {
	ns := obj.GetNamespace()
	name := obj.GetName()
	if ns != "" {
		return ns + "/" + name
	}
	return name
}

func splitKey(key string) (namespace, name string) {
	parts := strings.SplitN(key, "/", 2)
	if len(parts) == 2 {
		return parts[0], parts[1]
	}
	return "", parts[0]
}
