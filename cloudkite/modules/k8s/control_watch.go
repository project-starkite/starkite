package k8s

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"go.starlark.net/starlark"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/project-starkite/starkite/libkite"
)

func (c *controller) runWatchLoop(ctx context.Context, label string, fn func() error) {
	backoff := time.Second
	const maxBackoff = 30 * time.Second

	for {
		if ctx.Err() != nil {
			return
		}

		err := fn()
		if ctx.Err() != nil {
			return
		}

		if err != nil {
			fmt.Fprintf(os.Stderr, "k8s.control: %s error: %v, reconnecting in %v\n", label, err, backoff)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (c *controller) watchLoop() {
	c.runWatchLoop(c.ctx, "watch", c.doWatch)
}

func (c *controller) doWatch() error {
	if c.client == nil || c.client.dynClient == nil {
		return fmt.Errorf("dynamic client not initialized")
	}
	opts := metav1.ListOptions{}
	if c.labels != "" {
		opts.LabelSelector = c.labels
	}
	if c.fieldSelector != "" {
		opts.FieldSelector = c.fieldSelector
	}

	watcher, err := c.client.listResourceClient(c.gvr, c.namespaced, c.namespace).Watch(c.ctx, opts)
	if err != nil {
		return fmt.Errorf("watch %s: %w", c.kind, err)
	}
	defer watcher.Stop()

	for {
		select {
		case <-c.ctx.Done():
			return nil
		case event, ok := <-watcher.ResultChan():
			if !ok {
				return fmt.Errorf("watch channel closed")
			}

			obj, ok := event.Object.(*unstructuredObj)
			if !ok {
				continue
			}

			// Suppress self-echoed events from status updates performed by this controller
			uid := string(obj.GetUID())
			rv := obj.GetResourceVersion()
			if uid != "" && rv != "" && c.isSelfEcho(uid, rv) {
				continue
			}

			// Apply predicate before enqueuing
			if c.predicateFn != nil {
				if !c.applyPredicate(string(event.Type), obj) {
					continue
				}
			}

			key := keyForObject(obj)

			// Save previous version before updating cache (for on_update old/new)
			c.cacheMu.Lock()
			var old *unstructured.Unstructured
			if prev := c.cache[key]; prev != nil {
				old = prev.DeepCopy()
			}
			c.cache[key] = obj.DeepCopy()
			c.cacheMu.Unlock()

			// Inherent generation filter: skip enqueuing when generation hasn't changed on MODIFIED events
			if c.generationChanged && event.Type == watch.Modified {
				if old != nil && obj.GetGeneration() != 0 && old.GetGeneration() == obj.GetGeneration() {
					continue
				}
			}

			// Enqueue with previous version
			c.queue.Add(queueItem{
				key:       key,
				eventType: string(event.Type),
				old:       old,
			})
		}
	}
}

func (c *controller) resyncLoop() {
	ticker := time.NewTicker(c.resync)
	defer ticker.Stop()

	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			c.doResync()
		}
	}
}

func (c *controller) doResync() {
	opts := metav1.ListOptions{}
	if c.labels != "" {
		opts.LabelSelector = c.labels
	}
	if c.fieldSelector != "" {
		opts.FieldSelector = c.fieldSelector
	}

	list, err := c.client.listResourceClient(c.gvr, c.namespaced, c.namespace).List(c.ctx, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "k8s.control: resync list error: %v\n", err)
		return
	}

	for i := range list.Items {
		obj := &list.Items[i]

		// Apply predicate before enqueuing
		if c.predicateFn != nil {
			if !c.applyPredicate(string(watch.Added), obj) {
				continue
			}
		}

		key := keyForObject(obj)

		c.cacheMu.Lock()
		c.cache[key] = obj.DeepCopy()
		c.cacheMu.Unlock()

		c.queue.Add(queueItem{
			key:       key,
			eventType: string(watch.Added),
		})
	}
}

func (c *controller) watchOwnedLoop(ownedKind string) {
	c.runWatchLoop(c.ctx, "owned watch "+ownedKind, func() error {
		return c.doWatchOwned(ownedKind)
	})
}

