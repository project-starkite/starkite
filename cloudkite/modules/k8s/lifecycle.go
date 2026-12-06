package k8s

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/project-starkite/starkite/libkite"
	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

var (
	_ starlark.Value    = (*K8sFinalizer)(nil)
	_ starlark.HasAttrs = (*K8sFinalizer)(nil)
	_ starlark.Value    = (*K8sCondition)(nil)
	_ starlark.HasAttrs = (*K8sCondition)(nil)
)

var (
	finalizerMethods = []string{"has", "add", "remove"}
	conditionMethods = []string{"get", "set"}
)

// K8sFinalizer exposes finalizer inspection and mutation helpers as a symmetric
// sub-namespace on both k8s.finalizer and client.finalizer.
type K8sFinalizer struct {
	client *K8sClient
	mod    *Module
}

func (f *K8sFinalizer) String() string        { return "<k8s.finalizer>" }
func (f *K8sFinalizer) Type() string          { return "k8s.finalizer" }
func (f *K8sFinalizer) Freeze()               {}
func (f *K8sFinalizer) Truth() starlark.Bool  { return starlark.True }
func (f *K8sFinalizer) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: k8s.finalizer") }

func (f *K8sFinalizer) resolveClient(thread *starlark.Thread) (*K8sClient, error) {
	if f.client != nil {
		return f.client, nil
	}
	if f.mod != nil {
		return f.mod.ensureDefaultClient(thread)
	}
	return nil, fmt.Errorf("k8s.finalizer: no client bound")
}

func (f *K8sFinalizer) resolveMethod(name string) *starlark.Builtin {
	switch name {
	case "has":
		return starlark.NewBuiltin("k8s.finalizer.has", f.has)
	case "add":
		return starlark.NewBuiltin("k8s.finalizer.add", f.add)
	case "remove":
		return starlark.NewBuiltin("k8s.finalizer.remove", f.remove)
	default:
		return nil
	}
}

func (f *K8sFinalizer) Attr(name string) (starlark.Value, error) {
	if val, handled, err := libkite.TryAttr("k8s.finalizer", name, f.resolveMethod); handled {
		return val, err
	}
	if b := f.resolveMethod(name); b != nil {
		return b, nil
	}
	return nil, nil
}

func (f *K8sFinalizer) AttrNames() []string {
	return libkite.AttrNamesWithTry(nil, finalizerMethods)
}

func (f *K8sFinalizer) add(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	client, err := f.resolveClient(thread)
	if err != nil {
		return nil, err
	}
	return client.finalizerAdd(thread, fn, args, kwargs)
}

func (f *K8sFinalizer) remove(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	client, err := f.resolveClient(thread)
	if err != nil {
		return nil, err
	}
	return client.finalizerRemove(thread, fn, args, kwargs)
}

// K8sCondition exposes status condition helpers as a symmetric sub-namespace
// on both k8s.condition and client.condition.
type K8sCondition struct {
	client *K8sClient
	mod    *Module
}

func (c *K8sCondition) String() string        { return "<k8s.condition>" }
func (c *K8sCondition) Type() string          { return "k8s.condition" }
func (c *K8sCondition) Freeze()               {}
func (c *K8sCondition) Truth() starlark.Bool  { return starlark.True }
func (c *K8sCondition) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: k8s.condition") }

func (c *K8sCondition) resolveClient(thread *starlark.Thread) (*K8sClient, error) {
	if c.client != nil {
		return c.client, nil
	}
	if c.mod != nil {
		return c.mod.ensureDefaultClient(thread)
	}
	return nil, fmt.Errorf("k8s.condition: no client bound")
}

func (c *K8sCondition) resolveMethod(name string) *starlark.Builtin {
	switch name {
	case "get":
		return starlark.NewBuiltin("k8s.condition.get", c.get)
	case "set":
		return starlark.NewBuiltin("k8s.condition.set", c.set)
	default:
		return nil
	}
}

func (c *K8sCondition) Attr(name string) (starlark.Value, error) {
	if val, handled, err := libkite.TryAttr("k8s.condition", name, c.resolveMethod); handled {
		return val, err
	}
	if b := c.resolveMethod(name); b != nil {
		return b, nil
	}
	return nil, nil
}

