package k8s

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
)

// watch watches Kubernetes resources for changes.
// Signature: k8s.watch(kind, namespace="", all_namespaces=False, labels="", handler=None, timeout="")
// With handler: calls handler(event_type, resource_dict) for each event, stops on False return.
// Without handler: collects events into a list, returns on timeout.
func (c *K8sClient) watch(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	// handler is starlark.Callable — extract from kwargs before startype
	var handler starlark.Callable
	filteredKwargs := filterKwargCallable(kwargs, "handler", &handler)

	var p struct {
		Kind          string `name:"kind" position:"0" required:"true"`
		Namespace     string `name:"namespace"`
		AllNamespaces bool   `name:"all_namespaces"`
		Labels        string `name:"labels"`
		Timeout       string `name:"timeout"`
	}
	if err := startype.Args(args, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}

	ns, err := c.resolveListNamespace("k8s.watch", p.Namespace, p.AllNamespaces)
	if err != nil {
		return nil, err
	}

	gvr, namespaced, err := c.resolver.Resolve(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.watch: %w", err)
	}

	opts := metav1.ListOptions{}
	if p.Labels != "" {
		opts.LabelSelector = p.Labels
	}

	// Set up context with timeout
	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.watch: %w", err)
	}
	defer cancel()

	watcher, err := c.listResourceClient(gvr, namespaced, ns).Watch(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("k8s.watch: %w", err)
	}
	defer watcher.Stop()

	if handler != nil {
		return c.watchWithHandler(thread, watcher, handler, ctx)
	}
	return c.watchCollect(watcher, ctx)
}

func (c *K8sClient) watchWithHandler(thread *starlark.Thread, watcher watch.Interface, handler starlark.Callable, ctx context.Context) (starlark.Value, error) {
	count := 0
	for {
		select {
		case <-ctx.Done():
			return starlark.MakeInt(count), nil
		case event, ok := <-watcher.ResultChan():
			if !ok {
				return starlark.MakeInt(count), nil
			}

			obj, ok := event.Object.(*unstructuredObj)
			if !ok {
				continue
			}

			dict, err := unstructuredToDict(obj)
			if err != nil {
				continue
			}

			result, err := starlark.Call(thread, handler, starlark.Tuple{
				starlark.String(string(event.Type)),
				dict,
			}, nil)
			if err != nil {
				return nil, fmt.Errorf("k8s.watch: handler: %w", err)
			}

			count++

			// Stop if handler returns False
			if b, ok := result.(starlark.Bool); ok && !bool(b) {
				return starlark.MakeInt(count), nil
			}
		}
	}
}

func (c *K8sClient) watchCollect(watcher watch.Interface, ctx context.Context) (starlark.Value, error) {
	var events []starlark.Value
	for {
		select {
		case <-ctx.Done():
			return starlark.NewList(events), nil
		case event, ok := <-watcher.ResultChan():
			if !ok {
				return starlark.NewList(events), nil
			}

			obj, ok := event.Object.(*unstructuredObj)
			if !ok {
				continue
			}

			dict, err := unstructuredToDict(obj)
			if err != nil {
				continue
			}

			eventStruct := newK8sStruct(starlark.StringDict{
				"type":   starlark.String(string(event.Type)),
				"object": dict,
			})
			events = append(events, eventStruct)
		}
	}
}