func (c *controller) doWatchOwned(ownedKind string) error {
	gvr, namespaced, err := c.client.resolver.Resolve(ownedKind)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", ownedKind, err)
	}

	opts := metav1.ListOptions{}
	watcher, err := c.client.listResourceClient(gvr, namespaced, c.namespace).Watch(c.ctx, opts)
	if err != nil {
		return fmt.Errorf("watch %s: %w", ownedKind, err)
	}
	defer watcher.Stop()

	for {
		select {
		case <-c.ctx.Done():
			return nil
		case event, ok := <-watcher.ResultChan():
			if !ok {
				return fmt.Errorf("watch channel closed")
			}

			obj, ok := event.Object.(*unstructuredObj)
			if !ok {
				continue
			}

			// Look up ownerReferences — enqueue parent if it matches the controller's primary kind
			for _, ref := range obj.GetOwnerReferences() {
				if c.matchesOwnerRef(ref) {
					parentKey := obj.GetNamespace() + "/" + ref.Name
					if obj.GetNamespace() == "" {
						parentKey = ref.Name
					}
					if c.queue != nil {
						c.queue.Add(queueItem{
							key:       parentKey,
							eventType: string(watch.Modified),
						})
					}
				}
			}
		}
	}
}

func (c *controller) resolveChildNamespaced(gvr schema.GroupVersionResource) bool {
	c.autoWatchMu.Lock()
	if c.watchedGVRNamespaced != nil {
		if nsFlag, ok := c.watchedGVRNamespaced[gvr]; ok {
			c.autoWatchMu.Unlock()
			return nsFlag
		}
	}
	c.autoWatchMu.Unlock()

	if c.client != nil && c.client.resolver != nil {
		key := gvr.Group + "/" + gvr.Version + "/" + gvr.Resource
		if gvr.Group == "" {
			key = "core/" + gvr.Version + "/" + gvr.Resource
		}
		if _, resolvedNS, err := c.client.resolver.Resolve(key); err == nil {
			return resolvedNS
		}
	}
	return c.namespaced
}

// AutoWatch registers a child GVR to be watched dynamically.
// If an event occurs on a resource of this GVR with an ownerReference
// pointing to the controller's kind, the parent custom resource is enqueued.
func (c *controller) AutoWatch(gvr schema.GroupVersionResource) {
	c.autoWatchWithScope(gvr, c.resolveChildNamespaced(gvr))
}

func (c *controller) autoWatchWithScope(gvr schema.GroupVersionResource, namespaced bool) {
	c.autoWatchMu.Lock()
	defer c.autoWatchMu.Unlock()

	if c.stopping || c.ctx == nil || c.ctx.Err() != nil {
		return
	}
	if c.watchedGVRs == nil {
		c.watchedGVRs = make(map[schema.GroupVersionResource]context.CancelFunc)
	}
	if c.watchedGVRNamespaced == nil {
		c.watchedGVRNamespaced = make(map[schema.GroupVersionResource]bool)
	}
	c.watchedGVRNamespaced[gvr] = namespaced

	if _, exists := c.watchedGVRs[gvr]; exists || gvr == c.gvr {
		return
	}

	watchCtx, cancel := context.WithCancel(c.ctx)
	c.watchedGVRs[gvr] = cancel

	if c.client != nil && c.client.dynClient != nil {
		c.watchWG.Go(func() {
			c.runDynamicChildWatch(watchCtx, gvr, namespaced)
		})
	}
}

func (c *controller) runDynamicChildWatch(ctx context.Context, gvr schema.GroupVersionResource, namespaced bool) {
	c.runWatchLoop(ctx, fmt.Sprintf("dynamic child watch %v", gvr), func() error {
		return c.doWatchDynamicChild(ctx, gvr, namespaced)
	})
}

func (c *controller) doWatchDynamicChild(ctx context.Context, gvr schema.GroupVersionResource, namespaced bool) error {
	if c.client == nil || c.client.dynClient == nil {
		return fmt.Errorf("dynamic client not initialized")
	}
	defer c.clearChildSync(gvr)

	resClient := c.client.listResourceClient(gvr, namespaced, c.namespace)
	list, err := resClient.List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list child %v: %w", gvr, err)
	}
	c.replaceChildIndex(gvr, list.Items)

	opts := metav1.ListOptions{ResourceVersion: list.GetResourceVersion()}
	watcher, err := resClient.Watch(ctx, opts)
	if err != nil {
		return fmt.Errorf("watch child %v: %w", gvr, err)
	}
	defer watcher.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-watcher.ResultChan():
			if !ok {
				return fmt.Errorf("child watch channel closed")
			}

			obj, ok := event.Object.(*unstructuredObj)
			if !ok {
				continue
			}

			c.applyChildWatchEvent(gvr, event.Type, obj)

			// Check ownerReferences — enqueue parent if it matches controller kind
			for _, ref := range obj.GetOwnerReferences() {
				if c.matchesOwnerRef(ref) {
					parentKey := obj.GetNamespace() + "/" + ref.Name
					if obj.GetNamespace() == "" {
						parentKey = ref.Name
					}
					if c.queue != nil {
						c.queue.Add(queueItem{
							key:       parentKey,
							eventType: string(watch.Modified),
						})
					}
				}
			}
		}
	}
}

