package k8s

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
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

func isMetricsUnavailableError(err error) bool {
	if err == nil {
		return false
	}
	return apierrors.IsNotFound(err) ||
		apierrors.IsServiceUnavailable(err) ||
		apierrors.IsMethodNotSupported(err) ||
		meta.IsNoMatchError(err)
}

// fetchMetricsItems queries metrics.k8s.io/v1 first, automatically falling back to v1beta1 on version skew or unavailability.
// Auth, permission, and timeout errors propagate immediately rather than falling back.
func (c *K8sClient) fetchMetricsItems(ctx context.Context, resourceName, ns, labelSelector string) ([]unstructured.Unstructured, error) {
	listOpts := metav1.ListOptions{}
	if labelSelector != "" {
		listOpts.LabelSelector = labelSelector
	}
	namespaced := ns != ""

	v1GVR := schema.GroupVersionResource{Group: "metrics.k8s.io", Version: "v1", Resource: resourceName}
	list, err := c.listResourceClient(v1GVR, namespaced, ns).List(ctx, listOpts)
	if err == nil && len(list.Items) > 0 {
		return list.Items, nil
	}
	if err != nil && !isMetricsUnavailableError(err) {
		return nil, err
	}

	v1beta1GVR := schema.GroupVersionResource{Group: "metrics.k8s.io", Version: "v1beta1", Resource: resourceName}
	betaList, betaErr := c.listResourceClient(v1beta1GVR, namespaced, ns).List(ctx, listOpts)
	if betaErr == nil {
		return betaList.Items, nil
	}
	if isMetricsUnavailableError(betaErr) {
		return nil, nil
	}
	return nil, betaErr
}

func formatCPUMillicores(q resource.Quantity) string {
	milli := q.MilliValue()
	if milli == 0 && !q.IsZero() {
		return q.String()
	}
	return fmt.Sprintf("%dm", milli)
}

func formatMemoryUsage(q resource.Quantity) string {
	totalBytes := q.Value()
	const mib = 1024 * 1024
	const kib = 1024
	if totalBytes >= mib {
		return fmt.Sprintf("%dMi", totalBytes/mib)
	}
	if totalBytes >= kib {
		return fmt.Sprintf("%dKi", totalBytes/kib)
	}
	return q.String()
}

func parseQuantityOrZero(val any) resource.Quantity {
	if raw, ok := val.(string); ok && raw != "" {
		if q, err := resource.ParseQuantity(raw); err == nil {
			return q
		}
	}
	return resource.Quantity{}
}

func normalizeSortBy(op, sortBy string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(sortBy))
	switch normalized {
	case "", "cpu", "memory", "mem":
		return normalized, nil
	default:
		return "", fmt.Errorf("%s: unknown sort_by %q (use cpu or memory)", op, sortBy)
	}
}

