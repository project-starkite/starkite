package k8s

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sync/atomic"
	"time"

	"go.starlark.net/starlark"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/project-starkite/starkite/libkite"
)

// RecordSelfEcho records the UID and resourceVersion from a status update performed by this controller.
type reconcileControllerProxy struct {
	ctrl          *K8sController
	targetUID     string
	statusWritten atomic.Bool
}

func (p *reconcileControllerProxy) AutoWatch(gvr schema.GroupVersionResource) {
	p.ctrl.AutoWatch(gvr)
}

func (p *reconcileControllerProxy) RecordSelfEcho(uid, resourceVersion string) {
	p.ctrl.RecordSelfEcho(uid, resourceVersion)
}

func (p *reconcileControllerProxy) MarkStatusWritten(uid string) {
	if uid == "" || p.targetUID == "" || uid == p.targetUID {
		p.statusWritten.Store(true)
	}
}

func (c *K8sController) RecordSelfEcho(uid, resourceVersion string) {
	c.echoMu.Lock()
	defer c.echoMu.Unlock()

	now := time.Now()
	for k, t := range c.echoKeys {
		if now.Sub(t) > time.Minute {
			delete(c.echoKeys, k)
		}
	}
	c.echoKeys[uid+":"+resourceVersion] = now
}

// isSelfEcho returns true if the incoming event matches a recorded self-echo, and consumes the entry.
func (c *K8sController) isSelfEcho(uid, resourceVersion string) bool {
	c.echoMu.Lock()
	defer c.echoMu.Unlock()

	key := uid + ":" + resourceVersion
	if _, exists := c.echoKeys[key]; exists {
		delete(c.echoKeys, key)
		return true
	}
	return false
}

func (c *K8sController) workerLoop() {
	for {
		if c.ctx.Err() != nil {
			return
		}
		if !c.processNextItem() {
			return
		}
	}
}

func (c *K8sController) processNextItem() bool {
	raw, shutdown := c.queue.Get()
	if shutdown {
		return false
	}
	defer c.queue.Done(raw)

	item, ok := raw.(queueItem)
	if !ok {
		c.queue.Forget(raw)
		return true
	}

	err := c.dispatch(item)
	if err != nil {
		fmt.Fprintf(os.Stderr, "k8s.controller: dispatch error on %s: %v\n", item.key, err)
		if c.queue.NumRequeues(raw) < c.maxRetries {
			c.queue.AddRateLimited(raw)
		} else {
			fmt.Fprintf(os.Stderr, "k8s.controller: dropping %s after %d retries: %v\n", item.key, c.maxRetries, err)
			c.queue.Forget(raw)
		}
		return true
	}

	c.queue.Forget(raw)
	return true
}