func (c *K8sCondition) AttrNames() []string {
	return libkite.AttrNamesWithTry(nil, conditionMethods)
}

func (c *K8sCondition) set(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	client, err := c.resolveClient(thread)
	if err != nil {
		return nil, err
	}
	return client.conditionSet(thread, fn, args, kwargs)
}

// extractObjectMeta extracts GroupVersionKind, name, namespace, and generation from a Starlark object.
func extractObjectMeta(val starlark.Value) (gvk schema.GroupVersionKind, name, namespace string, gen int64, err error) {
	u, err := toUnstructuredObj(val)
	if err != nil {
		return schema.GroupVersionKind{}, "", "", 0, err
	}
	return u.GroupVersionKind(), u.GetName(), u.GetNamespace(), u.GetGeneration(), nil
}

// isDeleting checks whether metadata.deletionTimestamp is set on the object.
// Signature: k8s.is_deleting(obj) -> bool
func (m *Module) isDeleting(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var objVal starlark.Value
	_ = filterKwargValue(kwargs, "obj", &objVal)
	if objVal == nil && len(args) > 0 {
		objVal = args[0]
	}
	if objVal == nil {
		return nil, fmt.Errorf("k8s.is_deleting: missing required argument: obj")
	}

	var dt any
	if m, ok, err := libkite.ValueToMap(objVal); err != nil {
		return nil, fmt.Errorf("k8s.is_deleting: %w", err)
	} else if ok {
		if meta, ok := m["metadata"].(map[string]any); ok {
			dt = meta["deletionTimestamp"]
		}
	} else {
		return starlark.False, nil
	}

	if dt == nil || dt == starlark.None {
		return starlark.False, nil
	}
	if s, ok := dt.(string); ok && s != "" {
		return starlark.True, nil
	}
	if s, ok := dt.(starlark.String); ok && string(s) != "" {
		return starlark.True, nil
	}
	return starlark.False, nil
}

// has checks whether a finalizer is present in metadata.finalizers.
// Signature: k8s.finalizer.has(obj, name) -> bool
func (f *K8sFinalizer) has(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var objVal starlark.Value
	filtered := filterKwargValue(kwargs, "obj", &objVal)
	remaining := args
	if objVal == nil && len(remaining) > 0 {
		objVal = remaining[0]
		remaining = remaining[1:]
	}

	var p struct {
		Name string `name:"name" position:"0" required:"true"`
	}
	if err := startype.Args(remaining, filtered).Go(&p); err != nil {
		return nil, fmt.Errorf("k8s.finalizer.has: %w", err)
	}
	if objVal == nil {
		return nil, fmt.Errorf("k8s.finalizer.has: missing required argument: obj")
	}

	finalizers := extractFinalizers(objVal)
	if slices.Contains(finalizers, p.Name) {
		return starlark.True, nil
	}
	return starlark.False, nil
}

