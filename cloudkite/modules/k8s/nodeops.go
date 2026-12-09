package k8s

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/project-starkite/starkite/libkite"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

var (
	drainRetryInterval = 5 * time.Second
	drainPollInterval  = 500 * time.Millisecond
)

type drainTarget struct {
	ns   string
	name string
	uid  string
}

func podHasEmptyDir(pod *unstructured.Unstructured) bool {
	vols, ok, _ := unstructuredNestedSlice(pod.Object, "spec", "volumes")
	if !ok {
		return false
	}
	for _, v := range vols {
		if vm, ok := v.(map[string]any); ok {
			if ed, exists := vm["emptyDir"]; exists && ed != nil {
				return true
			}
		}
	}
	return false
}

// drain cordons a node and evicts its pods via policy/v1 Eviction.
// Signature: k8s.drain(node, force=False, ignore_daemonsets=False, delete_emptydir_data=False, grace_period=-1, dry_run=False, timeout="3m")
func (c *K8sClient) drain(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Node               string `name:"node" position:"0" required:"true"`
		Force              bool   `name:"force"`
		IgnoreDaemonsets   bool   `name:"ignore_daemonsets"`
		DeleteEmptyDirData bool   `name:"delete_emptydir_data"`
		GracePeriod        int    `name:"grace_period"`
		DryRun             bool   `name:"dry_run"`
		Timeout            string `name:"timeout"`
	}
	p.GracePeriod = -1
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

	effectiveDryRun := c.isDryRun(p.DryRun)
	patchOpts := metav1.PatchOptions{}
	if effectiveDryRun {
		patchOpts.DryRun = []string{metav1.DryRunAll}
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

	// Step 3: Filter & pre-validate all pods on the node before evicting
	var targets []drainTarget
	var blockingErrs []string

	for i := range podList.Items {
		pod := &podList.Items[i]
		if nodeName, ok, _ := unstructuredNestedString(pod.Object, "spec", "nodeName"); ok && nodeName != p.Node {
			continue
		}
		if anns := pod.GetAnnotations(); anns != nil && anns[corev1.MirrorPodAnnotationKey] != "" {
			continue
		}
		if phase, _, _ := unstructuredNestedString(pod.Object, "status", "phase"); phase == "Succeeded" || phase == "Failed" {
			continue
		}

		podName := pod.GetName()
		podNs := pod.GetNamespace()

		ownerRefs := pod.GetOwnerReferences()
		isDaemonSet := false
		hasController := false
		for _, ref := range ownerRefs {
			if ref.Kind == "DaemonSet" {
				isDaemonSet = true
				break
			}
			if ref.Controller != nil && *ref.Controller {
				hasController = true
			}
		}

		if isDaemonSet {
			if p.IgnoreDaemonsets {
				continue
			}
			blockingErrs = append(blockingErrs, fmt.Sprintf("DaemonSet-managed pod %s/%s (pass ignore_daemonsets=True to skip)", podNs, podName))
			continue
		}
		if !hasController && !p.Force {
			blockingErrs = append(blockingErrs, fmt.Sprintf("standalone pod %s/%s not managed by a controller (pass force=True to delete)", podNs, podName))
		}
		if podHasEmptyDir(pod) && !p.DeleteEmptyDirData {
			blockingErrs = append(blockingErrs, fmt.Sprintf("pod %s/%s uses emptyDir local storage (pass delete_emptydir_data=True to delete)", podNs, podName))
		}

		targets = append(targets, drainTarget{
			ns:   podNs,
			name: podName,
			uid:  string(pod.GetUID()),
		})
	}

	if len(blockingErrs) > 0 {
		return nil, fmt.Errorf("k8s.drain %q: %s", p.Node, strings.Join(blockingErrs, "; "))
	}

	// Step 4: Evict eligible pods through /eviction subresource (honoring PDBs)
	var evicted []string
	var errs []string
	var pending []drainTarget

	for _, tgt := range targets {
		for {
			evictErr := c.evictPod(ctx, tgt.ns, tgt.name, int64(p.GracePeriod), effectiveDryRun)
			if evictErr == nil {
				evicted = append(evicted, tgt.ns+"/"+tgt.name)
				pending = append(pending, tgt)
				break
			}
			if apierrors.IsNotFound(evictErr) {
				break
			}
			if apierrors.IsTooManyRequests(evictErr) && !effectiveDryRun {
				wait := drainRetryInterval
				if drainRetryInterval > time.Second {
					if delay, ok := apierrors.SuggestsClientDelay(evictErr); ok && delay > 0 {
						wait = time.Duration(delay) * time.Second
					}
				}
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
					errs = append(errs, fmt.Sprintf("%s/%s: %v", tgt.ns, tgt.name, ctx.Err()))
					goto doneEvict
				case <-timer.C:
					continue
				}
			}
			errs = append(errs, fmt.Sprintf("%s/%s: %v", tgt.ns, tgt.name, evictErr))
			break
		}
	}