func (c *K8sController) dispatch(item queueItem) error {
	// Get object from cache
	c.cacheMu.RLock()
	cached, exists := c.cache[item.key]
	var obj *unstructured.Unstructured
	if cached != nil {
		obj = cached.DeepCopy()
	}
	c.cacheMu.RUnlock()

	if !exists && item.eventType != string(watch.Deleted) {
		ns, name := splitKey(item.key)
		fetched, err := c.client.listResourceClient(c.gvr, c.namespaced, ns).Get(c.ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil // object gone, skip
		}
		obj = fetched
	}

	if obj == nil {
		return nil // nothing to reconcile
	}

	attrDict := unstructuredToAttrDict(obj.DeepCopy())

	proxy := &reconcileControllerProxy{
		ctrl:      c,
		targetUID: string(obj.GetUID()),
	}
	childThread, stopWatch := newChildThread(c.thread, "controller-worker", c.ctx)
	defer stopWatch()
	childThread.SetLocal(ActiveControllerKey, proxy)

	isDeleting := !obj.GetDeletionTimestamp().IsZero()

	// Declarative teardown hook (on_finalize)
	if c.finalizeFn != nil {
		if isDeleting {
			if hasFinalizer(obj, c.finalizerName) {
				c.emitEvent(obj, corev1.EventTypeNormal, "Finalizing", "Executing teardown hook")
				if err := c.callFinalize(childThread, attrDict); err != nil {
					fmt.Fprintf(os.Stderr, "k8s.controller: finalize error on %s: %v\n", item.key, err)
					if c.autoStatus {
						c.updateReadyCondition(obj, false, "FinalizeError", err.Error())
					}
					c.emitEvent(obj, corev1.EventTypeWarning, "FinalizeError", err.Error())
					return err
				}
				// Teardown succeeded cleanly. Strip finalizer to allow deletion.
				if err := c.removeFinalizer(obj); err != nil {
					return fmt.Errorf("strip finalizer %q on %s: %w", c.finalizerName, item.key, err)
				}
				c.emitEvent(obj, corev1.EventTypeNormal, "Finalized", "Teardown completed")
				return nil
			}
			return nil
		}

		// Resource is active: ensure finalizer is injected
		if !hasFinalizer(obj, c.finalizerName) {
			if err := c.addFinalizer(obj); err != nil {
				return fmt.Errorf("add finalizer %q on %s: %w", c.finalizerName, item.key, err)
			}
			attrDict = unstructuredToAttrDict(obj.DeepCopy())
		}
	}

	var ret starlark.Value
	var err error

	switch item.eventType {
	case string(watch.Added):
		if c.onCreateFn != nil {
			ret, err = libkite.CallSafe(childThread, c.onCreateFn, starlark.Tuple{attrDict}, nil)
		} else if c.reconcileFn != nil && !isDeleting {
			ret, err = c.callReconcile(childThread, attrDict)
		}

	case string(watch.Modified):
		if c.onUpdateFn != nil {
			oldDict := attrDict // fallback if no previous version
			if item.old != nil {
				oldDict = unstructuredToAttrDict(item.old.DeepCopy())
			}
			newDict := attrDict
			ret, err = libkite.CallSafe(childThread, c.onUpdateFn, starlark.Tuple{oldDict, newDict}, nil)
		} else if c.reconcileFn != nil && !isDeleting {
			ret, err = c.callReconcile(childThread, attrDict)
		}

	case string(watch.Deleted):
		// Remove from cache after reading
		c.cacheMu.Lock()
		delete(c.cache, item.key)
		c.cacheMu.Unlock()

		if c.onDeleteFn != nil {
			ret, err = libkite.CallSafe(childThread, c.onDeleteFn, starlark.Tuple{attrDict}, nil)
		}
	}

	if err != nil {
		if !isDeleting {
			if c.autoStatus {
				c.updateReadyCondition(obj, false, "ReconcileError", err.Error())
			}
			c.emitEvent(obj, corev1.EventTypeWarning, "ReconcileError", err.Error())
		}
		return err
	}

	// Handle functional return values for non-deleted objects
	if ret != nil && item.eventType != string(watch.Deleted) && !isDeleting {
		if list, ok := ret.(*starlark.List); ok {
			if err := c.reconcileDesiredChildren(obj, list); err != nil {
				if c.autoStatus {
					c.updateReadyCondition(obj, false, "ReconcileError", err.Error())
				}
				c.emitEvent(obj, corev1.EventTypeWarning, "ReconcileError", err.Error())
				return err
			}
		} else if durStr, ok := starlark.AsString(ret); ok {
			if dur, parseErr := time.ParseDuration(durStr); parseErr == nil && dur > 0 {
				c.queue.AddAfter(item, dur)
			}
		}
	}

	// Smart Ready condition and event ownership for active objects
	if c.autoStatus && !isDeleting && item.eventType != string(watch.Deleted) &&
		(c.reconcileFn != nil || c.onCreateFn != nil || c.onUpdateFn != nil) {
		if !proxy.statusWritten.Load() && !hasCurrentReadyCondition(obj) {
			c.updateReadyCondition(obj, true, "Reconciled", "Resource synchronized successfully")
			c.emitEvent(obj, corev1.EventTypeNormal, "Reconciled", "Resource synchronized successfully")
		}
	}

	// Controller-level periodic polling
	if c.poll > 0 && item.eventType != string(watch.Deleted) && !isDeleting {
		if _, isDur := starlark.AsString(ret); !isDur {
			c.queue.AddAfter(item, c.poll)
		}
	}

	return nil
}

func hasCurrentReadyCondition(obj *unstructured.Unstructured) bool {
	rawConds, found, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	if !found {
		return false
	}
	gen := obj.GetGeneration()
	for _, raw := range rawConds {
		cm, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if cm["type"] != "Ready" || cm["status"] != "True" || cm["reason"] != "Reconciled" {
			continue
		}
		if gen == 0 {
			return true
		}
		switch og := cm["observedGeneration"].(type) {
		case int64:
			return og == gen
		case int:
			return int64(og) == gen
		case float64:
			return int64(og) == gen
		default:
			return false
		}
	}
	return false
}

func (c *K8sController) callFinalize(thread *starlark.Thread, attrDict *AttrDict) error {
	_, err := libkite.CallSafe(thread, c.finalizeFn, starlark.Tuple{attrDict}, nil)
	return err
}

