package k8s

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

var deletePollInterval = 250 * time.Millisecond

// get retrieves a single Kubernetes resource.
// Signature: k8s.get(kind, name, namespace="", timeout="")
func (c *K8sClient) get(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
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
		return nil, fmt.Errorf("k8s.get: %w", err)
	}

	ns := c.effectiveNamespace(p.Namespace)

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.get: %w", err)
	}
	defer cancel()

	obj, err := c.resourceClient(gvr, namespaced, ns).Get(ctx, p.Name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("k8s.get: %w", err)
	}

	return unstructuredToDict(obj)
}

// listResources retrieves a list of Kubernetes resources.
// Signature: k8s.list(kind, namespace="", all_namespaces=False, labels="", fields="", timeout="")
func (c *K8sClient) listResources(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Kind          string `name:"kind" position:"0" required:"true"`
		Namespace     string `name:"namespace"`
		AllNamespaces bool   `name:"all_namespaces"`
		Labels        string `name:"labels"`
		Fields        string `name:"fields"`
		Timeout       string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	ns, err := c.resolveListNamespace("k8s.list", p.Namespace, p.AllNamespaces)
	if err != nil {
		return nil, err
	}

	gvr, namespaced, err := c.resolver.Resolve(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.list: %w", err)
	}

	opts := metav1.ListOptions{}
	if p.Labels != "" {
		opts.LabelSelector = p.Labels
	}
	if p.Fields != "" {
		opts.FieldSelector = p.Fields
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.list: %w", err)
	}
	defer cancel()

	list, err := c.listResourceClient(gvr, namespaced, ns).List(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("k8s.list: %w", err)
	}

	items := make([]starlark.Value, 0, len(list.Items))
	for i := range list.Items {
		dict, err := unstructuredToDict(&list.Items[i])
		if err != nil {
			return nil, fmt.Errorf("k8s.list: item %d: %w", i, err)
		}
		items = append(items, dict)
	}

	return starlark.NewList(items), nil
}

