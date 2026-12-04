package k8s

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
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
// Controller — k8s.control() implementation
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

// controlBuiltin is the k8s.control() function that blocks like http.serve().
func (m *Module) controlBuiltin(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	client, err := m.ensureDefaultClient(thread)
	if err != nil {
		return nil, fmt.Errorf("k8s.control: %w", err)
	}

	// Extract callable and complex kwargs before startype parsing
	var reconcileFn, onCreateFn, onUpdateFn, onDeleteFn, finalizeFn starlark.Callable
	var watchOwnedValue starlark.Value
	var watchRelatedValue starlark.Value
	filtered := filterKwargCallable(kwargs, "reconcile", &reconcileFn)
	filtered = filterKwargCallable(filtered, "on_create", &onCreateFn)
	filtered = filterKwargCallable(filtered, "on_update", &onUpdateFn)
	filtered = filterKwargCallable(filtered, "on_delete", &onDeleteFn)
	filtered = filterKwargCallable(filtered, "finalize", &finalizeFn)
	filtered = filterKwargValue(filtered, "watch_owned", &watchOwnedValue)
	filtered = filterKwargValue(filtered, "watch_related", &watchRelatedValue)
	var predicateFn starlark.Callable
	filtered = filterKwargCallable(filtered, "predicate", &predicateFn)

	var p struct {
		Kind                    string `name:"kind" position:"0" required:"true"`
		Namespace               string `name:"namespace"`
		Labels                  string `name:"labels"`
		Resync                  string `name:"resync"`
		Poll                    string `name:"poll"`
		Finalizer               string `name:"finalizer"`
		HealthPort              int    `name:"health_port"`
		Workers                 int    `name:"workers"`
		MaxRetries              int    `name:"max_retries"`
		Backoff                 string `name:"backoff"`
		FieldSelector           string `name:"field_selector"`
		GenerationChanged       *bool  `name:"generation_changed"`
		LeaderElection          bool   `name:"leader_election"`
		LeaderElectionID        string `name:"leader_election_id"`
		LeaderElectionNamespace string `name:"leader_election_namespace"`
		LeaderElectionIdentity  string `name:"leader_election_identity"`
		Identity                string `name:"identity"`
	}
	p.Workers = 1
	p.MaxRetries = 5
	p.Backoff = "5s"
	if err := startype.Args(args, filtered).Go(&p); err != nil {
		return nil, fmt.Errorf("k8s.control: %w", err)
	}

	genChanged := true
	if p.GenerationChanged != nil {
		genChanged = *p.GenerationChanged
	}

	// Validate: at least one handler
	if reconcileFn == nil && onCreateFn == nil && onUpdateFn == nil && onDeleteFn == nil && finalizeFn == nil {
		return nil, fmt.Errorf("k8s.control: at least one handler required (reconcile, finalize, on_create, on_update, or on_delete)")
	}

	if err := libkite.Check(thread, "k8s", "read", "control", p.Kind); err != nil {
		return nil, err
	}
	if err := libkite.Check(thread, "k8s", "write", "control", p.Kind); err != nil {
		return nil, err
	}
	if p.HealthPort > 0 {
		if err := libkite.Check(thread, "http", "server", "control_health", fmt.Sprintf(":%d", p.HealthPort)); err != nil {
			return nil, err
		}
	}

	// Resolve GVR
	gvr, namespaced, err := client.resolver.Resolve(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.control: %w", err)
	}

	// Compute default finalizer name if finalize is configured
	finalizerName := p.Finalizer
	if finalizerName == "" && finalizeFn != nil {
		if gvr.Group != "" {
			finalizerName = fmt.Sprintf("%s.%s/finalizer", strings.ToLower(gvr.Resource), gvr.Group)
		} else {
			finalizerName = fmt.Sprintf("%s/finalizer", strings.ToLower(gvr.Resource))
		}
	}

	// Parse durations
	var resyncInterval time.Duration
	if p.Resync != "" {
		resyncInterval, err = time.ParseDuration(p.Resync)
		if err != nil {
			return nil, fmt.Errorf("k8s.control: invalid resync %q: %w", p.Resync, err)
		}
	}
	var pollInterval time.Duration
	if p.Poll != "" {
		pollInterval, err = time.ParseDuration(p.Poll)
		if err != nil {
			return nil, fmt.Errorf("k8s.control: invalid poll %q: %w", p.Poll, err)
		}
	}
	backoff, err := time.ParseDuration(p.Backoff)
	if err != nil {
		return nil, fmt.Errorf("k8s.control: invalid backoff %q: %w", p.Backoff, err)
	}

	ns := p.Namespace
	if ns == "" && namespaced {
		ns = client.namespace
	}

	// Parse watch_owned list
	var watchOwned []string
	if watchOwnedValue != nil {
		if list, ok := watchOwnedValue.(*starlark.List); ok {
			for i := range list.Len() {
				if s, ok := starlark.AsString(list.Index(i)); ok {
					watchOwned = append(watchOwned, s)
				}
			}
		}
	}

	// Parse watch_related list
	var relatedWatchers []relatedWatcher
	if watchRelatedValue != nil && watchRelatedValue != starlark.None {
		var list []starlark.Value
		switch v := watchRelatedValue.(type) {
		case *starlark.List:
			for i := range v.Len() {
				list = append(list, v.Index(i))
			}
		case starlark.Tuple:
			list = append(list, v...)
		default:
			return nil, fmt.Errorf("k8s.control: 'watch_related' must be a list or tuple, got %s", watchRelatedValue.Type())
		}

		for idx, item := range list {
			var rw relatedWatcher
			switch elem := item.(type) {
			case *starlark.Dict:
				kindVal, found, _ := elem.Get(starlark.String("kind"))
				if !found {
					return nil, fmt.Errorf("k8s.control: watch_related[%d] missing 'kind'", idx)
				}
				kindStr, ok := starlark.AsString(kindVal)
				if !ok {
					return nil, fmt.Errorf("k8s.control: watch_related[%d] 'kind' must be string", idx)
				}
				rw.kind = kindStr

				mapVal, found, _ := elem.Get(starlark.String("map_func"))
				if !found {
					mapVal, found, _ = elem.Get(starlark.String("map"))
				}
				if !found {
					return nil, fmt.Errorf("k8s.control: watch_related[%d] missing 'map_func'", idx)
				}
				mapCallable, ok := mapVal.(starlark.Callable)
				if !ok {
					return nil, fmt.Errorf("k8s.control: watch_related[%d] 'map_func' must be callable, got %s", idx, mapVal.Type())
				}
				rw.mapFn = mapCallable

			case *AttrDict:
				kVal, err := elem.Attr("kind")
				if err != nil || kVal == nil {
					return nil, fmt.Errorf("k8s.control: watch_related[%d] missing 'kind'", idx)
				}
				kindStr, ok := starlark.AsString(kVal)
				if !ok {
					return nil, fmt.Errorf("k8s.control: watch_related[%d] 'kind' must be string", idx)
				}
				rw.kind = kindStr

				mapVal, err := elem.Attr("map_func")
				if err != nil || mapVal == nil {
					mapVal, _ = elem.Attr("map")
				}
				if mapVal == nil {
					return nil, fmt.Errorf("k8s.control: watch_related[%d] missing 'map_func'", idx)
				}
				mapCallable, ok := mapVal.(starlark.Callable)
				if !ok {
					return nil, fmt.Errorf("k8s.control: watch_related[%d] 'map_func' must be callable", idx)
				}
				rw.mapFn = mapCallable

			case starlark.Tuple:
				if elem.Len() < 2 {
					return nil, fmt.Errorf("k8s.control: watch_related[%d] tuple must have (kind, map_func)", idx)
				}
				kindStr, ok := starlark.AsString(elem.Index(0))
				if !ok {
					return nil, fmt.Errorf("k8s.control: watch_related[%d] kind must be string", idx)
				}
				mapCallable, ok := elem.Index(1).(starlark.Callable)
				if !ok {
					return nil, fmt.Errorf("k8s.control: watch_related[%d] map_func must be callable", idx)
				}
				rw.kind = kindStr
				rw.mapFn = mapCallable

			default:
				return nil, fmt.Errorf("k8s.control: watch_related[%d] must be a dict or tuple, got %s", idx, item.Type())
			}

			rgvr, rnamespaced, err := client.resolver.Resolve(rw.kind)
			if err != nil {
				return nil, fmt.Errorf("k8s.control: watch_related[%d] resolve %q: %w", idx, rw.kind, err)
			}
			rw.gvr = rgvr
			rw.namespaced = rnamespaced
			relatedWatchers = append(relatedWatchers, rw)
		}
	}

	// Leader election defaults
	leaderID := p.LeaderElectionID
	if leaderID == "" {
		leaderID = p.Kind + "-controller"
	}
	leaderNS := p.LeaderElectionNamespace
	if leaderNS == "" {
		leaderNS = ns
		if leaderNS == "" {
			leaderNS = client.namespace
		}
	}

	leaderIdentity := p.LeaderElectionIdentity
	if leaderIdentity == "" {
		leaderIdentity = p.Identity
	}

	ctrl := &controller{
		kind:                   p.Kind,
		gvr:                    gvr,
		namespaced:             namespaced,
		namespace:              ns,
		labels:                 p.Labels,
		resync:                 resyncInterval,
		poll:                   pollInterval,
		workers:                p.Workers,
		maxRetries:             p.MaxRetries,
		backoff:                backoff,
		generationChanged:      genChanged,
		reconcileFn:            reconcileFn,
		onCreateFn:             onCreateFn,
		onUpdateFn:             onUpdateFn,
		onDeleteFn:             onDeleteFn,
		finalizeFn:             finalizeFn,
		finalizerName:          finalizerName,
		healthPort:             p.HealthPort,
		watchRelated:           relatedWatchers,
		client:                 client,
		thread:                 thread,
		cache:                  make(map[string]*unstructured.Unstructured),
		watchOwned:             watchOwned,
		predicateFn:            predicateFn,
		fieldSelector:          p.FieldSelector,
		enableLeaderElection:   p.LeaderElection,
		leaderElectionID:       leaderID,
		leaderElectionNS:       leaderNS,
		leaderElectionIdentity: leaderIdentity,
		echoKeys:               make(map[string]time.Time),
		watchedGVRs:            make(map[schema.GroupVersionResource]context.CancelFunc),
		watchedGVRNamespaced:   make(map[schema.GroupVersionResource]bool),
		childIndex:             make(map[schema.GroupVersionResource]map[string]childEntry),
		childSynced:            make(map[schema.GroupVersionResource]bool),
	}

	return ctrl.run()
}