func hasFinalizer(obj *unstructured.Unstructured, finalizerName string) bool {
	return slices.Contains(obj.GetFinalizers(), finalizerName)
}

func (c *K8sController) addFinalizer(obj *unstructured.Unstructured) error {
	finalizers := obj.GetFinalizers()
	if slices.Contains(finalizers, c.finalizerName) {
		return nil
	}
	finalizers = append(finalizers, c.finalizerName)

	patchData, err := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"finalizers": finalizers,
		},
	})
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()

	updated, err := c.client.listResourceClient(c.gvr, c.namespaced, obj.GetNamespace()).Patch(ctx, obj.GetName(), types.MergePatchType, patchData, metav1.PatchOptions{})
	if err != nil {
		return err
	}
	if updated != nil {
		c.RecordSelfEcho(string(updated.GetUID()), updated.GetResourceVersion())
		c.cacheMu.Lock()
		c.cache[keyForObject(updated)] = updated.DeepCopy()
		c.cacheMu.Unlock()
		*obj = *updated
	}
	return nil
}

func (c *K8sController) removeFinalizer(obj *unstructured.Unstructured) error {
	finalizers := obj.GetFinalizers()
	var newFinalizers []string
	found := false
	for _, f := range finalizers {
		if f == c.finalizerName {
			found = true
			continue
		}
		newFinalizers = append(newFinalizers, f)
	}
	if !found {
		return nil
	}

	patchData, err := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"finalizers": newFinalizers,
		},
	})
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()

	updated, err := c.client.listResourceClient(c.gvr, c.namespaced, obj.GetNamespace()).Patch(ctx, obj.GetName(), types.MergePatchType, patchData, metav1.PatchOptions{})
	if err != nil {
		return err
	}
	if updated != nil {
		c.RecordSelfEcho(string(updated.GetUID()), updated.GetResourceVersion())
		c.cacheMu.Lock()
		c.cache[keyForObject(updated)] = updated.DeepCopy()
		c.cacheMu.Unlock()
		*obj = *updated
	}
	return nil
}

func (c *K8sController) updateReadyCondition(obj *unstructured.Unstructured, ready bool, reason, message string) {
	status := "False"
	if ready {
		status = "True"
	}

	rawConds, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	lastTransition := time.Now().UTC().Format(time.RFC3339)

	// Preserve lastTransitionTime if status unchanged
	for _, raw := range rawConds {
		if cm, ok := raw.(map[string]any); ok {
			if cm["type"] == "Ready" && cm["status"] == status {
				if prevTime, ok := cm["lastTransitionTime"].(string); ok && prevTime != "" {
					lastTransition = prevTime
				}
				break
			}
		}
	}

	condMap := map[string]any{
		"type":               "Ready",
		"status":             status,
		"observedGeneration": obj.GetGeneration(),
		"lastTransitionTime": lastTransition,
		"reason":             reason,
		"message":            message,
	}

	found := false
	for i, raw := range rawConds {
		if cm, ok := raw.(map[string]any); ok {
			if cm["type"] == "Ready" {
				rawConds[i] = condMap
				found = true
				break
			}
		}
	}
	if !found {
		rawConds = append(rawConds, condMap)
	}

	_ = unstructured.SetNestedSlice(obj.Object, rawConds, "status", "conditions")

	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()

	updated, err := c.client.listResourceClient(c.gvr, c.namespaced, obj.GetNamespace()).UpdateStatus(ctx, obj, metav1.UpdateOptions{})
	if err != nil {
		return
	}
	if updated != nil {
		c.RecordSelfEcho(string(updated.GetUID()), updated.GetResourceVersion())
		c.cacheMu.Lock()
		c.cache[keyForObject(updated)] = updated.DeepCopy()
		c.cacheMu.Unlock()
	}
}

func (c *K8sController) callReconcile(thread *starlark.Thread, attrDict *AttrDict) (starlark.Value, error) {
	return libkite.CallSafe(thread, c.reconcileFn, starlark.Tuple{attrDict}, nil)
}