// finalizerAdd adds a finalizer to the object in Kubernetes.
// Signature: k8s.finalizer.add(obj, name, namespace="")
func (c *K8sClient) finalizerAdd(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var objVal starlark.Value
	filtered := filterKwargValue(kwargs, "obj", &objVal)
	remaining := args
	if objVal == nil && len(remaining) > 0 {
		objVal = remaining[0]
		remaining = remaining[1:]
	}

	var p struct {
		Name      string `name:"name" position:"0" required:"true"`
		Namespace string `name:"namespace"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(remaining, filtered).Go(&p); err != nil {
		return nil, fmt.Errorf("k8s.finalizer.add: %w", err)
	}
	if objVal == nil {
		return nil, fmt.Errorf("k8s.finalizer.add: missing required argument: obj")
	}

	gvk, name, ns, _, err := extractObjectMeta(objVal)
	if err != nil {
		return nil, fmt.Errorf("k8s.finalizer.add: %w", err)
	}
	if p.Namespace != "" {
		ns = p.Namespace
	}
	if ns == "" {
		ns = c.namespace
	}

	finalizers := extractFinalizers(objVal)
	if slices.Contains(finalizers, p.Name) {
		return objVal, nil // already present
	}
	finalizers = append(finalizers, p.Name)

	gvr, namespaced, err := c.resolver.ResolveGVK(gvk)
	if err != nil {
		return nil, fmt.Errorf("k8s.finalizer.add: %w", err)
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.finalizer.add: %w", err)
	}
	defer cancel()

	patchData, err := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"finalizers": finalizers,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("k8s.finalizer.add: %w", err)
	}

	patchOpts := metav1.PatchOptions{}
	if c.isDryRun(false) {
		patchOpts.DryRun = []string{metav1.DryRunAll}
	}

	var updated *unstructured.Unstructured
	if namespaced {
		updated, err = c.dynClient.Resource(gvr).Namespace(ns).Patch(ctx, name, types.MergePatchType, patchData, patchOpts)
	} else {
		updated, err = c.dynClient.Resource(gvr).Patch(ctx, name, types.MergePatchType, patchData, patchOpts)
	}
	if err != nil {
		return nil, fmt.Errorf("k8s.finalizer.add: %w", err)
	}

	if act, ok := thread.Local(ActiveControllerKey).(ActiveController); ok && act != nil {
		act.RecordSelfEcho(string(updated.GetUID()), updated.GetResourceVersion())
	}

	return unstructuredToDict(updated)
}

// finalizerRemove removes a finalizer from the object in Kubernetes.
// Signature: k8s.finalizer.remove(obj, name, namespace="")
func (c *K8sClient) finalizerRemove(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var objVal starlark.Value
	filtered := filterKwargValue(kwargs, "obj", &objVal)
	remaining := args
	if objVal == nil && len(remaining) > 0 {
		objVal = remaining[0]
		remaining = remaining[1:]
	}

	var p struct {
		Name      string `name:"name" position:"0" required:"true"`
		Namespace string `name:"namespace"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(remaining, filtered).Go(&p); err != nil {
		return nil, fmt.Errorf("k8s.finalizer.remove: %w", err)
	}
	if objVal == nil {
		return nil, fmt.Errorf("k8s.finalizer.remove: missing required argument: obj")
	}

	gvk, name, ns, _, err := extractObjectMeta(objVal)
	if err != nil {
		return nil, fmt.Errorf("k8s.finalizer.remove: %w", err)
	}
	if p.Namespace != "" {
		ns = p.Namespace
	}
	if ns == "" {
		ns = c.namespace
	}

	finalizers := extractFinalizers(objVal)
	var newFinalizers []string
	found := false
	for _, f := range finalizers {
		if f == p.Name {
			found = true
			continue
		}
		newFinalizers = append(newFinalizers, f)
	}
	if !found {
		return objVal, nil
	}

	gvr, namespaced, err := c.resolver.ResolveGVK(gvk)
	if err != nil {
		return nil, fmt.Errorf("k8s.finalizer.remove: %w", err)
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.finalizer.remove: %w", err)
	}
	defer cancel()

	patchData, err := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"finalizers": newFinalizers,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("k8s.finalizer.remove: %w", err)
	}

	patchOpts := metav1.PatchOptions{}
	if c.isDryRun(false) {
		patchOpts.DryRun = []string{metav1.DryRunAll}
	}

	var updated *unstructured.Unstructured
	if namespaced {
		updated, err = c.dynClient.Resource(gvr).Namespace(ns).Patch(ctx, name, types.MergePatchType, patchData, patchOpts)
	} else {
		updated, err = c.dynClient.Resource(gvr).Patch(ctx, name, types.MergePatchType, patchData, patchOpts)
	}
	if err != nil {
		return nil, fmt.Errorf("k8s.finalizer.remove: %w", err)
	}

	if act, ok := thread.Local(ActiveControllerKey).(ActiveController); ok && act != nil {
		act.RecordSelfEcho(string(updated.GetUID()), updated.GetResourceVersion())
	}

	return unstructuredToDict(updated)
}

func extractFinalizers(val starlark.Value) []string {
	var list []string
	m, ok, err := libkite.ValueToMap(val)
	if err != nil || !ok {
		return list
	}
	if meta, ok := m["metadata"].(map[string]any); ok {
		if finList, ok := meta["finalizers"].([]any); ok {
			for _, f := range finList {
				if s, ok := f.(string); ok {
					list = append(list, s)
				}
			}
		}
	}
	return list
}