// topNodes returns resource usage for nodes using the metrics.k8s.io API with fallback to capacity/allocatable.
// Signature: k8s.top_nodes(sort_by="", timeout="")
func (c *K8sClient) topNodes(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		SortBy  string `name:"sort_by"`
		Timeout string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}
	sortBy, err := normalizeSortBy("k8s.top_nodes", p.SortBy)
	if err != nil {
		return nil, err
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.top_nodes: %w", err)
	}
	defer cancel()

	nodeGVR, _, _ := c.resolver.Resolve("node")
	nodeList, err := c.dynClient.Resource(nodeGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("k8s.top_nodes: %w", err)
	}

	metricsByNode := make(map[string]unstructured.Unstructured)
	if len(nodeList.Items) > 0 {
		mItems, mErr := c.fetchMetricsItems(ctx, "nodes", "", "")
		if mErr != nil {
			return nil, fmt.Errorf("k8s.top_nodes: %w", mErr)
		}
		for _, item := range mItems {
			metricsByNode[item.GetName()] = item
		}
	}

	type nodeRow struct {
		name             string
		cpuUsageStr      string
		memUsageStr      string
		cpuPct           float64
		memPct           float64
		metricsAvailable bool
		sortCPU          resource.Quantity
		sortMem          resource.Quantity
		capMap           map[string]any
		allocMap         map[string]any
	}

	rows := make([]nodeRow, 0, len(nodeList.Items))
	for _, node := range nodeList.Items {
		var capMap, allocMap map[string]any
		if capacity, _, _ := nestedField(node.Object, "status", "capacity"); capacity != nil {
			if m, ok := capacity.(map[string]any); ok {
				capMap = m
			}
		}
		if allocatable, _, _ := nestedField(node.Object, "status", "allocatable"); allocatable != nil {
			if m, ok := allocatable.(map[string]any); ok {
				allocMap = m
			}
		}
		if capMap == nil {
			capMap = map[string]any{}
		}
		if allocMap == nil {
			allocMap = map[string]any{}
		}

		allocCPU := parseQuantityOrZero(allocMap["cpu"])
		allocMem := parseQuantityOrZero(allocMap["memory"])

		row := nodeRow{
			name:     node.GetName(),
			sortCPU:  allocCPU,
			sortMem:  allocMem,
			capMap:   capMap,
			allocMap: allocMap,
		}

		if nm, ok := metricsByNode[node.GetName()]; ok {
			cpuStr, _, _ := unstructuredNestedString(nm.Object, "usage", "cpu")
			memStr, _, _ := unstructuredNestedString(nm.Object, "usage", "memory")
			cpuUsage := parseQuantityOrZero(cpuStr)
			memUsage := parseQuantityOrZero(memStr)
			row.metricsAvailable = true
			row.cpuUsageStr = formatCPUMillicores(cpuUsage)
			row.memUsageStr = formatMemoryUsage(memUsage)
			row.sortCPU = cpuUsage
			row.sortMem = memUsage
			if allocCPU.MilliValue() > 0 {
				row.cpuPct = math.Round((float64(cpuUsage.MilliValue())*100.0/float64(allocCPU.MilliValue()))*100) / 100
			}
			if allocMem.Value() > 0 {
				row.memPct = math.Round((float64(memUsage.Value())*100.0/float64(allocMem.Value()))*100) / 100
			}
		}
		rows = append(rows, row)
	}

	if sortBy != "" {
		slices.SortStableFunc(rows, func(a, b nodeRow) int {
			var cmp int
			if sortBy == "cpu" {
				cmp = b.sortCPU.Cmp(a.sortCPU)
			} else {
				cmp = b.sortMem.Cmp(a.sortMem)
			}
			if cmp != 0 {
				return cmp
			}
			return strings.Compare(a.name, b.name)
		})
	}

	results := make([]starlark.Value, len(rows))
	for i, row := range rows {
		results[i] = newK8sStruct(starlark.StringDict{
			"name":              starlark.String(row.name),
			"cpu_usage":         starlark.String(row.cpuUsageStr),
			"memory_usage":      starlark.String(row.memUsageStr),
			"cpu_percent":       starlark.Float(row.cpuPct),
			"memory_percent":    starlark.Float(row.memPct),
			"metrics_available": starlark.Bool(row.metricsAvailable),
			"capacity":          NewAttrDict(row.capMap),
			"allocatable":       NewAttrDict(row.allocMap),
		})
	}

	return starlark.NewList(results), nil
}