// create creates a new Kubernetes resource.
// Signature: k8s.create(manifest, namespace="", dry_run=False, timeout="")
func (c *K8sClient) create(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	// manifest is starlark.Value at position 0 — extract before startype
	var manifest starlark.Value
	filteredKwargs := filterKwargValue(kwargs, "manifest", &manifest)
	remaining := args
	if manifest == nil && len(args) > 0 {
		manifest = args[0]
		remaining = args[1:]
	}

	var p struct {
		Namespace string `name:"namespace"`
		DryRun    bool   `name:"dry_run"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(remaining, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}
	if manifest == nil {
		return nil, fmt.Errorf("k8s.create: missing required argument: manifest")
	}

	objs, err := parseManifest(manifest)
	if err != nil {
		return nil, fmt.Errorf("k8s.create: %w", err)
	}

	ns := c.effectiveNamespace(p.Namespace)

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.create: %w", err)
	}
	defer cancel()

	opts := metav1.CreateOptions{}
	if c.isDryRun(p.DryRun) {
		opts.DryRun = []string{metav1.DryRunAll}
	}

	results := make([]starlark.Value, 0, len(objs))
	for _, obj := range objs {
		gvk := obj.GroupVersionKind()
		gvr, namespaced, err := c.resolver.ResolveGVK(gvk)
		if err != nil {
			return nil, fmt.Errorf("k8s.create: %w", err)
		}

		objNs := ns
		if n := obj.GetNamespace(); n != "" {
			objNs = n
		}

		created, err := c.resourceClient(gvr, namespaced, objNs).Create(ctx, obj, opts)
		if err != nil {
			return nil, fmt.Errorf("k8s.create: %s %q: %w", gvk.Kind, obj.GetName(), err)
		}

		dict, err := unstructuredToDict(created)
		if err != nil {
			return nil, fmt.Errorf("k8s.create: convert result: %w", err)
		}
		results = append(results, dict)
	}

	if len(results) == 1 {
		return results[0], nil
	}
	return starlark.NewList(results), nil
}

// apply performs server-side apply on Kubernetes resources.
// Signature: k8s.apply(manifest, namespace="", field_manager="starkite", dry_run=False, force=False, timeout="")
func (c *K8sClient) apply(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	// manifest and owner are starlark.Value — extract before startype
	var manifest, ownerValue starlark.Value
	filteredKwargs := filterKwargValue(kwargs, "manifest", &manifest)
	filteredKwargs = filterKwargValue(filteredKwargs, "owner", &ownerValue)
	remaining := args
	if manifest == nil && len(args) > 0 {
		manifest = args[0]
		remaining = args[1:]
	}

	var p struct {
		Namespace    string `name:"namespace"`
		FieldManager string `name:"field_manager"`
		DryRun       bool   `name:"dry_run"`
		Force        bool   `name:"force"`
		Prune        bool   `name:"prune"`
		PruneLabels  any    `name:"prune_labels"`
		Timeout      string `name:"timeout"`
	}
	if err := startype.Args(remaining, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}
	if manifest == nil {
		return nil, fmt.Errorf("k8s.apply: missing required argument: manifest")
	}

	fieldManager := p.FieldManager
	if fieldManager == "" {
		fieldManager = "starkite"
	}

	objs, err := parseManifest(manifest)
	if err != nil {
		return nil, fmt.Errorf("k8s.apply: %w", err)
	}

	ns := c.effectiveNamespace(p.Namespace)

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.apply: %w", err)
	}
	defer cancel()

	effectiveDryRun := c.isDryRun(p.DryRun)
	opts := metav1.PatchOptions{
		FieldManager: fieldManager,
		Force:        &p.Force,
	}
	if effectiveDryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}

	appliedKeys := make(map[string]bool)
	type gvrTarget struct {
		gvr        schema.GroupVersionResource
		namespaced bool
		namespaces map[string]bool
	}
	targetGVRs := make(map[schema.GroupVersionResource]*gvrTarget)

	results := make([]starlark.Value, 0, len(objs))
	for _, obj := range objs {
		gvk := obj.GroupVersionKind()
		gvr, namespaced, err := c.resolver.ResolveGVK(gvk)
		if err != nil {
			return nil, fmt.Errorf("k8s.apply: %w", err)
		}

		// Inject ownerReference if owner is provided
		if ownerValue != nil {
			if err := injectOwnerRef(obj, ownerValue); err != nil {
				return nil, fmt.Errorf("k8s.apply: owner: %w", err)
			}
			if act, ok := thread.Local(ActiveControllerKey).(ActiveController); ok && act != nil {
				act.AutoWatch(gvr)
			}
		}

		data, err := json.Marshal(obj.Object)
		if err != nil {
			return nil, fmt.Errorf("k8s.apply: marshal: %w", err)
		}

		objNs := ns
		if n := obj.GetNamespace(); n != "" {
			objNs = n
		}

		key := gvr.String() + "/" + objNs + "/" + obj.GetName()
		appliedKeys[key] = true
		if p.Prune {
			tgt, ok := targetGVRs[gvr]
			if !ok {
				tgt = &gvrTarget{
					gvr:        gvr,
					namespaced: namespaced,
					namespaces: make(map[string]bool),
				}
				targetGVRs[gvr] = tgt
			}
			tgt.namespaces[objNs] = true
		}

		applied, err := c.resourceClient(gvr, namespaced, objNs).Patch(ctx, obj.GetName(), types.ApplyPatchType, data, opts)
		if err != nil {
			return nil, fmt.Errorf("k8s.apply: %s %q: %w", gvk.Kind, obj.GetName(), err)
		}

		dict, err := unstructuredToDict(applied)
		if err != nil {
			return nil, fmt.Errorf("k8s.apply: convert result: %w", err)
		}
		results = append(results, dict)
	}

	// Prune omitted resources previously managed by field_manager
	if p.Prune {
		var pruneLabelSelector string
		if p.PruneLabels != nil {
			switch pl := p.PruneLabels.(type) {
			case string:
				pruneLabelSelector = pl
			case map[string]any:
				var pairs []string
				for k, v := range pl {
					pairs = append(pairs, fmt.Sprintf("%s=%v", k, v))
				}
				pruneLabelSelector = strings.Join(pairs, ",")
			case *starlark.Dict:
				d, _, err := libkite.ValueToMap(pl)
				if err != nil {
					return nil, fmt.Errorf("k8s.apply: prune_labels: %w", err)
				}
				var pairs []string
				for k, v := range d {
					pairs = append(pairs, fmt.Sprintf("%s=%v", k, v))
				}
				pruneLabelSelector = strings.Join(pairs, ",")
			default:
				if sv, ok := pl.(starlark.Value); ok {
					if d, isMap, err := libkite.ValueToMap(sv); err != nil {
						return nil, fmt.Errorf("k8s.apply: prune_labels: %w", err)
					} else if isMap {
						var pairs []string
						for k, v := range d {
							pairs = append(pairs, fmt.Sprintf("%s=%v", k, v))
						}
						pruneLabelSelector = strings.Join(pairs, ",")
					}
				}
			}
		}

		delOpts := metav1.DeleteOptions{}
		if effectiveDryRun {
			delOpts.DryRun = []string{metav1.DryRunAll}
		}
		for _, tgt := range targetGVRs {
			listOpts := metav1.ListOptions{LabelSelector: pruneLabelSelector}
			pruneScope := func(tgtNs string) {
				resClient := c.resourceClient(tgt.gvr, tgt.namespaced, tgtNs)
				list, err := resClient.List(ctx, listOpts)
				if err != nil {
					return
				}
				for i := range list.Items {
					item := &list.Items[i]
					itemKey := tgt.gvr.String() + "/" + tgtNs + "/" + item.GetName()
					if appliedKeys[itemKey] {
						continue
					}
					if isManagedByFieldManager(item, fieldManager) && !effectiveDryRun {
						_ = resClient.Delete(ctx, item.GetName(), delOpts)
					}
				}
			}
			if tgt.namespaced {
				for tgtNs := range tgt.namespaces {
					pruneScope(tgtNs)
				}
			} else {
				pruneScope("")
			}
		}
	}

	if len(results) == 1 {
		return results[0], nil
	}
	return starlark.NewList(results), nil
}

// del deletes one or more Kubernetes resources by name or label selector.
// Signature: k8s.delete(kind, name="", namespace="", labels="", ignore_not_found=False, wait=False, propagation="Background", dry_run=False, timeout="")
// Returns: struct(deleted=bool, count=int, not_found=bool)
func (c *K8sClient) del(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Kind           string `name:"kind" position:"0" required:"true"`
		Name           string `name:"name" position:"1"`
		Namespace      string `name:"namespace"`
		Labels         string `name:"labels"`
		IgnoreNotFound bool   `name:"ignore_not_found"`
		Wait           bool   `name:"wait"`
		Propagation    string `name:"propagation"`
		DryRun         bool   `name:"dry_run"`
		Timeout        string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}
	if p.Name == "" && p.Labels == "" {
		return nil, fmt.Errorf("k8s.delete: either name or labels must be specified")
	}
	if p.Name != "" && p.Labels != "" {
		return nil, fmt.Errorf("k8s.delete: cannot specify both name %q and labels %q", p.Name, p.Labels)
	}

	gvr, namespaced, err := c.resolver.Resolve(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.delete: %w", err)
	}

	ns := c.effectiveNamespace(p.Namespace)
	dryRun := c.isDryRun(p.DryRun)

	opts := metav1.DeleteOptions{}
	if dryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}
	switch strings.ToLower(p.Propagation) {
	case "orphan":
		policy := metav1.DeletePropagationOrphan
		opts.PropagationPolicy = &policy
	case "foreground":
		policy := metav1.DeletePropagationForeground
		opts.PropagationPolicy = &policy
	case "", "background":
		policy := metav1.DeletePropagationBackground
		opts.PropagationPolicy = &policy
	default:
		return nil, fmt.Errorf("k8s.delete: unknown propagation policy %q", p.Propagation)
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.delete: %w", err)
	}
	defer cancel()

	resClient := c.resourceClient(gvr, namespaced, ns)

	if p.Labels != "" {
		listOpts := metav1.ListOptions{LabelSelector: p.Labels}
		matched, listErr := resClient.List(ctx, listOpts)
		if listErr != nil {
			return nil, fmt.Errorf("k8s.delete: list: %w", listErr)
		}
		count := len(matched.Items)
		if count == 0 {
			return newK8sStruct(starlark.StringDict{
				"deleted":   starlark.False,
				"count":     starlark.MakeInt(0),
				"not_found": starlark.True,
			}), nil
		}
		if delErr := resClient.DeleteCollection(ctx, opts, listOpts); delErr != nil {
			if apierrors.IsNotFound(delErr) && p.IgnoreNotFound {
				return newK8sStruct(starlark.StringDict{
					"deleted":   starlark.False,
					"count":     starlark.MakeInt(0),
					"not_found": starlark.True,
				}), nil
			}
			return nil, fmt.Errorf("k8s.delete: %w", delErr)
		}
		if p.Wait && !dryRun {
			for {
				rem, remErr := resClient.List(ctx, listOpts)
				if remErr != nil {
					if apierrors.IsNotFound(remErr) {
						break
					}
					return nil, fmt.Errorf("k8s.delete: wait: %w", remErr)
				}
				if len(rem.Items) == 0 {
					break
				}
				timer := time.NewTimer(deletePollInterval)
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil, fmt.Errorf("k8s.delete: timed out waiting for %s deletion (labels=%q): %w", p.Kind, p.Labels, ctx.Err())
				case <-timer.C:
				}
			}
		}
		return newK8sStruct(starlark.StringDict{
			"deleted":   starlark.True,
			"count":     starlark.MakeInt(count),
			"not_found": starlark.False,
		}), nil
	}

	if err := resClient.Delete(ctx, p.Name, opts); err != nil {
		if apierrors.IsNotFound(err) && p.IgnoreNotFound {
			return newK8sStruct(starlark.StringDict{
				"deleted":   starlark.False,
				"count":     starlark.MakeInt(0),
				"not_found": starlark.True,
			}), nil
		}
		return nil, fmt.Errorf("k8s.delete: %w", err)
	}

	if p.Wait && !dryRun {
		for {
			_, getErr := resClient.Get(ctx, p.Name, metav1.GetOptions{})
			if getErr != nil {
				if apierrors.IsNotFound(getErr) {
					break
				}
				return nil, fmt.Errorf("k8s.delete: wait: %w", getErr)
			}
			timer := time.NewTimer(deletePollInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, fmt.Errorf("k8s.delete: timed out waiting for %s %q deletion: %w", p.Kind, p.Name, ctx.Err())
			case <-timer.C:
			}
		}
	}

	return newK8sStruct(starlark.StringDict{
		"deleted":   starlark.True,
		"count":     starlark.MakeInt(1),
		"not_found": starlark.False,
	}), nil
}

// isManagedByFieldManager returns true if metadata.managedFields contains an entry with the given fieldManager.
func isManagedByFieldManager(item *unstructured.Unstructured, fieldManager string) bool {
	mfList, ok, _ := unstructured.NestedSlice(item.Object, "metadata", "managedFields")
	if !ok || len(mfList) == 0 {
		return false
	}
	for _, mf := range mfList {
		if m, ok := mf.(map[string]any); ok {
			if mgr, ok := m["manager"].(string); ok && mgr == fieldManager {
				return true
			}
		}
	}
	return false
}