// get retrieves a specific condition by type from status.conditions.
// Signature: k8s.condition.get(obj, type) -> dict | None
func (c *K8sCondition) get(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var objVal starlark.Value
	filtered := filterKwargValue(kwargs, "obj", &objVal)
	remaining := args
	if objVal == nil && len(remaining) > 0 {
		objVal = remaining[0]
		remaining = remaining[1:]
	}

	var p struct {
		Type string `name:"type" position:"0" required:"true"`
	}
	if err := startype.Args(remaining, filtered).Go(&p); err != nil {
		return nil, fmt.Errorf("k8s.condition.get: %w", err)
	}
	if objVal == nil {
		return nil, fmt.Errorf("k8s.condition.get: missing required argument: obj")
	}

	u, err := toUnstructuredObj(objVal)
	if err != nil {
		return nil, fmt.Errorf("k8s.condition.get: %w", err)
	}

	conds, found, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	if !found {
		return starlark.None, nil
	}

	for _, c := range conds {
		if cm, ok := c.(map[string]any); ok {
			if t, ok := cm["type"].(string); ok && strings.EqualFold(t, p.Type) {
				return NewAttrDict(cm), nil
			}
		}
	}
	return starlark.None, nil
}

// conditionSet updates or appends a condition in status.conditions.
// Signature: k8s.condition.set(obj, type, status="True", reason="", message="", observed_generation=True, namespace="")
func (c *K8sClient) conditionSet(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var objVal starlark.Value
	filtered := filterKwargValue(kwargs, "obj", &objVal)
	remaining := args
	if objVal == nil && len(remaining) > 0 {
		objVal = remaining[0]
		remaining = remaining[1:]
	}

	var p struct {
		Type               string `name:"type" position:"0" required:"true"`
		Status             string `name:"status" position:"1"`
		Reason             string `name:"reason"`
		Message            string `name:"message"`
		ObservedGeneration *bool  `name:"observed_generation"`
		Namespace          string `name:"namespace"`
		Timeout            string `name:"timeout"`
	}
	p.Status = "True"
	if err := startype.Args(remaining, filtered).Go(&p); err != nil {
		return nil, fmt.Errorf("k8s.condition.set: %w", err)
	}
	if objVal == nil {
		return nil, fmt.Errorf("k8s.condition.set: missing required argument: obj")
	}

	observedGen := true
	if p.ObservedGeneration != nil {
		observedGen = *p.ObservedGeneration
	}

	gvk, name, ns, gen, err := extractObjectMeta(objVal)
	if err != nil {
		return nil, fmt.Errorf("k8s.condition.set: %w", err)
	}
	if p.Namespace != "" {
		ns = p.Namespace
	}
	if ns == "" {
		ns = c.namespace
	}

	gvr, namespaced, err := c.resolver.ResolveGVK(gvk)
	if err != nil {
		return nil, fmt.Errorf("k8s.condition.set: %w", err)
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.condition.set: %w", err)
	}
	defer cancel()

	var current *unstructured.Unstructured
	if namespaced {
		current, err = c.dynClient.Resource(gvr).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
	} else {
		current, err = c.dynClient.Resource(gvr).Get(ctx, name, metav1.GetOptions{})
	}
	if err != nil {
		return nil, fmt.Errorf("k8s.condition.set: get %s %q: %w", gvk.Kind, name, err)
	}

	rawConds, _, _ := unstructured.NestedSlice(current.Object, "status", "conditions")
	lastTransition := time.Now().UTC().Format(time.RFC3339)

	// Preserve lastTransitionTime if status unchanged
	for _, raw := range rawConds {
		if cm, ok := raw.(map[string]any); ok {
			if t, ok := cm["type"].(string); ok && strings.EqualFold(t, p.Type) {
				if s, ok := cm["status"].(string); ok && s == p.Status {
					if prevTime, ok := cm["lastTransitionTime"].(string); ok && prevTime != "" {
						lastTransition = prevTime
					}
				}
				break
			}
		}
	}

	newCond := map[string]any{
		"type":               p.Type,
		"status":             p.Status,
		"lastTransitionTime": lastTransition,
		"reason":             p.Reason,
		"message":            p.Message,
	}
	if observedGen {
		newCond["observedGeneration"] = gen
	}

	found := false
	for i, raw := range rawConds {
		if cm, ok := raw.(map[string]any); ok {
			if t, ok := cm["type"].(string); ok && strings.EqualFold(t, p.Type) {
				rawConds[i] = newCond
				found = true
				break
			}
		}
	}
	if !found {
		rawConds = append(rawConds, newCond)
	}

	_ = unstructured.SetNestedSlice(current.Object, rawConds, "status", "conditions")

	updateOpts := metav1.UpdateOptions{}
	if c.isDryRun(false) {
		updateOpts.DryRun = []string{metav1.DryRunAll}
	}

	var updated *unstructured.Unstructured
	if namespaced {
		updated, err = c.dynClient.Resource(gvr).Namespace(ns).UpdateStatus(ctx, current, updateOpts)
	} else {
		updated, err = c.dynClient.Resource(gvr).UpdateStatus(ctx, current, updateOpts)
	}
	if err != nil {
		return nil, fmt.Errorf("k8s.condition.set: update %s %q: %w", gvk.Kind, name, err)
	}

	if act, ok := thread.Local(ActiveControllerKey).(ActiveController); ok && act != nil {
		uid := string(updated.GetUID())
		act.RecordSelfEcho(uid, updated.GetResourceVersion())
		act.MarkStatusWritten(uid)
	}

	return unstructuredToDict(updated)
}