type relatedWatcher struct {
	kind       string
	gvr        schema.GroupVersionResource
	namespaced bool
	mapFn      starlark.Callable
}

type controller struct {
	kind          string
	gvr           schema.GroupVersionResource
	namespaced    bool
	namespace     string
	labels        string
	fieldSelector string
	resync        time.Duration
	poll          time.Duration
	workers       int
	maxRetries    int
	backoff       time.Duration

	generationChanged bool

	reconcileFn   starlark.Callable
	onCreateFn    starlark.Callable
	onUpdateFn    starlark.Callable
	onDeleteFn    starlark.Callable
	finalizeFn    starlark.Callable
	finalizerName string
	predicateFn   starlark.Callable // predicate: fn(event, obj) -> bool
	watchOwned    []string          // owned resource kinds to watch (e.g., ["deployments", "services"])

	healthPort   int
	leading      atomic.Bool
	watchRelated []relatedWatcher

	enableLeaderElection   bool
	leaderElectionID       string
	leaderElectionNS       string
	leaderElectionIdentity string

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

// run starts the controller and blocks until stopped.
func (c *controller) run() (starlark.Value, error) {
	c.ctx, c.cancel = context.WithCancel(libkite.ThreadContext(c.thread))
	defer c.cancel()

	var healthLn net.Listener
	if c.healthPort > 0 {
		var err error
		healthLn, err = net.Listen("tcp", fmt.Sprintf(":%d", c.healthPort))
		if err != nil {
			return nil, fmt.Errorf("k8s.control: health server listen: %w", err)
		}
	}

	var elector *leaderelection.LeaderElector
	if c.enableLeaderElection {
		var err error
		elector, err = c.newLeaderElector()
		if err != nil {
			if healthLn != nil {
				_ = healthLn.Close()
			}
			return nil, fmt.Errorf("k8s.control: leader election: %w", err)
		}
	}

	c.queue = workqueue.NewRateLimitingQueue(workqueue.NewItemExponentialFailureRateLimiter(c.backoff, 5*time.Minute))
	defer c.queue.ShutDown()

	// Install signal handler for graceful shutdown
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		select {
		case <-sigCh:
			c.cancel()
		case <-c.ctx.Done():
		}
	}()

	// Start watch goroutine with reconnect
	var wg sync.WaitGroup
	wg.Go(func() {
		c.watchLoop()
	})

	// Start resync goroutine if configured
	if c.resync > 0 {
		wg.Go(func() {
			c.resyncLoop()
		})
	}

	// Start owned resource watch goroutines
	for _, ownedKind := range c.watchOwned {
		if gvr, childNS, err := c.client.resolver.Resolve(ownedKind); err == nil {
			c.autoWatchWithScope(gvr, childNS)
		} else {
			kind := ownedKind
			wg.Go(func() {
				c.watchOwnedLoop(kind)
			})
		}
	}

	// Start related resource watch goroutines
	for _, rw := range c.watchRelated {
		watcher := rw
		wg.Go(func() {
			c.watchRelatedLoop(watcher)
		})
	}

	// Start health server if configured
	if healthLn != nil {
		wg.Go(func() {
			c.runHealthServer(healthLn)
		})
	}

	// Start worker goroutines (leader-only if leader election enabled)
	if elector != nil {
		wg.Go(func() {
			elector.Run(c.ctx)
		})
	} else {
		c.startWorkers(&c.workerWG)
	}

	// Block until context cancelled
	<-c.ctx.Done()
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
	wg.Wait()

	return starlark.None, nil
}