func childIndexKey(gvr schema.GroupVersionResource, ns, name string) string {
	return gvr.String() + "/" + ns + "/" + name
}

func ownerUIDSet(refs []metav1.OwnerReference) map[string]struct{} {
	if len(refs) == 0 {
		return nil
	}
	uids := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		if uid := string(ref.UID); uid != "" {
			uids[uid] = struct{}{}
		}
	}
	return uids
}

func (c *controller) replaceChildIndex(gvr schema.GroupVersionResource, items []unstructured.Unstructured) {
	entries := make(map[string]childEntry, len(items))
	for i := range items {
		item := &items[i]
		key := childIndexKey(gvr, item.GetNamespace(), item.GetName())
		entries[key] = childEntry{
			namespace: item.GetNamespace(),
			name:      item.GetName(),
			ownerUIDs: ownerUIDSet(item.GetOwnerReferences()),
		}
	}

	c.childMu.Lock()
	if c.childIndex == nil {
		c.childIndex = make(map[schema.GroupVersionResource]map[string]childEntry)
	}
	if c.childSynced == nil {
		c.childSynced = make(map[schema.GroupVersionResource]bool)
	}
	c.childIndex[gvr] = entries
	c.childSynced[gvr] = true
	c.childMu.Unlock()
}

func (c *controller) applyChildWatchEvent(gvr schema.GroupVersionResource, eventType watch.EventType, obj *unstructured.Unstructured) {
	key := childIndexKey(gvr, obj.GetNamespace(), obj.GetName())

	c.childMu.Lock()
	defer c.childMu.Unlock()
	if c.childIndex == nil {
		c.childIndex = make(map[schema.GroupVersionResource]map[string]childEntry)
	}
	entries := c.childIndex[gvr]
	if eventType == watch.Deleted {
		if entries != nil {
			delete(entries, key)
		}
		return
	}
	if entries == nil {
		entries = make(map[string]childEntry)
		c.childIndex[gvr] = entries
	}
	entries[key] = childEntry{
		namespace: obj.GetNamespace(),
		name:      obj.GetName(),
		ownerUIDs: ownerUIDSet(obj.GetOwnerReferences()),
	}
}

func (c *controller) clearChildSync(gvr schema.GroupVersionResource) {
	c.childMu.Lock()
	if c.childSynced != nil {
		c.childSynced[gvr] = false
	}
	c.childMu.Unlock()
}

func (c *controller) recordChildIfSynced(gvr schema.GroupVersionResource, obj *unstructured.Unstructured) {
	if obj == nil {
		return
	}
	key := childIndexKey(gvr, obj.GetNamespace(), obj.GetName())
	c.childMu.Lock()
	defer c.childMu.Unlock()
	if c.childSynced == nil || !c.childSynced[gvr] {
		return
	}
	if c.childIndex == nil {
		c.childIndex = make(map[schema.GroupVersionResource]map[string]childEntry)
	}
	entries := c.childIndex[gvr]
	if entries == nil {
		entries = make(map[string]childEntry)
		c.childIndex[gvr] = entries
	}
	entries[key] = childEntry{
		namespace: obj.GetNamespace(),
		name:      obj.GetName(),
		ownerUIDs: ownerUIDSet(obj.GetOwnerReferences()),
	}
}

func (c *controller) matchesOwnerRef(ref metav1.OwnerReference) bool {
	if strings.EqualFold(ref.Kind, c.kind) ||
		strings.EqualFold(ref.Kind+"s", c.kind) ||
		strings.EqualFold(ref.Kind, c.kind+"s") ||
		strings.EqualFold(ref.Kind, c.gvr.Resource) ||
		strings.EqualFold(ref.Kind+"s", c.gvr.Resource) {
		return true
	}
	if c.client != nil && c.client.resolver != nil {
		if gvr, _, err := c.client.resolver.Resolve(ref.Kind); err == nil {
			return gvr == c.gvr
		}
	}
	return false
}