// waitFor waits for one or more Kubernetes resources to reach a specified condition or custom predicate.
// Signature: k8s.wait_for(kind, name="", condition="ready", status="True", namespace="", labels="", predicate=None, timeout="3m")
// Returns: struct(ready=bool, resource=AttrDict|None, resources=list[AttrDict], message=string)
func (c *K8sClient) waitFor(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	var predVal starlark.Value
	filteredKwargs := filterKwargValue(kwargs, "predicate", &predVal)
	var predicate starlark.Callable
	if predVal != nil && predVal != starlark.None {
		cFn, ok := predVal.(starlark.Callable)
		if !ok {
			return nil, fmt.Errorf("k8s.wait_for: predicate must be callable, got %s", predVal.Type())
		}
		predicate = cFn
	}

	var p struct {
		Kind      string `name:"kind" position:"0" required:"true"`
		Name      string `name:"name" position:"1"`
		Condition string `name:"condition"`
		Status    string `name:"status"`
		Namespace string `name:"namespace"`
		Labels    string `name:"labels"`
		Timeout   string `name:"timeout"`
	}
	p.Condition = "ready"
	p.Status = "True"
	p.Timeout = "3m"
	if err := startype.Args(args, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}
	if p.Condition == "" {
		p.Condition = "ready"
	}
	if p.Status == "" {
		p.Status = "True"
	}
	if p.Timeout == "" {
		p.Timeout = "3m"
	}
	if p.Name == "" && p.Labels == "" {
		return nil, fmt.Errorf("k8s.wait_for: either name or labels must be specified")
	}
	if p.Name != "" && p.Labels != "" {
		return nil, fmt.Errorf("k8s.wait_for: cannot specify both name %q and labels %q", p.Name, p.Labels)
	}

	gvr, namespaced, err := c.resolver.Resolve(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.wait_for: %w", err)
	}

	ns := c.effectiveNamespace(p.Namespace)

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.wait_for: %w", err)
	}
	defer cancel()

	resClient := c.resourceClient(gvr, namespaced, ns)

	// Selector-set mode
	if p.Labels != "" {
		listOpts := metav1.ListOptions{LabelSelector: p.Labels}
		initList, listErr := resClient.List(ctx, listOpts)
		if listErr != nil {
			return nil, fmt.Errorf("k8s.wait_for: list: %w", listErr)
		}

		items := make(map[string]*unstructuredObj, len(initList.Items))
		for i := range initList.Items {
			it := initList.Items[i].DeepCopy()
			items[waitObjectKey(it)] = it
		}

		met, ordered, msg, evalErr := evalWaitSet(thread, items, p.Condition, p.Status, predicate)
		if evalErr != nil {
			return nil, fmt.Errorf("k8s.wait_for: %w", evalErr)
		}
		if met {
			return waitResultMulti(true, ordered, msg)
		}

		watchOpts := metav1.ListOptions{
			LabelSelector:   p.Labels,
			ResourceVersion: initList.GetResourceVersion(),
		}
		watcher, wErr := resClient.Watch(ctx, watchOpts)
		if wErr != nil {
			return nil, fmt.Errorf("k8s.wait_for: watch: %w", wErr)
		}
		defer watcher.Stop()

		for {
			select {
			case <-ctx.Done():
				_, ordered, _, _ := evalWaitSet(thread, items, p.Condition, p.Status, predicate)
				return waitResultMulti(false, ordered, "timeout waiting for condition")
			case event, ok := <-watcher.ResultChan():
				if !ok {
					_, ordered, _, _ := evalWaitSet(thread, items, p.Condition, p.Status, predicate)
					return waitResultMulti(false, ordered, "watch channel closed")
				}
				obj, ok := event.Object.(*unstructuredObj)
				if !ok {
					continue
				}
				key := waitObjectKey(obj)
				if event.Type == watch.Deleted {
					delete(items, key)
					if (strings.EqualFold(p.Condition, "deleted") || strings.EqualFold(p.Condition, "delete")) && len(items) == 0 {
						return waitResultMulti(true, nil, "all matching resources deleted")
					}
				} else {
					items[key] = obj.DeepCopy()
				}
				met, ordered, msg, evalErr := evalWaitSet(thread, items, p.Condition, p.Status, predicate)
				if evalErr != nil {
					return nil, fmt.Errorf("k8s.wait_for: %w", evalErr)
				}
				if met {
					return waitResultMulti(true, ordered, msg)
				}
			}
		}
	}

	// Single-object mode
	obj, err := resClient.Get(ctx, p.Name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("k8s.wait_for: %w", err)
	}

	if met, msg, evalErr := evalWaitObject(thread, obj, p.Condition, p.Status, predicate); evalErr != nil {
		return nil, fmt.Errorf("k8s.wait_for: %w", evalErr)
	} else if met {
		return waitResult(true, obj, msg)
	}

	opts := metav1.ListOptions{
		FieldSelector:   fmt.Sprintf("metadata.name=%s", p.Name),
		ResourceVersion: obj.GetResourceVersion(),
	}

	watcher, err := resClient.Watch(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("k8s.wait_for: watch: %w", err)
	}
	defer watcher.Stop()

	for {
		select {
		case <-ctx.Done():
			return waitResult(false, obj, "timeout waiting for condition")

		case event, ok := <-watcher.ResultChan():
			if !ok {
				return waitResult(false, obj, "watch channel closed")
			}

			if event.Type == watch.Deleted {
				if strings.EqualFold(p.Condition, "deleted") || strings.EqualFold(p.Condition, "delete") {
					return waitResult(true, obj, "resource deleted")
				}
				return waitResult(false, obj, "resource was deleted")
			}

			updated, ok := event.Object.(*unstructuredObj)
			if !ok {
				continue
			}
			obj = updated

			if met, msg, evalErr := evalWaitObject(thread, obj, p.Condition, p.Status, predicate); evalErr != nil {
				return nil, fmt.Errorf("k8s.wait_for: %w", evalErr)
			} else if met {
				return waitResult(true, obj, msg)
			}
		}
	}
}

func waitObjectKey(obj *unstructuredObj) string {
	return obj.GetNamespace() + "/" + obj.GetName()
}

func evalWaitObject(thread *starlark.Thread, obj *unstructuredObj, condition, expectedStatus string, predicate starlark.Callable) (bool, string, error) {
	if predicate != nil {
		attrObj, err := unstructuredToDict(obj)
		if err != nil {
			return false, "", err
		}
		res, callErr := starlark.Call(thread, predicate, starlark.Tuple{attrObj}, nil)
		if callErr != nil {
			return false, "", fmt.Errorf("predicate: %w", callErr)
		}
		if res.Truth() {
			return true, "predicate satisfied", nil
		}
		return false, "predicate not satisfied", nil
	}
	met, msg := checkCondition(obj, condition, expectedStatus)
	return met, msg, nil
}