func (c *K8sController) reconcileDesiredChildren(parentObj *unstructured.Unstructured, childrenList *starlark.List) error {
	objs, err := parseManifest(childrenList)
	if err != nil {
		return fmt.Errorf("reconcile child resources: %w", err)
	}

	parentUID := parentObj.GetUID()
	parentNs := parentObj.GetNamespace()
	if parentNs == "" && c.namespaced {
		parentNs = c.namespace
	}

	desiredKeys := make(map[string]bool)

	for _, child := range objs {
		childKind := child.GetKind()
		childGVR, namespaced, err := c.client.resolver.ResolveGVK(child.GroupVersionKind())
		if err != nil {
			return fmt.Errorf("resolve child kind %q: %w", childKind, err)
		}

		childNs := child.GetNamespace()
		if childNs == "" && namespaced {
			childNs = parentNs
			child.SetNamespace(childNs)
		}

		// Inject ownerReference pointing to parent
		trueVal := true
		ownerRef := metav1.OwnerReference{
			APIVersion:         parentObj.GetAPIVersion(),
			Kind:               parentObj.GetKind(),
			Name:               parentObj.GetName(),
			UID:                parentUID,
			Controller:         &trueVal,
			BlockOwnerDeletion: &trueVal,
		}
		addOrUpdateOwnerRef(child, ownerRef)

		// AutoWatch this child GVR with its resolved cluster/namespace scope
		c.autoWatchWithScope(childGVR, namespaced)

		// Server-Side Apply
		data, err := json.Marshal(child.Object)
		if err != nil {
			return fmt.Errorf("marshal child %s/%s: %w", childKind, child.GetName(), err)
		}

		opts := metav1.PatchOptions{
			FieldManager: "starkite",
			Force:        &trueVal,
		}

		applied, err := c.client.resourceClient(childGVR, namespaced, childNs).Patch(c.ctx, child.GetName(), types.ApplyPatchType, data, opts)
		if err != nil {
			return fmt.Errorf("apply child %s/%s: %w", childKind, child.GetName(), err)
		}
		if applied != nil {
			c.recordChildIfSynced(childGVR, applied)
		} else {
			c.recordChildIfSynced(childGVR, child)
		}

		key := childIndexKey(childGVR, childNs, child.GetName())
		desiredKeys[key] = true
	}

	// Auto-prune orphaned children
	c.pruneOrphanedChildren(string(parentUID), parentNs, desiredKeys)

	return nil
}

func addOrUpdateOwnerRef(child *unstructured.Unstructured, newRef metav1.OwnerReference) {
	refs := child.GetOwnerReferences()
	found := false
	for i, ref := range refs {
		if ref.UID == newRef.UID {
			refs[i] = newRef
			found = true
			break
		}
	}
	if !found {
		refs = append(refs, newRef)
	}
	child.SetOwnerReferences(refs)
}

func (c *K8sController) pruneOrphanedChildren(parentUID, parentNs string, desiredKeys map[string]bool) {
	c.autoWatchMu.Lock()
	gvrs := make([]schema.GroupVersionResource, 0, len(c.watchedGVRs))
	for gvr := range c.watchedGVRs {
		gvrs = append(gvrs, gvr)
	}
	c.autoWatchMu.Unlock()

	prop := metav1.DeletePropagationBackground
	delOpts := metav1.DeleteOptions{PropagationPolicy: &prop}

	for _, gvr := range gvrs {
		childNamespaced := c.resolveChildNamespaced(gvr)

		type orphanTarget struct {
			key       string
			namespace string
			name      string
		}
		var orphans []orphanTarget
		synced := false

		c.childMu.RLock()
		if c.childSynced != nil && c.childSynced[gvr] {
			synced = true
			for key, entry := range c.childIndex[gvr] {
				if _, isOwned := entry.ownerUIDs[parentUID]; isOwned && !desiredKeys[key] {
					orphans = append(orphans, orphanTarget{
						key:       key,
						namespace: entry.namespace,
						name:      entry.name,
					})
				}
			}
		}
		c.childMu.RUnlock()

		if !synced {
			list, err := c.client.listResourceClient(gvr, childNamespaced, parentNs).List(c.ctx, metav1.ListOptions{})
			if err != nil {
				continue
			}
			for i := range list.Items {
				item := &list.Items[i]
				isOwned := false
				for _, ref := range item.GetOwnerReferences() {
					if string(ref.UID) == parentUID {
						isOwned = true
						break
					}
				}
				if !isOwned {
					continue
				}

				key := childIndexKey(gvr, item.GetNamespace(), item.GetName())
				if !desiredKeys[key] {
					orphans = append(orphans, orphanTarget{
						key:       key,
						namespace: item.GetNamespace(),
						name:      item.GetName(),
					})
				}
			}
		}

		for _, orphan := range orphans {
			if err := c.client.resourceClient(gvr, orphan.namespace != "", orphan.namespace).Delete(c.ctx, orphan.name, delOpts); err == nil && synced {
				c.childMu.Lock()
				if entries := c.childIndex[gvr]; entries != nil {
					delete(entries, orphan.key)
				}
				c.childMu.Unlock()
			}
		}
	}
}