func (c *controller) watchRelatedLoop(r relatedWatcher) {
	c.runWatchLoop(c.ctx, "related watch "+r.kind, func() error {
		return c.doWatchRelated(r)
	})
}

func (c *controller) doWatchRelated(r relatedWatcher) error {
	if c.client == nil || c.client.dynClient == nil {
		return fmt.Errorf("dynamic client not initialized")
	}
	opts := metav1.ListOptions{}
	watcher, err := c.client.listResourceClient(r.gvr, r.namespaced, c.namespace).Watch(c.ctx, opts)
	if err != nil {
		return fmt.Errorf("watch related %s: %w", r.kind, err)
	}
	defer watcher.Stop()

	for {
		select {
		case <-c.ctx.Done():
			return nil
		case event, ok := <-watcher.ResultChan():
			if !ok {
				return fmt.Errorf("related watch channel closed")
			}

			obj, ok := event.Object.(*unstructuredObj)
			if !ok {
				continue
			}

			childThread, stopChild := newChildThread(c.thread, "related-mapper", c.ctx)
			childThread.SetLocal(ActiveControllerKey, c)

			attrDict := unstructuredToAttrDict(obj.DeepCopy())
			res, err := libkite.CallSafe(childThread, r.mapFn, starlark.Tuple{attrDict}, nil)
			stopChild()
			if err != nil {
				fmt.Fprintf(os.Stderr, "k8s.control: map_func error for %s on %s/%s: %v\n", r.kind, obj.GetNamespace(), obj.GetName(), err)
				continue
			}

			c.enqueueMappedKeys(res)
		}
	}
}

func (c *controller) enqueueMappedKeys(res starlark.Value) {
	if res == nil || res == starlark.None {
		return
	}

	enqueueOne := func(v starlark.Value) {
		switch item := v.(type) {
		case starlark.String:
			key := string(item)
			if key != "" {
				if !strings.Contains(key, "/") && c.namespaced && c.namespace != "" {
					key = c.namespace + "/" + key
				}
				c.queue.Add(queueItem{
					key:       key,
					eventType: string(watch.Modified),
				})
			}
		case *starlark.Dict:
			var name, ns string
			if nVal, found, _ := item.Get(starlark.String("name")); found {
				if s, ok := starlark.AsString(nVal); ok {
					name = s
				}
			}
			if nsVal, found, _ := item.Get(starlark.String("namespace")); found {
				if s, ok := starlark.AsString(nsVal); ok {
					ns = s
				}
			}
			if name != "" {
				key := name
				if ns != "" {
					key = ns + "/" + name
				} else if c.namespaced && c.namespace != "" {
					key = c.namespace + "/" + name
				}
				c.queue.Add(queueItem{
					key:       key,
					eventType: string(watch.Modified),
				})
			}
		case *AttrDict:
			m := item.ToMap()
			name, _ := m["name"].(string)
			ns, _ := m["namespace"].(string)
			if name != "" {
				key := name
				if ns != "" {
					key = ns + "/" + name
				} else if c.namespaced && c.namespace != "" {
					key = c.namespace + "/" + name
				}
				c.queue.Add(queueItem{
					key:       key,
					eventType: string(watch.Modified),
				})
			}
		}
	}

	switch v := res.(type) {
	case *starlark.List:
		for i := range v.Len() {
			enqueueOne(v.Index(i))
		}
	case starlark.Tuple:
		for _, elem := range v {
			enqueueOne(elem)
		}
	default:
		enqueueOne(v)
	}
}

// applyPredicate calls the predicate function and returns true if the event should be enqueued.
func (c *controller) applyPredicate(eventType string, obj *unstructuredObj) bool {
	filterThread, stopFilter := newChildThread(c.thread, "controller-predicate", c.ctx)
	defer stopFilter()
	attrDict := unstructuredToAttrDict(obj.DeepCopy())
	result, err := libkite.CallSafe(filterThread, c.predicateFn, starlark.Tuple{
		starlark.String(eventType),
		attrDict,
	}, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "k8s.control: predicate error: %v\n", err)
		return false
	}
	if b, ok := result.(starlark.Bool); ok {
		return bool(b)
	}
	return true
}