func toUnstructuredObj(val starlark.Value) (*unstructured.Unstructured, error) {
	if ko, ok := val.(KubeObject); ok {
		return dictToUnstructured(ko.ToDict())
	}
	return dictToUnstructured(val)
}

var eventSeq atomic.Uint64

func newEventName(objName string, t metav1.Time) string {
	return fmt.Sprintf("%s.%x.%x", objName, t.UnixNano(), eventSeq.Add(1))
}

// event emits a Kubernetes Event for the given object.
// Signature: k8s.event(obj, reason, message, type="Normal", namespace="")
func (c *K8sClient) event(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var objVal starlark.Value
	filtered := filterKwargValue(kwargs, "obj", &objVal)
	remaining := args
	if objVal == nil && len(remaining) > 0 {
		objVal = remaining[0]
		remaining = remaining[1:]
	}

	var p struct {
		Reason    string `name:"reason" position:"0" required:"true"`
		Message   string `name:"message" position:"1" required:"true"`
		Type      string `name:"type"`
		Namespace string `name:"namespace"`
	}
	p.Type = "Normal"
	if err := startype.Args(remaining, filtered).Go(&p); err != nil {
		return nil, fmt.Errorf("k8s.event: %w", err)
	}
	if objVal == nil {
		return nil, fmt.Errorf("k8s.event: missing required argument: obj")
	}

	u, err := toUnstructuredObj(objVal)
	if err != nil {
		return nil, fmt.Errorf("k8s.event: %w", err)
	}

	cs, err := c.getClientset()
	if err != nil {
		return nil, fmt.Errorf("k8s.event: %w", err)
	}

	ns := u.GetNamespace()
	if p.Namespace != "" {
		ns = p.Namespace
	}
	if ns == "" {
		ns = c.namespace
	}
	if ns == "" {
		ns = "default"
	}

	t := metav1.Now()
	ev := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:      newEventName(u.GetName(), t),
			Namespace: ns,
		},
		InvolvedObject: corev1.ObjectReference{
			APIVersion: u.GetAPIVersion(),
			Kind:       u.GetKind(),
			Name:       u.GetName(),
			Namespace:  u.GetNamespace(),
			UID:        u.GetUID(),
		},
		Reason:         p.Reason,
		Message:        p.Message,
		Type:           p.Type,
		FirstTimestamp: t,
		LastTimestamp:  t,
		Count:          1,
		Source: corev1.EventSource{
			Component: "starkite",
		},
	}

	ctx, cancel, err := c.contextWithTimeout(thread, "")
	if err != nil {
		return nil, fmt.Errorf("k8s.event: %w", err)
	}
	defer cancel()
	createOpts := metav1.CreateOptions{}
	if c.isDryRun(false) {
		createOpts.DryRun = []string{metav1.DryRunAll}
	}
	created, err := cs.CoreV1().Events(ns).Create(ctx, ev, createOpts)
	if err != nil {
		return nil, fmt.Errorf("k8s.event: create event: %w", err)
	}

	return unstructuredToDict(&unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Event",
		"metadata": map[string]any{
			"name":      created.Name,
			"namespace": created.Namespace,
		},
	}})
}
