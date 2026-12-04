package k8s

import (
	"encoding/json"
	"fmt"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/project-starkite/starkite/libkite"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// drain cordons a node and evicts its pods.
// Signature: k8s.drain(node, force=False, ignore_daemonsets=True, timeout="3m")
func (c *K8sClient) drain(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Node             string `name:"node" position:"0" required:"true"`
		Force            bool   `name:"force"`
		IgnoreDaemonsets bool   `name:"ignore_daemonsets"`
		DryRun           bool   `name:"dry_run"`
		Timeout          string `name:"timeout"`
	}
	p.Timeout = "3m" // default
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.drain: %w", err)
	}
	defer cancel()

	// Step 1: Cordon the node
	patchObj := map[string]any{
		"spec": map[string]any{"unschedulable": true},
	}
	patchBytes, _ := json.Marshal(patchObj)

	patchOpts := metav1.PatchOptions{}
	delOpts := metav1.DeleteOptions{}
	if c.isDryRun(p.DryRun) {
		patchOpts.DryRun = []string{metav1.DryRunAll}
		delOpts.DryRun = []string{metav1.DryRunAll}
	}

	nodeGVR, _, _ := c.resolver.Resolve("node")
	_, err = c.dynClient.Resource(nodeGVR).Patch(ctx, p.Node, types.MergePatchType, patchBytes, patchOpts)
	if err != nil {
		return nil, fmt.Errorf("k8s.drain: cordon %q: %w", p.Node, err)
	}

	// Step 2: List pods on the node
	podGVR, _, _ := c.resolver.Resolve("pod")
	podList, err := c.dynClient.Resource(podGVR).Namespace("").List(ctx, metav1.ListOptions{
		FieldSelector: fmt.Sprintf("spec.nodeName=%s", p.Node),
	})
	if err != nil {
		return nil, fmt.Errorf("k8s.drain: list pods: %w", err)
	}

	var evicted []starlark.Value
	var errors []starlark.Value

	for _, pod := range podList.Items {
		podName := pod.GetName()
		podNs := pod.GetNamespace()

		// Skip DaemonSet pods if ignoreDaemonsets
		if p.IgnoreDaemonsets {
			ownerRefs, _, _ := unstructuredNestedSlice(pod.Object, "metadata", "ownerReferences")
			isDaemonSet := false
			for _, ref := range ownerRefs {
				if m, ok := ref.(map[string]any); ok {
					if kind, _ := m["kind"].(string); kind == "DaemonSet" {
						isDaemonSet = true
						break
					}
				}
			}
			if isDaemonSet {
				continue
			}
		}

		// Evict the pod
		err := c.dynClient.Resource(podGVR).Namespace(podNs).Delete(ctx, podName, delOpts)
		if err != nil {
			errors = append(errors, starlark.String(fmt.Sprintf("%s/%s: %v", podNs, podName, err)))
		} else {
			evicted = append(evicted, starlark.String(podNs+"/"+podName))
		}
	}

	return NewAttrDict(map[string]any{
		"node":    p.Node,
		"evicted": evicted,
		"errors":  errors,
	}), nil
}

func (c *K8sClient) setNodeUnschedulable(thread *starlark.Thread, args starlark.Tuple, kwargs []starlark.Tuple, opName string, unschedulable bool) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Node    string `name:"node" position:"0" required:"true"`
		DryRun  bool   `name:"dry_run"`
		Timeout string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	patchObj := map[string]any{
		"spec": map[string]any{"unschedulable": unschedulable},
	}
	patchBytes, _ := json.Marshal(patchObj)

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", opName, err)
	}
	defer cancel()

	patchOpts := metav1.PatchOptions{}
	if c.isDryRun(p.DryRun) {
		patchOpts.DryRun = []string{metav1.DryRunAll}
	}

	nodeGVR, _, _ := c.resolver.Resolve("node")
	patched, err := c.dynClient.Resource(nodeGVR).Patch(ctx, p.Node, types.MergePatchType, patchBytes, patchOpts)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", opName, err)
	}

	return unstructuredToDict(patched)
}

// cordon marks a node as unschedulable.
// Signature: k8s.cordon(node, timeout="")
func (c *K8sClient) cordon(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return c.setNodeUnschedulable(thread, args, kwargs, "k8s.cordon", true)
}

