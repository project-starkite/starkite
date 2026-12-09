package k8s

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// patch applies a patch to a Kubernetes resource.
// Signature: k8s.patch(kind, name, patch, namespace="", type="merge", timeout="")
func (c *K8sClient) patch(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	// patch is starlark.Value at position 2 — extract before startype
	var patchData starlark.Value
	filteredKwargs := filterKwargValue(kwargs, "patch", &patchData)
	remaining := args
	if patchData == nil && len(args) > 2 {
		patchData = args[2]
		remaining = args[:2]
	}

	var p struct {
		Kind      string `name:"kind" position:"0" required:"true"`
		Name      string `name:"name" position:"1" required:"true"`
		Namespace string `name:"namespace"`
		Type      string `name:"type"`
		DryRun    bool   `name:"dry_run"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(remaining, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}
	if patchData == nil {
		return nil, fmt.Errorf("k8s.patch: missing required argument: patch")
	}

	gvr, namespaced, err := c.resolver.Resolve(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.patch: %w", err)
	}

	ns := c.effectiveNamespace(p.Namespace)

	// Convert patch to JSON
	var patchBytes []byte
	if s, ok := patchData.(starlark.String); ok {
		patchBytes = []byte(string(s))
	} else if m, ok, err := libkite.ValueToMap(patchData); err != nil {
		return nil, fmt.Errorf("k8s.patch: %w", err)
	} else if ok {
		patchBytes, err = json.Marshal(m)
		if err != nil {
			return nil, fmt.Errorf("k8s.patch: marshal: %w", err)
		}
	} else {
		return nil, fmt.Errorf("k8s.patch: patch must be dict, struct, or JSON string, got %s", patchData.Type())
	}

	// Map patch type string to k8s type
	var pt types.PatchType
	switch strings.ToLower(p.Type) {
	case "strategic":
		pt = types.StrategicMergePatchType
	case "json":
		pt = types.JSONPatchType
	case "", "merge":
		pt = types.MergePatchType
	default:
		return nil, fmt.Errorf("k8s.patch: unknown patch type %q (use merge, strategic, or json)", p.Type)
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.patch: %w", err)
	}
	defer cancel()

	patchOpts := metav1.PatchOptions{}
	if c.isDryRun(p.DryRun) {
		patchOpts.DryRun = []string{metav1.DryRunAll}
	}

	patched, err := c.resourceClient(gvr, namespaced, ns).Patch(ctx, p.Name, pt, patchBytes, patchOpts)
	if err != nil {
		return nil, fmt.Errorf("k8s.patch: %w", err)
	}

	return unstructuredToDict(patched)
}

func (c *K8sClient) patchMetadata(thread *starlark.Thread, args starlark.Tuple, kwargs []starlark.Tuple, opName, fieldPlural, fieldSingular string) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	// fieldPlural is *starlark.Dict at position 2 — extract before startype
	var valuesDict *starlark.Dict
	filteredKwargs := filterKwarg(kwargs, fieldPlural, &valuesDict)
	remaining := args
	if valuesDict == nil && len(args) > 2 {
		if d, ok, err := libkite.ValueToDict(args[2]); err != nil {
			return nil, fmt.Errorf("%s: %s: %w", opName, fieldPlural, err)
		} else if ok {
			valuesDict = d
		} else if args[2] != starlark.None {
			return nil, fmt.Errorf("%s: %s must be a dict or struct, got %s", opName, fieldPlural, args[2].Type())
		}
		remaining = args[:2]
	}

	var p struct {
		Kind      string `name:"kind" position:"0" required:"true"`
		Name      string `name:"name" position:"1" required:"true"`
		Namespace string `name:"namespace"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(remaining, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}
	if valuesDict == nil {
		return nil, fmt.Errorf("%s: missing required argument: %s", opName, fieldPlural)
	}

	entries := make(map[string]any, valuesDict.Len())
	for _, item := range valuesDict.Items() {
		k, ok := starlark.AsString(item[0])
		if !ok {
			return nil, fmt.Errorf("%s: %s key must be string, got %s", opName, fieldSingular, item[0].Type())
		}
		if item[1] == starlark.None {
			entries[k] = nil
			continue
		}
		v, ok := starlark.AsString(item[1])
		if !ok {
			return nil, fmt.Errorf("%s: %s value must be string or None, got %s", opName, fieldSingular, item[1].Type())
		}
		entries[k] = v
	}

	patchObj := map[string]any{
		"metadata": map[string]any{
			fieldPlural: entries,
		},
	}
	patchBytes, err := json.Marshal(patchObj)
	if err != nil {
		return nil, fmt.Errorf("%s: marshal: %w", opName, err)
	}

	gvr, namespaced, err := c.resolver.Resolve(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", opName, err)
	}

	ns := c.effectiveNamespace(p.Namespace)

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", opName, err)
	}
	defer cancel()

	patchOpts := metav1.PatchOptions{}
	if c.isDryRun(false) {
		patchOpts.DryRun = []string{metav1.DryRunAll}
	}

	patched, err := c.resourceClient(gvr, namespaced, ns).Patch(ctx, p.Name, types.MergePatchType, patchBytes, patchOpts)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", opName, err)
	}

	return unstructuredToDict(patched)
}

