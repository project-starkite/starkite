package k8s

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// rollout manages deployment rollouts.
// Signature: k8s.rollout(kind, name, action="status", namespace="", revision=0, timeout="")
func (c *K8sClient) rollout(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Kind      string `name:"kind" position:"0" required:"true"`
		Name      string `name:"name" position:"1" required:"true"`
		Action    string `name:"action"`
		Namespace string `name:"namespace"`
		Revision  int    `name:"revision"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if p.Action == "" {
		p.Action = "status"
	}
	switch p.Action {
	case "status":
		if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
			return nil, err
		}
	default:
		if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
			return nil, err
		}
	}

	ns := c.effectiveNamespace(p.Namespace)

	gvr, _, err := c.resolver.Resolve(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.rollout: %w", err)
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.rollout: %w", err)
	}
	defer cancel()

	patchOpts := metav1.PatchOptions{}
	if c.isDryRun(false) {
		patchOpts.DryRun = []string{metav1.DryRunAll}
	}

	switch p.Action {
	case "status":
		obj, err := c.dynClient.Resource(gvr).Namespace(ns).Get(ctx, p.Name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("k8s.rollout: %w", err)
		}
		return rolloutStatusFromObj(obj)

	case "restart":
		patchObj := map[string]any{
			"spec": map[string]any{
				"template": map[string]any{
					"metadata": map[string]any{
						"annotations": map[string]any{
							"kubectl.kubernetes.io/restartedAt": time.Now().Format(time.RFC3339),
						},
					},
				},
			},
		}
		patchBytes, _ := json.Marshal(patchObj)
		patched, err := c.dynClient.Resource(gvr).Namespace(ns).Patch(ctx, p.Name, types.MergePatchType, patchBytes, patchOpts)
		if err != nil {
			return nil, fmt.Errorf("k8s.rollout restart: %w", err)
		}
		return unstructuredToDict(patched)

	case "pause":
		patchObj := map[string]any{
			"spec": map[string]any{"paused": true},
		}
		patchBytes, _ := json.Marshal(patchObj)
		patched, err := c.dynClient.Resource(gvr).Namespace(ns).Patch(ctx, p.Name, types.MergePatchType, patchBytes, patchOpts)
		if err != nil {
			return nil, fmt.Errorf("k8s.rollout pause: %w", err)
		}
		return unstructuredToDict(patched)

	case "resume":
		patchObj := map[string]any{
			"spec": map[string]any{"paused": false},
		}
		patchBytes, _ := json.Marshal(patchObj)
		patched, err := c.dynClient.Resource(gvr).Namespace(ns).Patch(ctx, p.Name, types.MergePatchType, patchBytes, patchOpts)
		if err != nil {
			return nil, fmt.Errorf("k8s.rollout resume: %w", err)
		}
		return unstructuredToDict(patched)

	default:
		return nil, fmt.Errorf("k8s.rollout: unknown action %q (use status, restart, pause, or resume)", p.Action)
	}
}

func rolloutStatusFromObj(obj *unstructuredObj) (starlark.Value, error) {
	replicas, _, _ := nestedField(obj.Object, "status", "replicas")
	ready, _, _ := nestedField(obj.Object, "status", "readyReplicas")
	updated, _, _ := nestedField(obj.Object, "status", "updatedReplicas")
	available, _, _ := nestedField(obj.Object, "status", "availableReplicas")
	genVal, genFound, _ := nestedField(obj.Object, "metadata", "generation")
	obsGenVal, obsGenFound, _ := nestedField(obj.Object, "status", "observedGeneration")
	specRepVal, specRepFound, _ := nestedField(obj.Object, "spec", "replicas")

	toInt := func(v any) int64 {
		switch n := v.(type) {
		case int64:
			return n
		case int32:
			return int64(n)
		case int:
			return int64(n)
		case float64:
			return int64(n)
		default:
			return 0
		}
	}

	repInt := toInt(replicas)
	readyInt := toInt(ready)
	updatedInt := toInt(updated)
	availInt := toInt(available)
	genInt := toInt(genVal)
	obsGenInt := toInt(obsGenVal)

	complete := repInt == readyInt && repInt == updatedInt && repInt == availInt
	if genFound && genInt > 0 && (!obsGenFound || obsGenInt < genInt) {
		complete = false
	}
	if specRepFound {
		desired := toInt(specRepVal)
		if updatedInt < desired || availInt < desired {
			complete = false
		}
	}

	return newK8sStruct(starlark.StringDict{
		"replicas":            starlark.MakeInt64(repInt),
		"ready":               starlark.MakeInt64(readyInt),
		"updated":             starlark.MakeInt64(updatedInt),
		"available":           starlark.MakeInt64(availInt),
		"generation":          starlark.MakeInt64(genInt),
		"observed_generation": starlark.MakeInt64(obsGenInt),
		"complete":            starlark.Bool(complete),
	}), nil
}

// setImage updates the container image on a workload.
// Signature: k8s.set_image(kind, name, container, image, namespace="", timeout="")
func (c *K8sClient) setImage(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Kind      string `name:"kind" position:"0" required:"true"`
		Name      string `name:"name" position:"1" required:"true"`
		Container string `name:"container" position:"2" required:"true"`
		Image     string `name:"image" position:"3" required:"true"`
		Namespace string `name:"namespace"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	gvr, _, err := c.resolver.Resolve(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.set_image: %w", err)
	}

	ns := c.effectiveNamespace(p.Namespace)

	// Strategic merge patch to update a specific container's image
	patchObj := map[string]any{
		"spec": map[string]any{
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{
							"name":  p.Container,
							"image": p.Image,
						},
					},
				},
			},
		},
	}
	patchBytes, _ := json.Marshal(patchObj)

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.set_image: %w", err)
	}
	defer cancel()

	patchOpts := metav1.PatchOptions{}
	if c.isDryRun(false) {
		patchOpts.DryRun = []string{metav1.DryRunAll}
	}

	patched, err := c.dynClient.Resource(gvr).Namespace(ns).Patch(ctx, p.Name, types.StrategicMergePatchType, patchBytes, patchOpts)
	if err != nil {
		return nil, fmt.Errorf("k8s.set_image: %w", err)
	}

	return unstructuredToDict(patched)
}

