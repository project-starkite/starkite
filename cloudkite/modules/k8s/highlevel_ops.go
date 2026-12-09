package k8s

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

var rolloutPollInterval = 500 * time.Millisecond

type rolloutRevisionInfo struct {
	revision          int64
	creationTimestamp string
	images            []string
	changeCause       string
	template          map[string]any
	current           bool
}

// rollout manages deployment, statefulset, and daemonset rollouts.
// Signature: k8s.rollout(kind, name, action="status", namespace="", revision=0, wait=False, timeout="")
func (c *K8sClient) rollout(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Kind      string `name:"kind" position:"0" required:"true"`
		Name      string `name:"name" position:"1" required:"true"`
		Action    string `name:"action"`
		Namespace string `name:"namespace"`
		Revision  int    `name:"revision"`
		Wait      bool   `name:"wait"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if p.Action == "" {
		p.Action = "status"
	}
	switch p.Action {
	case "status", "history":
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

	dryRun := c.isDryRun(false)
	patchOpts := metav1.PatchOptions{}
	if dryRun {
		patchOpts.DryRun = []string{metav1.DryRunAll}
	}

	switch p.Action {
	case "status":
		if p.Wait {
			if _, waitErr := c.waitForRolloutComplete(ctx, gvr, ns, p.Name); waitErr != nil {
				return nil, fmt.Errorf("k8s.rollout status: %w", waitErr)
			}
		}
		obj, err := c.dynClient.Resource(gvr).Namespace(ns).Get(ctx, p.Name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("k8s.rollout: %w", err)
		}
		return rolloutStatusFromObj(obj)

	case "history":
		if p.Wait {
			return nil, fmt.Errorf("k8s.rollout history: wait=True is not supported for action \"history\"")
		}
		targetObj, err := c.dynClient.Resource(gvr).Namespace(ns).Get(ctx, p.Name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("k8s.rollout history: %w", err)
		}
		revs, err := c.collectRolloutHistory(ctx, gvr.Resource, ns, targetObj)
		if err != nil {
			return nil, fmt.Errorf("k8s.rollout history: %w", err)
		}
		if p.Revision > 0 {
			var filtered []rolloutRevisionInfo
			for _, r := range revs {
				if r.revision == int64(p.Revision) {
					filtered = append(filtered, r)
				}
			}
			if len(filtered) == 0 {
				return nil, fmt.Errorf("k8s.rollout history: revision %d not found for %s %q", p.Revision, gvr.Resource, p.Name)
			}
			revs = filtered
		}
		out := make([]starlark.Value, 0, len(revs))
		for _, r := range revs {
			out = append(out, newK8sStruct(starlark.StringDict{
				"revision":           starlark.MakeInt64(r.revision),
				"creation_timestamp": starlark.String(r.creationTimestamp),
				"images":             stringListValue(r.images),
				"change_cause":       starlark.String(r.changeCause),
				"current":            starlark.Bool(r.current),
			}))
		}
		return starlark.NewList(out), nil

	case "undo":
		targetObj, err := c.dynClient.Resource(gvr).Namespace(ns).Get(ctx, p.Name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("k8s.rollout undo: %w", err)
		}
		revs, err := c.collectRolloutHistory(ctx, gvr.Resource, ns, targetObj)
		if err != nil {
			return nil, fmt.Errorf("k8s.rollout undo: %w", err)
		}
		var chosen *rolloutRevisionInfo
		if p.Revision > 0 {
			for i := range revs {
				if revs[i].revision == int64(p.Revision) {
					chosen = &revs[i]
					break
				}
			}
			if chosen == nil {
				return nil, fmt.Errorf("k8s.rollout undo: revision %d not found for %s %q", p.Revision, gvr.Resource, p.Name)
			}
		} else {
			if len(revs) < 2 {
				return nil, fmt.Errorf("k8s.rollout undo: no previous revision available for %s %q", gvr.Resource, p.Name)
			}
			chosen = &revs[len(revs)-2]
		}
		if chosen.template == nil {
			return nil, fmt.Errorf("k8s.rollout undo: revision %d has no pod template to restore", chosen.revision)
		}

		patchObj := map[string]any{
			"spec": map[string]any{
				"template": runtime.DeepCopyJSON(chosen.template),
			},
		}
		if chosen.changeCause != "" {
			patchObj["metadata"] = map[string]any{
				"annotations": map[string]any{
					"kubernetes.io/change-cause": chosen.changeCause,
				},
			}
		}
		patchBytes, _ := json.Marshal(patchObj)
		patched, err := c.dynClient.Resource(gvr).Namespace(ns).Patch(ctx, p.Name, types.MergePatchType, patchBytes, patchOpts)
		if err != nil {
			return nil, fmt.Errorf("k8s.rollout undo: %w", err)
		}
		if p.Wait && !dryRun {
			patched, err = c.waitForRolloutComplete(ctx, gvr, ns, p.Name)
			if err != nil {
				return nil, fmt.Errorf("k8s.rollout undo: %w", err)
			}
		}
		return unstructuredToDict(patched)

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
		if p.Wait && !dryRun {
			patched, err = c.waitForRolloutComplete(ctx, gvr, ns, p.Name)
			if err != nil {
				return nil, fmt.Errorf("k8s.rollout restart: %w", err)
			}
		}
		return unstructuredToDict(patched)

	case "pause":
		if p.Wait {
			return nil, fmt.Errorf("k8s.rollout pause: wait=True is not supported for action \"pause\"")
		}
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
		if p.Wait && !dryRun {
			patched, err = c.waitForRolloutComplete(ctx, gvr, ns, p.Name)
			if err != nil {
				return nil, fmt.Errorf("k8s.rollout resume: %w", err)
			}
		}
		return unstructuredToDict(patched)

	default:
		return nil, fmt.Errorf("k8s.rollout: unknown action %q (use status, history, undo, restart, pause, or resume)", p.Action)
	}
}

func (c *K8sClient) waitForRolloutComplete(ctx context.Context, gvr schema.GroupVersionResource, ns, name string) (*unstructuredObj, error) {
	for {
		obj, err := c.dynClient.Resource(gvr).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		if _, _, _, _, _, _, complete := computeRolloutStatus(obj); complete {
			return obj, nil
		}
		timer := time.NewTimer(rolloutPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, fmt.Errorf("timed out waiting for rollout completion: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

func (c *K8sClient) collectRolloutHistory(ctx context.Context, resourceKind, ns string, targetObj *unstructuredObj) ([]rolloutRevisionInfo, error) {
	targetUID := string(targetObj.GetUID())
	targetName := targetObj.GetName()
	targetKind := targetObj.GetKind()

	var listOpts metav1.ListOptions
	if matchLabels, ok, _ := nestedField(targetObj.Object, "spec", "selector", "matchLabels"); ok {
		if mlMap, ok := matchLabels.(map[string]any); ok && len(mlMap) > 0 {
			set := labels.Set{}
			for k, v := range mlMap {
				if s, ok := v.(string); ok {
					set[k] = s
				}
			}
			if len(set) > 0 {
				listOpts.LabelSelector = set.AsSelector().String()
			}
		}
	}

	var revs []rolloutRevisionInfo
	switch resourceKind {
	case "deployments":
		rsGVR, _, _ := c.resolver.Resolve("replicaset")
		rsList, err := c.dynClient.Resource(rsGVR).Namespace(ns).List(ctx, listOpts)
		if err != nil {
			return nil, err
		}
		currentRev := int64(-1)
		if annRev, ok := targetObj.GetAnnotations()["deployment.kubernetes.io/revision"]; ok {
			if parsed, pErr := strconv.ParseInt(strings.TrimSpace(annRev), 10, 64); pErr == nil {
				currentRev = parsed
			}
		}
		for i := range rsList.Items {
			rs := &rsList.Items[i]
			if !matchesWorkloadOwner(rs, targetUID, targetName, targetKind, listOpts.LabelSelector != "") {
				continue
			}
			anns := rs.GetAnnotations()
			revStr := ""
			if anns != nil {
				revStr = anns["deployment.kubernetes.io/revision"]
			}
			revNum, pErr := strconv.ParseInt(strings.TrimSpace(revStr), 10, 64)
			if pErr != nil {
				continue
			}
			tmpl, _ := nestedMap(rs.Object, "spec", "template")
			ts, _, _ := unstructuredNestedString(rs.Object, "metadata", "creationTimestamp")
			revs = append(revs, rolloutRevisionInfo{
				revision:          revNum,
				creationTimestamp: ts,
				images:            extractContainerImagesFromTemplate(tmpl),
				changeCause:       anns["kubernetes.io/change-cause"],
				template:          tmpl,
				current:           currentRev >= 0 && revNum == currentRev,
			})
		}

	case "statefulsets", "daemonsets":
		crGVR, _, _ := c.resolver.Resolve("controllerrevision")
		crList, err := c.dynClient.Resource(crGVR).Namespace(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, err
		}
		for i := range crList.Items {
			cr := &crList.Items[i]
			if !matchesWorkloadOwner(cr, targetUID, targetName, targetKind, listOpts.LabelSelector != "") {
				continue
			}
			revVal, found, _ := nestedField(cr.Object, "revision")
			if !found {
				continue
			}
			revNum := rolloutToInt64(revVal)
			tmpl, ok := nestedMap(cr.Object, "data", "spec", "template")
			if !ok {
				tmpl, _ = nestedMap(cr.Object, "spec", "template")
			}
			anns := cr.GetAnnotations()
			ts, _, _ := unstructuredNestedString(cr.Object, "metadata", "creationTimestamp")
			revs = append(revs, rolloutRevisionInfo{
				revision:          revNum,
				creationTimestamp: ts,
				images:            extractContainerImagesFromTemplate(tmpl),
				changeCause:       anns["kubernetes.io/change-cause"],
				template:          tmpl,
			})
		}

	default:
		return nil, fmt.Errorf("history/undo is supported for Deployment, StatefulSet, and DaemonSet (got %s)", resourceKind)
	}

	slices.SortFunc(revs, func(a, b rolloutRevisionInfo) int {
		if a.revision < b.revision {
			return -1
		}
		if a.revision > b.revision {
			return 1
		}
		return 0
	})

	if len(revs) > 0 {
		hasCurrent := false
		for _, r := range revs {
			if r.current {
				hasCurrent = true
				break
			}
		}
		if !hasCurrent {
			revs[len(revs)-1].current = true
		}
	}
	return revs, nil
}

func matchesWorkloadOwner(child *unstructuredObj, parentUID, parentName, parentKind string, matchedBySelector bool) bool {
	refs := child.GetOwnerReferences()
	if len(refs) == 0 {
		return matchedBySelector
	}
	for _, ref := range refs {
		if parentUID != "" && string(ref.UID) == parentUID {
			return true
		}
		if ref.Name == parentName && (parentKind == "" || strings.EqualFold(ref.Kind, parentKind)) {
			return true
		}
	}
	return false
}

func nestedMap(obj map[string]any, fields ...string) (map[string]any, bool) {
	v, found, err := nestedField(obj, fields...)
	if err != nil || !found {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok
}

func extractContainerImagesFromTemplate(tmpl map[string]any) []string {
	if tmpl == nil {
		return nil
	}
	var images []string
	for _, section := range []string{"containers", "initContainers"} {
		list, ok, _ := unstructuredNestedSlice(tmpl, "spec", section)
		if !ok {
			continue
		}
		for _, item := range list {
			cm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if img, _ := cm["image"].(string); img != "" {
				images = append(images, img)
			}
		}
	}
	return images
}

func rolloutToInt64(v any) int64 {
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

func computeRolloutStatus(obj *unstructuredObj) (repInt, readyInt, updatedInt, availInt, genInt, obsGenInt int64, complete bool) {
	genVal, genFound, _ := nestedField(obj.Object, "metadata", "generation")
	obsGenVal, obsGenFound, _ := nestedField(obj.Object, "status", "observedGeneration")
	genInt = rolloutToInt64(genVal)
	obsGenInt = rolloutToInt64(obsGenVal)

	if strings.EqualFold(obj.GetKind(), "DaemonSet") {
		desiredVal, _, _ := nestedField(obj.Object, "status", "desiredNumberScheduled")
		readyVal, _, _ := nestedField(obj.Object, "status", "numberReady")
		updatedVal, _, _ := nestedField(obj.Object, "status", "updatedNumberScheduled")
		availVal, _, _ := nestedField(obj.Object, "status", "numberAvailable")
		repInt = rolloutToInt64(desiredVal)
		readyInt = rolloutToInt64(readyVal)
		updatedInt = rolloutToInt64(updatedVal)
		availInt = rolloutToInt64(availVal)
		complete = repInt == readyInt && repInt == updatedInt && repInt == availInt
		if genFound && genInt > 0 && (!obsGenFound || obsGenInt < genInt) {
			complete = false
		}
		return
	}

	replicas, _, _ := nestedField(obj.Object, "status", "replicas")
	ready, _, _ := nestedField(obj.Object, "status", "readyReplicas")
	updated, _, _ := nestedField(obj.Object, "status", "updatedReplicas")
	available, availFound, _ := nestedField(obj.Object, "status", "availableReplicas")
	if !availFound && strings.EqualFold(obj.GetKind(), "StatefulSet") {
		available = ready
	}
	specRepVal, specRepFound, _ := nestedField(obj.Object, "spec", "replicas")

	repInt = rolloutToInt64(replicas)
	readyInt = rolloutToInt64(ready)
	updatedInt = rolloutToInt64(updated)
	availInt = rolloutToInt64(available)

	complete = repInt == readyInt && repInt == updatedInt && repInt == availInt
	if genFound && genInt > 0 && (!obsGenFound || obsGenInt < genInt) {
		complete = false
	}
	if specRepFound {
		desired := rolloutToInt64(specRepVal)
		if updatedInt < desired || availInt < desired {
			complete = false
		}
	}
	return
}

func rolloutStatusFromObj(obj *unstructuredObj) (starlark.Value, error) {
	repInt, readyInt, updatedInt, availInt, genInt, obsGenInt, complete := computeRolloutStatus(obj)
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

	keys := make([]string, 0, envDict.Len())
	kvMap := make(map[string]string, envDict.Len())
	for _, item := range envDict.Items() {
		k, _ := starlark.AsString(item[0])
		v, _ := starlark.AsString(item[1])
		keys = append(keys, k)
		kvMap[k] = v
	}
	slices.Sort(keys)
	envVars := make([]any, 0, len(keys))
	for _, k := range keys {
		envVars = append(envVars, map[string]any{"name": k, "value": kvMap[k]})
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.set_env: %w", err)
	}
	defer cancel()

	containerNames, isPod, isCronJob, err := c.resolveWorkloadContainerNames(ctx, gvr, ns, p.Name, p.Container)
	if err != nil {
		return nil, fmt.Errorf("k8s.set_env: %w", err)
	}

	containerPatches := make([]any, 0, len(containerNames))
	for _, cName := range containerNames {
		containerPatches = append(containerPatches, map[string]any{
			"name": cName,
			"env":  envVars,
		})
	}
	patchBytes, _ := json.Marshal(buildWorkloadContainersPatch(isPod, isCronJob, containerPatches))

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

func (c *K8sClient) resolveWorkloadContainerNames(ctx context.Context, gvr schema.GroupVersionResource, ns, name, requested string) (names []string, isPod bool, isCronJob bool, err error) {
	isPod = gvr.Resource == "pods"
	isCronJob = gvr.Resource == "cronjobs"
	if requested != "" {
		return []string{requested}, isPod, isCronJob, nil
	}

	obj, getErr := c.dynClient.Resource(gvr).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
	if getErr != nil {
		return nil, isPod, isCronJob, fmt.Errorf("resolve container names for %s %q: %w", gvr.Resource, name, getErr)
	}

	var path []string
	switch {
	case isPod:
		path = []string{"spec", "containers"}
	case isCronJob:
		path = []string{"spec", "jobTemplate", "spec", "template", "spec", "containers"}
	default:
		path = []string{"spec", "template", "spec", "containers"}
	}

	rawContainers, ok, _ := unstructuredNestedSlice(obj.Object, path...)
	if ok {
		for _, item := range rawContainers {
			cm, isMap := item.(map[string]any)
			if !isMap {
				continue
			}
			if cName, _ := cm["name"].(string); cName != "" {
				names = append(names, cName)
			}
		}
	}
	if len(names) == 0 {
		return nil, isPod, isCronJob, fmt.Errorf("no containers found in %s %q", gvr.Resource, name)
	}
	return names, isPod, isCronJob, nil
}

func buildWorkloadContainersPatch(isPod, isCronJob bool, containerPatches []any) map[string]any {
	podSpec := map[string]any{"containers": containerPatches}
	if isPod {
		return map[string]any{"spec": podSpec}
	}
	tplSpec := map[string]any{"spec": podSpec}
	if isCronJob {
		return map[string]any{
			"spec": map[string]any{
				"jobTemplate": map[string]any{
					"spec": map[string]any{
						"template": tplSpec,
					},
				},
			},
		}
	}
	return map[string]any{
		"spec": map[string]any{
			"template": tplSpec,
		},
	}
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

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.set_resources: %w", err)
	}
	defer cancel()

	containerNames, isPod, isCronJob, err := c.resolveWorkloadContainerNames(ctx, gvr, ns, p.Name, p.Container)
	if err != nil {
		return nil, fmt.Errorf("k8s.set_resources: %w", err)
	}

	containerPatches := make([]any, 0, len(containerNames))
	for _, cName := range containerNames {
		containerPatches = append(containerPatches, map[string]any{
			"name":      cName,
			"resources": resources,
		})
	}
	patchBytes, _ := json.Marshal(buildWorkloadContainersPatch(isPod, isCronJob, containerPatches))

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