// label sets labels on a Kubernetes resource.
// Signature: k8s.label(kind, name, labels, namespace="", timeout="")
func (c *K8sClient) label(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return c.patchMetadata(thread, args, kwargs, "k8s.label", "labels", "label")
}

// annotate sets annotations on a Kubernetes resource.
// Signature: k8s.annotate(kind, name, annotations, namespace="", timeout="")
func (c *K8sClient) annotate(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return c.patchMetadata(thread, args, kwargs, "k8s.annotate", "annotations", "annotation")
}

// version returns the Kubernetes server version.
// Signature: k8s.version(timeout="")
func (c *K8sClient) version(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	info, err := c.disc.ServerVersion()
	if err != nil {
		return nil, fmt.Errorf("k8s.version: %w", err)
	}

	return newK8sStruct(starlark.StringDict{
		"major":       starlark.String(info.Major),
		"minor":       starlark.String(info.Minor),
		"git_version": starlark.String(info.GitVersion),
		"platform":    starlark.String(info.Platform),
	}), nil
}

// apiResources returns available API resources on the server.
// Signature: k8s.api_resources(timeout="")
func (c *K8sClient) apiResources(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	lists, err := c.disc.ServerPreferredResources()
	if err != nil && lists == nil {
		return nil, fmt.Errorf("k8s.api_resources: %w", err)
	}

	var results []starlark.Value
	for _, list := range lists {
		for _, res := range list.APIResources {
			results = append(results, newK8sStruct(starlark.StringDict{
				"name":          starlark.String(res.Name),
				"kind":          starlark.String(res.Kind),
				"group_version": starlark.String(list.GroupVersion),
				"namespaced":    starlark.Bool(res.Namespaced),
				"verbs":         stringListValue(res.Verbs),
			}))
		}
	}

	return starlark.NewList(results), nil
}

// ============================================================================
// Owner reference injection
// ============================================================================

// injectOwnerRef adds an ownerReference to the object from the owner value.
func injectOwnerRef(obj *unstructuredObj, owner starlark.Value) error {
	var apiVersion, kind, name, uid string

	var m map[string]any
	if ko, ok := owner.(KubeObject); ok {
		var err error
		m, _, err = libkite.ValueToMap(ko.ToDict())
		if err != nil {
			return fmt.Errorf("owner conversion error: %w", err)
		}
	} else {
		var ok bool
		var err error
		m, ok, err = libkite.ValueToMap(owner)
		if err != nil {
			return fmt.Errorf("owner conversion error: %w", err)
		}
		if !ok {
			return fmt.Errorf("owner must be a dict, AttrDict, or struct, got %s", owner.Type())
		}
	}
	apiVersion, _ = m["apiVersion"].(string)
	kind, _ = m["kind"].(string)
	if meta, ok := m["metadata"].(map[string]any); ok {
		name, _ = meta["name"].(string)
		uid, _ = meta["uid"].(string)
	}

	if apiVersion == "" || kind == "" || name == "" || uid == "" {
		return fmt.Errorf("owner missing required fields (apiVersion=%q, kind=%q, name=%q, uid=%q)", apiVersion, kind, name, uid)
	}

	ref := map[string]any{
		"apiVersion":         apiVersion,
		"kind":               kind,
		"name":               name,
		"uid":                uid,
		"controller":         true,
		"blockOwnerDeletion": true,
	}

	metadata, ok := obj.Object["metadata"].(map[string]any)
	if !ok {
		metadata = make(map[string]any)
		obj.Object["metadata"] = metadata
	}
	refs, _ := metadata["ownerReferences"].([]any)
	metadata["ownerReferences"] = append(refs, ref)
	return nil
}

// ============================================================================
// Status subresource update
// ============================================================================