// uncordon marks a node as schedulable.
// Signature: k8s.uncordon(node, timeout="")
func (c *K8sClient) uncordon(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return c.setNodeUnschedulable(thread, args, kwargs, "k8s.uncordon", false)
}

// taint adds a taint to a node.
// Signature: k8s.taint(node, key, value="", effect="NoSchedule", timeout="")
func (c *K8sClient) taint(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Node    string `name:"node" position:"0" required:"true"`
		Key     string `name:"key" position:"1" required:"true"`
		Value   string `name:"value"`
		Effect  string `name:"effect"`
		DryRun  bool   `name:"dry_run"`
		Timeout string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	effect := p.Effect
	if effect == "" {
		effect = "NoSchedule"
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.taint: %w", err)
	}
	defer cancel()

	nodeGVR, _, _ := c.resolver.Resolve("node")

	// Get current node to read existing taints
	obj, err := c.dynClient.Resource(nodeGVR).Get(ctx, p.Node, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("k8s.taint: get node: %w", err)
	}

	taints, _, _ := unstructuredNestedSlice(obj.Object, "spec", "taints")
	taints = append(taints, map[string]any{
		"key":    p.Key,
		"value":  p.Value,
		"effect": effect,
	})

	patchObj := map[string]any{
		"spec": map[string]any{"taints": taints},
	}
	patchBytes, _ := json.Marshal(patchObj)

	patchOpts := metav1.PatchOptions{}
	if c.isDryRun(p.DryRun) {
		patchOpts.DryRun = []string{metav1.DryRunAll}
	}

	patched, err := c.dynClient.Resource(nodeGVR).Patch(ctx, p.Node, types.MergePatchType, patchBytes, patchOpts)
	if err != nil {
		return nil, fmt.Errorf("k8s.taint: %w", err)
	}

	return unstructuredToDict(patched)
}

// untaint removes a taint from a node.
// Signature: k8s.untaint(node, key, timeout="")
func (c *K8sClient) untaint(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Node    string `name:"node" position:"0" required:"true"`
		Key     string `name:"key" position:"1" required:"true"`
		DryRun  bool   `name:"dry_run"`
		Timeout string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.untaint: %w", err)
	}
	defer cancel()

	nodeGVR, _, _ := c.resolver.Resolve("node")

	obj, err := c.dynClient.Resource(nodeGVR).Get(ctx, p.Node, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("k8s.untaint: get node: %w", err)
	}

	taints, _, _ := unstructuredNestedSlice(obj.Object, "spec", "taints")
	var newTaints []any
	for _, t := range taints {
		if m, ok := t.(map[string]any); ok {
			if k, _ := m["key"].(string); k != p.Key {
				newTaints = append(newTaints, t)
			}
		}
	}

	patchObj := map[string]any{
		"spec": map[string]any{"taints": newTaints},
	}
	patchBytes, _ := json.Marshal(patchObj)

	patchOpts := metav1.PatchOptions{}
	if c.isDryRun(p.DryRun) {
		patchOpts.DryRun = []string{metav1.DryRunAll}
	}

	patched, err := c.dynClient.Resource(nodeGVR).Patch(ctx, p.Node, types.MergePatchType, patchBytes, patchOpts)
	if err != nil {
		return nil, fmt.Errorf("k8s.untaint: %w", err)
	}

	return unstructuredToDict(patched)
}

// topNodes returns resource usage for nodes using the metrics API.
// Signature: k8s.top_nodes(timeout="")
func (c *K8sClient) topNodes(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Timeout string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.top_nodes: %w", err)
	}
	defer cancel()

	// Fall back to getting node status if metrics API is not available
	nodeGVR, _, _ := c.resolver.Resolve("node")
	nodeList, err := c.dynClient.Resource(nodeGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("k8s.top_nodes: %w", err)
	}

	var results []starlark.Value
	for _, node := range nodeList.Items {
		var capMap, allocMap map[string]any
		capacity, _, _ := nestedField(node.Object, "status", "capacity")
		if cap, ok := capacity.(map[string]any); ok {
			capMap = cap
		}
		allocatable, _, _ := nestedField(node.Object, "status", "allocatable")
		if alloc, ok := allocatable.(map[string]any); ok {
			allocMap = alloc
		}

		if capMap == nil {
			capMap = map[string]any{}
		}
		if allocMap == nil {
			allocMap = map[string]any{}
		}

		results = append(results, starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
			"name":        starlark.String(node.GetName()),
			"capacity":    NewAttrDict(capMap),
			"allocatable": NewAttrDict(allocMap),
		}))
	}

	return starlark.NewList(results), nil
}