// setEnv updates environment variables on a workload.
// Signature: k8s.set_env(kind, name, env, namespace="", container="", timeout="")
func (c *K8sClient) setEnv(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	// env is *starlark.Dict at position 2 — extract before startype
	var envDict *starlark.Dict
	filteredKwargs := filterKwarg(kwargs, "env", &envDict)
	remaining := args
	if envDict == nil && len(args) > 2 {
		if d, ok, err := libkite.ValueToDict(args[2]); err != nil {
			return nil, fmt.Errorf("k8s.set_env: env: %w", err)
		} else if ok {
			envDict = d
		} else if args[2] != starlark.None {
			return nil, fmt.Errorf("k8s.set_env: env must be a dict or struct, got %s", args[2].Type())
		}
		remaining = args[:2]
	}

	var p struct {
		Kind      string `name:"kind" position:"0" required:"true"`
		Name      string `name:"name" position:"1" required:"true"`
		Namespace string `name:"namespace"`
		Container string `name:"container"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(remaining, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}
	if envDict == nil {
		return nil, fmt.Errorf("k8s.set_env: missing required argument: env")
	}

	gvr, _, err := c.resolver.Resolve(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.set_env: %w", err)
	}

	ns := c.effectiveNamespace(p.Namespace)

	var envVars []any
	for _, item := range envDict.Items() {
		k, _ := starlark.AsString(item[0])
		v, _ := starlark.AsString(item[1])
		envVars = append(envVars, map[string]any{"name": k, "value": v})
	}

	containerPatch := map[string]any{"env": envVars}
	if p.Container != "" {
		containerPatch["name"] = p.Container
	}

	patchObj := map[string]any{
		"spec": map[string]any{
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{containerPatch},
				},
			},
		},
	}
	patchBytes, _ := json.Marshal(patchObj)

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.set_env: %w", err)
	}
	defer cancel()

	patchOpts := metav1.PatchOptions{}
	if c.isDryRun(false) {
		patchOpts.DryRun = []string{metav1.DryRunAll}
	}

	patched, err := c.dynClient.Resource(gvr).Namespace(ns).Patch(ctx, p.Name, types.StrategicMergePatchType, patchBytes, patchOpts)
	if err != nil {
		return nil, fmt.Errorf("k8s.set_env: %w", err)
	}

	return unstructuredToDict(patched)
}

// setResources updates resource requests/limits on a workload.
// Signature: k8s.set_resources(kind, name, requests=None, limits=None, namespace="", container="", timeout="")
func (c *K8sClient) setResources(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	// requests and limits are *starlark.Dict — extract from kwargs before startype
	var requestsDict, limitsDict *starlark.Dict
	filteredKwargs := filterKwarg(kwargs, "requests", &requestsDict)
	filteredKwargs = filterKwarg(filteredKwargs, "limits", &limitsDict)

	var p struct {
		Kind      string `name:"kind" position:"0" required:"true"`
		Name      string `name:"name" position:"1" required:"true"`
		Namespace string `name:"namespace"`
		Container string `name:"container"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(args, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}

	gvr, _, err := c.resolver.Resolve(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.set_resources: %w", err)
	}

	ns := c.effectiveNamespace(p.Namespace)

	resources := map[string]any{}
	if requestsDict != nil {
		reqs := map[string]any{}
		for _, item := range requestsDict.Items() {
			k, _ := starlark.AsString(item[0])
			v, _ := starlark.AsString(item[1])
			reqs[k] = v
		}
		resources["requests"] = reqs
	}
	if limitsDict != nil {
		lims := map[string]any{}
		for _, item := range limitsDict.Items() {
			k, _ := starlark.AsString(item[0])
			v, _ := starlark.AsString(item[1])
			lims[k] = v
		}
		resources["limits"] = lims
	}

	containerPatch := map[string]any{"resources": resources}
	if p.Container != "" {
		containerPatch["name"] = p.Container
	}

	patchObj := map[string]any{
		"spec": map[string]any{
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{containerPatch},
				},
			},
		},
	}
	patchBytes, _ := json.Marshal(patchObj)

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.set_resources: %w", err)
	}
	defer cancel()

	patchOpts := metav1.PatchOptions{}
	if c.isDryRun(false) {
		patchOpts.DryRun = []string{metav1.DryRunAll}
	}

	patched, err := c.dynClient.Resource(gvr).Namespace(ns).Patch(ctx, p.Name, types.StrategicMergePatchType, patchBytes, patchOpts)
	if err != nil {
		return nil, fmt.Errorf("k8s.set_resources: %w", err)
	}

	return unstructuredToDict(patched)
}