// startWorkers launches worker goroutines that process the queue.
func (c *controller) startWorkers(wg *sync.WaitGroup) {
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
func (c *controller) newLeaderElector() (*leaderelection.LeaderElector, error) {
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
				fmt.Fprintf(os.Stderr, "k8s.control: started leading (%s)\n", id)
				c.startWorkers(&c.workerWG)
			},
			OnStoppedLeading: func() {
				c.leading.Store(false)
				fmt.Fprintf(os.Stderr, "k8s.control: stopped leading\n")
				c.cancel()
			},
			OnNewLeader: func(identity string) {
				if identity != id {
					fmt.Fprintf(os.Stderr, "k8s.control: new leader: %s\n", identity)
				}
			},
		},
	})
}

func (c *controller) healthHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if c.ctx != nil && c.ctx.Err() != nil {
			http.Error(w, "shutting down", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if c.ctx != nil && c.ctx.Err() != nil {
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

func (c *controller) runHealthServer(ln net.Listener) {
	srv := &http.Server{
		Handler:           c.healthHandler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()

	var wg sync.WaitGroup
	wg.Go(func() {
		<-ctx.Done()
		shutdownCtx, sdCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer sdCancel()
		_ = srv.Shutdown(shutdownCtx)
	})

	fmt.Fprintf(os.Stderr, "k8s.control: health server listening on %s\n", ln.Addr().String())
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "k8s.control: health server error: %v\n", err)
	}
	cancel()
	wg.Wait()
}

func (c *controller) emitEvent(obj *unstructured.Unstructured, eventType, reason, message string) {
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