// updateStatus updates the status subresource of a Kubernetes resource.
// Signature: k8s.status(obj, status, namespace="", timeout="")
func (c *K8sClient) updateStatus(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var objValue, statusValue starlark.Value
	filteredKwargs := filterKwargValue(kwargs, "obj", &objValue)
	filteredKwargs = filterKwargValue(filteredKwargs, "status", &statusValue)
	remaining := args
	if objValue == nil && len(remaining) > 0 {
		objValue = remaining[0]
		remaining = remaining[1:]
	}
	if statusValue == nil && len(remaining) > 0 {
		statusValue = remaining[0]
		remaining = remaining[1:]
	}

	var p struct {
		Namespace string `name:"namespace"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(remaining, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}
	if objValue == nil || statusValue == nil {
		return nil, fmt.Errorf("k8s.status: requires obj and status arguments")
	}

	m, ok, err := libkite.ValueToMap(objValue)
	if err != nil {
		return nil, fmt.Errorf("k8s.status: obj: %w", err)
	}
	if !ok {
		return nil, fmt.Errorf("k8s.status: obj must be a dict, AttrDict, or struct, got %s", objValue.Type())
	}
	objAPIVer, _ := m["apiVersion"].(string)
	objKind, _ := m["kind"].(string)
	var objName, objNs string
	if meta, ok := m["metadata"].(map[string]any); ok {
		objName, _ = meta["name"].(string)
		objNs, _ = meta["namespace"].(string)
	}

	if objKind == "" || objName == "" {
		return nil, fmt.Errorf("k8s.status: obj missing kind or metadata.name")
	}
	if p.Namespace != "" {
		objNs = p.Namespace
	}
	objNs = c.effectiveNamespace(objNs)

	statusMap, ok, err := libkite.ValueToMap(statusValue)
	if err != nil {
		return nil, fmt.Errorf("k8s.status: %w", err)
	}
	if !ok {
		return nil, fmt.Errorf("k8s.status: status must be a dict, AttrDict, or struct, got %s", statusValue.Type())
	}

	gvr, namespaced, err := c.resolver.ResolveGVK(schema.FromAPIVersionAndKind(objAPIVer, objKind))
	if err != nil {
		return nil, fmt.Errorf("k8s.status: %w", err)
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.status: %w", err)
	}
	defer cancel()

	resClient := c.resourceClient(gvr, namespaced, objNs)
	current, err := resClient.Get(ctx, objName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("k8s.status: get %s %q: %w", objKind, objName, err)
	}

	currentStatus, _ := current.Object["status"].(map[string]any)
	if currentStatus == nil {
		currentStatus = make(map[string]any)
	}
	maps.Copy(currentStatus, statusMap)
	current.Object["status"] = currentStatus

	updateOpts := metav1.UpdateOptions{}
	if c.isDryRun(false) {
		updateOpts.DryRun = []string{metav1.DryRunAll}
	}

	updated, err := resClient.UpdateStatus(ctx, current, updateOpts)
	if err != nil {
		return nil, fmt.Errorf("k8s.status: update %s %q: %w", objKind, objName, err)
	}

	if act, ok := thread.Local(ActiveControllerKey).(ActiveController); ok && act != nil {
		uid := string(updated.GetUID())
		act.RecordSelfEcho(uid, updated.GetResourceVersion())
		act.MarkStatusWritten(uid)
	}

	return unstructuredToDict(updated)
}

func (c *K8sClient) listKindSimple(thread *starlark.Thread, opName, kind string, namespaced bool, ns, labels, timeout string) (starlark.Value, error) {
	gvr, _, err := c.resolver.Resolve(kind)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", opName, err)
	}

	opts := metav1.ListOptions{}
	if labels != "" {
		opts.LabelSelector = labels
	}

	ctx, cancel, err := c.contextWithTimeout(thread, timeout)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", opName, err)
	}
	defer cancel()

	list, err := c.listResourceClient(gvr, namespaced, ns).List(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", opName, err)
	}

	items := make([]starlark.Value, 0, len(list.Items))
	for i := range list.Items {
		dict, err := unstructuredToDict(&list.Items[i])
		if err != nil {
			return nil, fmt.Errorf("%s: item %d: %w", opName, i, err)
		}
		items = append(items, dict)
	}

	return starlark.NewList(items), nil
}

// claims retrieves a list of ResourceClaims (Dynamic Resource Allocation).
// Signature: k8s.claims(namespace="", all_namespaces=False, labels="", timeout="")
func (c *K8sClient) claims(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Namespace     string `name:"namespace"`
		AllNamespaces bool   `name:"all_namespaces"`
		Labels        string `name:"labels"`
		Timeout       string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	ns, err := c.resolveListNamespace("k8s.claims", p.Namespace, p.AllNamespaces)
	if err != nil {
		return nil, err
	}

	return c.listKindSimple(thread, "k8s.claims", "resourceclaims", true, ns, p.Labels, p.Timeout)
}

// pvcs retrieves a list of PersistentVolumeClaims.
// Signature: k8s.pvcs(namespace="", all_namespaces=False, labels="", timeout="")
func (c *K8sClient) pvcs(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Namespace     string `name:"namespace"`
		AllNamespaces bool   `name:"all_namespaces"`
		Labels        string `name:"labels"`
		Timeout       string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	ns, err := c.resolveListNamespace("k8s.pvcs", p.Namespace, p.AllNamespaces)
	if err != nil {
		return nil, err
	}

	return c.listKindSimple(thread, "k8s.pvcs", "persistentvolumeclaims", true, ns, p.Labels, p.Timeout)
}

// pvs retrieves a list of PersistentVolumes (cluster-scoped).
// Signature: k8s.pvs(labels="", timeout="")
func (c *K8sClient) pvs(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Labels  string `name:"labels"`
		Timeout string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	return c.listKindSimple(thread, "k8s.pvs", "persistentvolumes", false, "", p.Labels, p.Timeout)
}

// storageClasses retrieves a list of StorageClasses (cluster-scoped).
// Signature: k8s.storage_classes(labels="", timeout="")
func (c *K8sClient) storageClasses(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Labels  string `name:"labels"`
		Timeout string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	return c.listKindSimple(thread, "k8s.storage_classes", "storageclasses", false, "", p.Labels, p.Timeout)
}