// resize performs In-Place Pod Vertical Scaling on a running container (Kubernetes 1.27+, GA 1.35).
// Signature: k8s.resize(name, container, cpu=None, memory=None, requests=None, limits=None, namespace="", timeout="30s")
func (c *K8sClient) resize(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var requestsDict, limitsDict *starlark.Dict
	filteredKwargs := filterKwarg(kwargs, "requests", &requestsDict)
	filteredKwargs = filterKwarg(filteredKwargs, "limits", &limitsDict)

	var p struct {
		Name      string `name:"name" position:"0" required:"true"`
		Container string `name:"container" position:"1"`
		CPU       string `name:"cpu"`
		Memory    string `name:"memory"`
		Namespace string `name:"namespace"`
		Timeout   string `name:"timeout"`
	}
	p.Timeout = "30s"
	if err := startype.Args(args, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}

	if p.Container == "" {
		return nil, fmt.Errorf("k8s.resize: missing required argument: container")
	}

	ns := c.effectiveNamespace(p.Namespace)

	reqs := map[string]any{}
	lims := map[string]any{}

	if requestsDict != nil {
		for _, item := range requestsDict.Items() {
			k, _ := starlark.AsString(item[0])
			v, _ := starlark.AsString(item[1])
			reqs[k] = v
		}
	}
	if limitsDict != nil {
		for _, item := range limitsDict.Items() {
			k, _ := starlark.AsString(item[0])
			v, _ := starlark.AsString(item[1])
			lims[k] = v
		}
	}

	if p.CPU != "" {
		if _, ok := reqs["cpu"]; !ok {
			reqs["cpu"] = p.CPU
		}
		if _, ok := lims["cpu"]; !ok {
			lims["cpu"] = p.CPU
		}
	}
	if p.Memory != "" {
		if _, ok := reqs["memory"]; !ok {
			reqs["memory"] = p.Memory
		}
		if _, ok := lims["memory"]; !ok {
			lims["memory"] = p.Memory
		}
	}

	if len(reqs) == 0 && len(lims) == 0 {
		return nil, fmt.Errorf("k8s.resize: at least one resource request or limit must be specified (cpu, memory, requests, limits)")
	}

	resMap := map[string]any{}
	if len(reqs) > 0 {
		resMap["requests"] = reqs
	}
	if len(lims) > 0 {
		resMap["limits"] = lims
	}

	patchObj := map[string]any{
		"spec": map[string]any{
			"containers": []any{
				map[string]any{
					"name":      p.Container,
					"resources": resMap,
				},
			},
		},
	}
	patchBytes, err := json.Marshal(patchObj)
	if err != nil {
		return nil, fmt.Errorf("k8s.resize: marshal patch: %w", err)
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.resize: %w", err)
	}
	defer cancel()

	podGVR, _, err := c.resolver.Resolve("pod")
	if err != nil {
		return nil, fmt.Errorf("k8s.resize: %w", err)
	}

	patchOpts := metav1.PatchOptions{}
	if c.isDryRun(false) {
		patchOpts.DryRun = []string{metav1.DryRunAll}
	}

	// Try with the "resize" subresource first (Kubernetes 1.27+ GA 1.35 InPlacePodVerticalScaling)
	patched, patchErr := c.dynClient.Resource(podGVR).Namespace(ns).Patch(ctx, p.Name, types.StrategicMergePatchType, patchBytes, patchOpts, "resize")
	if patchErr != nil {
		// Fallback to direct pod patch if subresource fails
		var fallbackErr error
		patched, fallbackErr = c.dynClient.Resource(podGVR).Namespace(ns).Patch(ctx, p.Name, types.StrategicMergePatchType, patchBytes, patchOpts)
		if fallbackErr != nil {
			return nil, fmt.Errorf("k8s.resize: %w", patchErr)
		}
	}

	return unstructuredToDict(patched)
}