doneEvict:

	// Step 5: Wait for evicted pods to terminate
	if !effectiveDryRun && len(pending) > 0 {
		for len(pending) > 0 {
			stillRunning := pending[:0]
			for _, tgt := range pending {
				cur, getErr := c.dynClient.Resource(podGVR).Namespace(tgt.ns).Get(ctx, tgt.name, metav1.GetOptions{})
				if apierrors.IsNotFound(getErr) {
					continue
				}
				if getErr == nil {
					if tgt.uid != "" && string(cur.GetUID()) != tgt.uid {
						continue
					}
					if phase, _, _ := unstructuredNestedString(cur.Object, "status", "phase"); phase == "Succeeded" || phase == "Failed" {
						continue
					}
				}
				stillRunning = append(stillRunning, tgt)
			}
			pending = stillRunning
			if len(pending) == 0 {
				break
			}
			timer := time.NewTimer(drainPollInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				for _, tgt := range pending {
					errs = append(errs, fmt.Sprintf("%s/%s: timed out waiting for termination: %v", tgt.ns, tgt.name, ctx.Err()))
				}
				pending = nil
			case <-timer.C:
			}
		}
	}

	return newK8sStruct(starlark.StringDict{
		"node":    starlark.String(p.Node),
		"evicted": stringListValue(evicted),
		"errors":  stringListValue(errs),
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

	sortBy := strings.ToLower(strings.TrimSpace(p.SortBy))
	switch sortBy {
	case "", "cpu", "memory", "mem":
	default:
		return nil, fmt.Errorf("k8s.top_pods: unknown sort_by %q (use cpu or memory)", p.SortBy)
	}

	ns := c.effectiveNamespace(p.Namespace)

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.top_pods: %w", err)
	}
	defer cancel()

	// List pods and sum their container resource requests
	podGVR, _, _ := c.resolver.Resolve("pod")
	podList, err := c.dynClient.Resource(podGVR).Namespace(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("k8s.top_pods: %w", err)
	}

	type podUsage struct {
		name      string
		namespace string
		status    string
		cpuQty    resource.Quantity
		memQty    resource.Quantity
		cpuStr    string
		memStr    string
	}

	rows := make([]podUsage, 0, len(podList.Items))
	for _, pod := range podList.Items {
		phase, _, _ := unstructuredNestedString(pod.Object, "status", "phase")

		containers, _, _ := unstructuredNestedSlice(pod.Object, "spec", "containers")
		var cpuTotal, memTotal resource.Quantity
		var hasCPU, hasMem bool
		for _, cont := range containers {
			cm, ok := cont.(map[string]any)
			if !ok {
				continue
			}
			resources, ok := cm["resources"].(map[string]any)
			if !ok {
				continue
			}
			requests, ok := resources["requests"].(map[string]any)
			if !ok {
				continue
			}
			if cpuRaw, ok := requests["cpu"].(string); ok && cpuRaw != "" {
				if q, qErr := resource.ParseQuantity(cpuRaw); qErr == nil {
					cpuTotal.Add(q)
					hasCPU = true
				}
			}
			if memRaw, ok := requests["memory"].(string); ok && memRaw != "" {
				if q, qErr := resource.ParseQuantity(memRaw); qErr == nil {
					memTotal.Add(q)
					hasMem = true
				}
			}
		}

		var cpuStr, memStr string
		if hasCPU {
			cpuStr = cpuTotal.String()
		}
		if hasMem {
			memStr = memTotal.String()
		}
		rows = append(rows, podUsage{
			name:      pod.GetName(),
			namespace: pod.GetNamespace(),
			status:    phase,
			cpuQty:    cpuTotal,
			memQty:    memTotal,
			cpuStr:    cpuStr,
			memStr:    memStr,
		})
	}

	if sortBy != "" {
		sort.SliceStable(rows, func(i, j int) bool {
			var cmp int
			if sortBy == "cpu" {
				cmp = rows[i].cpuQty.Cmp(rows[j].cpuQty)
			} else {
				cmp = rows[i].memQty.Cmp(rows[j].memQty)
			}
			if cmp != 0 {
				return cmp > 0
			}
			return rows[i].name < rows[j].name
		})
	}

	results := make([]starlark.Value, len(rows))
	for i, row := range rows {
		results[i] = starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
			"name":           starlark.String(row.name),
			"namespace":      starlark.String(row.namespace),
			"status":         starlark.String(row.status),
			"cpu_request":    starlark.String(row.cpuStr),
			"memory_request": starlark.String(row.memStr),
		})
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
		for _, cond := range conditions {
			if m, ok := cond.(map[string]any); ok {
				condList = append(condList, NewAttrDict(m))
			}
		}
	}

	// Events for this resource using unified events.k8s.io/v1 + core/v1 lookup.
	eventNS := ""
	if namespaced {
		eventNS = ns
	}
	var eventList []starlark.Value
	if evStructs, evErr := c.queryEvents(ctx, eventQueryOpts{
		namespace: eventNS,
		targetUID: string(obj.GetUID()),
		kind:      obj.GetKind(),
		name:      obj.GetName(),
	}); evErr == nil {
		eventList = make([]starlark.Value, len(evStructs))
		for i, st := range evStructs {
			eventList[i] = st
		}
	}

	resDict := unstructuredToAttrDict(obj)
	return newK8sStruct(starlark.StringDict{
		"resource":   resDict,
		"conditions": starlark.NewList(condList),
		"events":     starlark.NewList(eventList),
	}), nil
}