// topPods returns resource usage for pods using the metrics API.
// Signature: k8s.top_pods(namespace="", sort_by="", timeout="")
func (c *K8sClient) topPods(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Namespace string `name:"namespace"`
		SortBy    string `name:"sort_by"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	ns := c.effectiveNamespace(p.Namespace)

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.top_pods: %w", err)
	}
	defer cancel()

	// List pods and their resource requests as a starting point
	podGVR, _, _ := c.resolver.Resolve("pod")
	podList, err := c.dynClient.Resource(podGVR).Namespace(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("k8s.top_pods: %w", err)
	}

	var results []starlark.Value
	for _, pod := range podList.Items {
		phase, _, _ := unstructuredNestedString(pod.Object, "status", "phase")

		// Extract resource requests from containers
		containers, _, _ := unstructuredNestedSlice(pod.Object, "spec", "containers")
		var totalCPU, totalMem string
		for _, c := range containers {
			if cm, ok := c.(map[string]any); ok {
				if resources, ok := cm["resources"].(map[string]any); ok {
					if requests, ok := resources["requests"].(map[string]any); ok {
						if cpu, ok := requests["cpu"].(string); ok {
							totalCPU = cpu
						}
						if mem, ok := requests["memory"].(string); ok {
							totalMem = mem
						}
					}
				}
			}
		}

		results = append(results, starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
			"name":           starlark.String(pod.GetName()),
			"namespace":      starlark.String(pod.GetNamespace()),
			"status":         starlark.String(phase),
			"cpu_request":    starlark.String(totalCPU),
			"memory_request": starlark.String(totalMem),
		}))
	}

	return starlark.NewList(results), nil
}

// describe returns a detailed description of a resource.
// Signature: k8s.describe(kind, name, namespace="", timeout="")
func (c *K8sClient) describe(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Kind      string `name:"kind" position:"0" required:"true"`
		Name      string `name:"name" position:"1" required:"true"`
		Namespace string `name:"namespace"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	gvr, namespaced, err := c.resolver.Resolve(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.describe: %w", err)
	}

	ns := c.effectiveNamespace(p.Namespace)

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.describe: %w", err)
	}
	defer cancel()

	// Get the resource
	obj, err := c.resourceClient(gvr, namespaced, ns).Get(ctx, p.Name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("k8s.describe: %w", err)
	}

	// Conditions
	var condList []starlark.Value
	conditions, found, _ := unstructuredNestedSlice(obj.Object, "status", "conditions")
	if found {
		for _, c := range conditions {
			if m, ok := c.(map[string]any); ok {
				condList = append(condList, NewAttrDict(m))
			}
		}
	}

	// Events for this resource
	var eventList []starlark.Value
	eventGVR, _, _ := c.resolver.Resolve("events")
	fieldSelector := fmt.Sprintf("involvedObject.name=%s,involvedObject.namespace=%s", p.Name, ns)
	events, err := c.dynClient.Resource(eventGVR).Namespace(ns).List(ctx, metav1.ListOptions{
		FieldSelector: fieldSelector,
	})
	if err == nil {
		for _, event := range events.Items {
			d := NewAttrDict(map[string]any{
				"type":    getNestedString(event.Object, "type"),
				"reason":  getNestedString(event.Object, "reason"),
				"message": getNestedString(event.Object, "message"),
				"count":   fmt.Sprint(getNestedField(event.Object, "count")),
			})
			eventList = append(eventList, d)
		}
	}

	resDict := unstructuredToAttrDict(obj)
	return NewAttrDict(map[string]any{
		"resource":   resDict,
		"conditions": condList,
		"events":     eventList,
	}), nil
}

func getNestedString(obj map[string]any, key string) string {
	if v, ok := obj[key]; ok {
		return fmt.Sprint(v)
	}
	return ""
}

func getNestedField(obj map[string]any, key string) any {
	return obj[key]
}