// topPods returns resource usage for pods using metrics.k8s.io API with fallback to summed container requests.
// Signature: k8s.top_pods(namespace="", all_namespaces=False, labels="", containers=False, sort_by="", timeout="")
func (c *K8sClient) topPods(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Namespace     string `name:"namespace"`
		AllNamespaces bool   `name:"all_namespaces"`
		Labels        string `name:"labels"`
		Containers    bool   `name:"containers"`
		SortBy        string `name:"sort_by"`
		Timeout       string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	sortBy, err := normalizeSortBy("k8s.top_pods", p.SortBy)
	if err != nil {
		return nil, err
	}
	ns, err := c.resolveListNamespace("k8s.top_pods", p.Namespace, p.AllNamespaces)
	if err != nil {
		return nil, err
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.top_pods: %w", err)
	}
	defer cancel()

	listOpts := metav1.ListOptions{}
	if p.Labels != "" {
		listOpts.LabelSelector = p.Labels
	}

	podGVR, _, _ := c.resolver.Resolve("pod")
	podList, err := c.listResourceClient(podGVR, true, ns).List(ctx, listOpts)
	if err != nil {
		return nil, fmt.Errorf("k8s.top_pods: %w", err)
	}
	if len(podList.Items) == 0 {
		return starlark.NewList(nil), nil
	}

	metricsByPod := make(map[string]unstructured.Unstructured)
	mItems, mErr := c.fetchMetricsItems(ctx, "pods", ns, p.Labels)
	if mErr != nil {
		return nil, fmt.Errorf("k8s.top_pods: %w", mErr)
	}
	for _, item := range mItems {
		metricsByPod[item.GetNamespace()+"/"+item.GetName()] = item
	}

	type podUsage struct {
		name             string
		namespace        string
		status           string
		cpuUsageStr      string
		memUsageStr      string
		cpuReqStr        string
		memReqStr        string
		metricsAvailable bool
		sortCPU          resource.Quantity
		sortMem          resource.Quantity
		containerStructs []starlark.Value
	}

	rows := make([]podUsage, 0, len(podList.Items))
	for _, pod := range podList.Items {
		phase, _, _ := unstructuredNestedString(pod.Object, "status", "phase")

		containers, _, _ := unstructuredNestedSlice(pod.Object, "spec", "containers")
		var cpuReqTotal, memReqTotal resource.Quantity
		var hasCPUReq, hasMemReq bool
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
					cpuReqTotal.Add(q)
					hasCPUReq = true
				}
			}
			if memRaw, ok := requests["memory"].(string); ok && memRaw != "" {
				if q, qErr := resource.ParseQuantity(memRaw); qErr == nil {
					memReqTotal.Add(q)
					hasMemReq = true
				}
			}
		}

		row := podUsage{
			name:      pod.GetName(),
			namespace: pod.GetNamespace(),
			status:    phase,
			sortCPU:   cpuReqTotal,
			sortMem:   memReqTotal,
		}
		if hasCPUReq {
			row.cpuReqStr = cpuReqTotal.String()
		}
		if hasMemReq {
			row.memReqStr = memReqTotal.String()
		}

		podKey := pod.GetNamespace() + "/" + pod.GetName()
		if pm, ok := metricsByPod[podKey]; ok {
			mContainers, _, _ := unstructuredNestedSlice(pm.Object, "containers")
			var cpuUseTotal, memUseTotal resource.Quantity
			for _, mc := range mContainers {
				cm, ok := mc.(map[string]any)
				if !ok {
					continue
				}
				cName, _ := cm["name"].(string)
				usageMap, _ := cm["usage"].(map[string]any)
				cCPU := parseQuantityOrZero(usageMap["cpu"])
				cMem := parseQuantityOrZero(usageMap["memory"])
				cpuUseTotal.Add(cCPU)
				memUseTotal.Add(cMem)
				if p.Containers {
					row.containerStructs = append(row.containerStructs, newK8sStruct(starlark.StringDict{
						"name":         starlark.String(cName),
						"cpu_usage":    starlark.String(formatCPUMillicores(cCPU)),
						"memory_usage": starlark.String(formatMemoryUsage(cMem)),
					}))
				}
			}
			row.metricsAvailable = true
			row.cpuUsageStr = formatCPUMillicores(cpuUseTotal)
			row.memUsageStr = formatMemoryUsage(memUseTotal)
			row.sortCPU = cpuUseTotal
			row.sortMem = memUseTotal
		}

		rows = append(rows, row)
	}

	if sortBy != "" {
		slices.SortStableFunc(rows, func(a, b podUsage) int {
			var cmp int
			if sortBy == "cpu" {
				cmp = b.sortCPU.Cmp(a.sortCPU)
			} else {
				cmp = b.sortMem.Cmp(a.sortMem)
			}
			if cmp != 0 {
				return cmp
			}
			if nsCmp := strings.Compare(a.namespace, b.namespace); nsCmp != 0 {
				return nsCmp
			}
			return strings.Compare(a.name, b.name)
		})
	}

	results := make([]starlark.Value, len(rows))
	for i, row := range rows {
		results[i] = newK8sStruct(starlark.StringDict{
			"name":              starlark.String(row.name),
			"namespace":         starlark.String(row.namespace),
			"status":            starlark.String(row.status),
			"cpu_usage":         starlark.String(row.cpuUsageStr),
			"memory_usage":      starlark.String(row.memUsageStr),
			"cpu_request":       starlark.String(row.cpuReqStr),
			"memory_request":    starlark.String(row.memReqStr),
			"metrics_available": starlark.Bool(row.metricsAvailable),
			"containers":        starlark.NewList(row.containerStructs),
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