func evalWaitSet(thread *starlark.Thread, items map[string]*unstructuredObj, condition, expectedStatus string, predicate starlark.Callable) (bool, []*unstructuredObj, string, error) {
	keys := make([]string, 0, len(items))
	for k := range items {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	ordered := make([]*unstructuredObj, 0, len(keys))
	for _, k := range keys {
		ordered = append(ordered, items[k])
	}
	if len(ordered) == 0 {
		return false, ordered, "no matching resources found", nil
	}

	lastMsg := ""
	for _, obj := range ordered {
		met, msg, err := evalWaitObject(thread, obj, condition, expectedStatus, predicate)
		if err != nil {
			return false, ordered, "", err
		}
		if !met {
			return false, ordered, msg, nil
		}
		lastMsg = msg
	}
	return true, ordered, lastMsg, nil
}

// checkCondition checks whether the given condition is met on the object with expected status.
func checkCondition(obj *unstructuredObj, condition, expectedStatus string) (bool, string) {
	if expectedStatus == "" {
		expectedStatus = "True"
	}
	conditions, found, err := unstructuredNestedSlice(obj.Object, "status", "conditions")
	if err == nil && found {
		conditionType := mapConditionName(condition)
		for _, c := range conditions {
			cond, ok := c.(map[string]any)
			if !ok {
				continue
			}
			if t, _ := cond["type"].(string); strings.EqualFold(t, conditionType) {
				status, _ := cond["status"].(string)
				message, _ := cond["message"].(string)
				if strings.EqualFold(status, expectedStatus) {
					return true, message
				}
				return false, message
			}
		}
	}

	// Check phase for pods when expecting True readiness/completion
	if strings.EqualFold(expectedStatus, "True") {
		phase, pFound, _ := unstructuredNestedString(obj.Object, "status", "phase")
		if pFound {
			switch strings.ToLower(condition) {
			case "ready", "running":
				if phase == "Running" || phase == "Succeeded" {
					return true, fmt.Sprintf("phase: %s", phase)
				}
			case "complete", "completed", "succeeded":
				if phase == "Succeeded" {
					return true, fmt.Sprintf("phase: %s", phase)
				}
			}
		}
	}

	if !found {
		return false, "no conditions found"
	}
	return false, "condition not met"
}

func mapConditionName(condition string) string {
	switch strings.ToLower(condition) {
	case "ready":
		return "Ready"
	case "available":
		return "Available"
	case "complete", "completed":
		return "Complete"
	case "progressing":
		return "Progressing"
	case "initialized":
		return "Initialized"
	case "podscheduled":
		return "PodScheduled"
	default:
		return condition
	}
}

func waitResult(ready bool, obj *unstructuredObj, message string) (starlark.Value, error) {
	var all []*unstructuredObj
	if obj != nil {
		all = []*unstructuredObj{obj}
	}
	return waitResultMulti(ready, all, message)
}

func waitResultMulti(ready bool, objs []*unstructuredObj, message string) (starlark.Value, error) {
	var resVal starlark.Value = starlark.None
	resItems := make([]starlark.Value, 0, len(objs))
	for _, obj := range objs {
		if obj == nil {
			continue
		}
		if dict, _ := unstructuredToDict(obj); dict != nil {
			resItems = append(resItems, dict)
		}
	}
	if len(resItems) > 0 {
		resVal = resItems[0]
	}
	return newK8sStruct(starlark.StringDict{
		"ready":     starlark.Bool(ready),
		"resource":  resVal,
		"resources": starlark.NewList(resItems),
		"message":   starlark.String(message),
	}), nil
}

// unstructuredNestedSlice extracts a nested slice from an unstructured object.
func unstructuredNestedSlice(obj map[string]any, fields ...string) ([]any, bool, error) {
	val, found, err := nestedField(obj, fields...)
	if !found || err != nil {
		return nil, found, err
	}
	s, ok := val.([]any)
	if !ok {
		return nil, false, fmt.Errorf("expected slice, got %T", val)
	}
	return s, true, nil
}

// unstructuredNestedString extracts a nested string from an unstructured object.
func unstructuredNestedString(obj map[string]any, fields ...string) (string, bool, error) {
	val, found, err := nestedField(obj, fields...)
	if !found || err != nil {
		return "", found, err
	}
	s, ok := val.(string)
	if !ok {
		return "", false, fmt.Errorf("expected string, got %T", val)
	}
	return s, true, nil
}

func nestedField(obj map[string]any, fields ...string) (any, bool, error) {
	var val any = obj
	for _, f := range fields {
		m, ok := val.(map[string]any)
		if !ok {
			return nil, false, nil
		}
		val, ok = m[f]
		if !ok {
			return nil, false, nil
		}
	}
	return val, true, nil
}
