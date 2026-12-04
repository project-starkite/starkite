package k8s

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestDiff_LiveDrift(t *testing.T) {
	deployGVR := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	scheme := runtime.NewScheme()
	fakeClient := setupControlFakeClient(scheme, map[schema.GroupVersionResource]string{
		deployGVR: "DeploymentList",
	})
	ctx := t.Context()

	// Initial live deployment in cluster (replicas=1, image="nginx:1.26")
	liveObj := &unstructuredObj{
		Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]any{
				"name":      "web",
				"namespace": "default",
			},
			"spec": map[string]any{
				"replicas": int64(1),
				"template": map[string]any{
					"spec": map[string]any{
						"containers": []any{
							map[string]any{
								"name":  "web",
								"image": "nginx:1.26",
							},
						},
					},
				},
			},
		},
	}
	if _, err := fakeClient.Resource(deployGVR).Namespace("default").Create(ctx, liveObj, metav1.CreateOptions{}); err != nil {
		t.Fatalf("failed to seed live deployment: %v", err)
	}

	resolver := NewResolver(nil)
	kClient := &K8sClient{
		dynClient: fakeClient,
		resolver:  resolver,
		namespace: "default",
	}

	thread := &starlark.Thread{Name: "test-thread"}

	// Manifest with desired changes: replicas=3, image="nginx:1.27"
	desiredManifest := `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: default
spec:
  replicas: 3
  template:
    spec:
      containers:
        - name: web
          image: nginx:1.27
`
	args := starlark.Tuple{starlark.String(desiredManifest)}
	res, err := kClient.diff(thread, nil, args, nil)
	if err != nil {
		t.Fatalf("diff error: %v", err)
	}

	report, ok := res.(*starlarkstruct.Struct)
	if !ok {
		t.Fatalf("expected *starlarkstruct.Struct, got %T", res)
	}

	hasDriftVal, err := report.Attr("has_drift")
	if err != nil || hasDriftVal != starlark.True {
		t.Errorf("expected has_drift=true, got %v (err=%v)", hasDriftVal, err)
	}

	diffVal, err := report.Attr("diff")
	diffText := ""
	if s, ok := diffVal.(starlark.String); ok {
		diffText = string(s)
	}
	if err != nil || diffText == "" {
		t.Errorf("expected non-empty diff string, got %v (err=%v)", diffVal, err)
	}
	if !strings.Contains(diffText, "--- live") || !strings.Contains(diffText, "+++ applied") {
		t.Errorf("diff string missing headers:\n%s", diffText)
	}
}

func TestDiff_NewResource(t *testing.T) {
	deployGVR := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	scheme := runtime.NewScheme()
	fakeClient := setupControlFakeClient(scheme, map[schema.GroupVersionResource]string{
		deployGVR: "DeploymentList",
	})

	resolver := NewResolver(nil)
	kClient := &K8sClient{
		dynClient: fakeClient,
		resolver:  resolver,
		namespace: "default",
	}

	thread := &starlark.Thread{Name: "test-thread"}

	desiredManifest := `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: new-service
  namespace: default
spec:
  replicas: 2
`
	args := starlark.Tuple{starlark.String(desiredManifest)}
	res, err := kClient.diff(thread, nil, args, nil)
	if err != nil {
		t.Fatalf("diff error: %v", err)
	}

	report, ok := res.(*starlarkstruct.Struct)
	if !ok {
		t.Fatalf("expected *starlarkstruct.Struct, got %T", res)
	}

	hasDriftVal, err := report.Attr("has_drift")
	if err != nil || hasDriftVal != starlark.True {
		t.Errorf("expected has_drift=true for new resource, got %v (err=%v)", hasDriftVal, err)
	}

	liveVal, err := report.Attr("live")
	if err != nil || liveVal != starlark.None {
		t.Errorf("expected live=None for new resource, got %v (err=%v)", liveVal, err)
	}
}

func TestApply_Prune(t *testing.T) {
	deployGVR := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	scheme := runtime.NewScheme()
	fakeClient := setupControlFakeClient(scheme, map[schema.GroupVersionResource]string{
		deployGVR: "DeploymentList",
	})
	ctx := t.Context()

	// 1. Seed old deployment that should be pruned (managed by starkite, matching label)
	oldDeploy := &unstructuredObj{
		Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]any{
				"name":      "old-service",
				"namespace": "default",
				"labels": map[string]any{
					"app": "my-stack",
				},
				"managedFields": []any{
					map[string]any{
						"manager": "starkite",
					},
				},
			},
			"spec": map[string]any{
				"replicas": int64(1),
			},
		},
	}
	if _, err := fakeClient.Resource(deployGVR).Namespace("default").Create(ctx, oldDeploy, metav1.CreateOptions{}); err != nil {
		t.Fatalf("failed to seed old deploy: %v", err)
	}

	// 2. Seed unmanaged deployment with same label (managed by someone-else, should NOT be pruned)
	otherDeploy := &unstructuredObj{
		Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]any{
				"name":      "other-service",
				"namespace": "default",
				"labels": map[string]any{
					"app": "my-stack",
				},
				"managedFields": []any{
					map[string]any{
						"manager": "other-manager",
					},
				},
			},
			"spec": map[string]any{
				"replicas": int64(1),
			},
		},
	}
	if _, err := fakeClient.Resource(deployGVR).Namespace("default").Create(ctx, otherDeploy, metav1.CreateOptions{}); err != nil {
		t.Fatalf("failed to seed other deploy: %v", err)
	}

	resolver := NewResolver(nil)
	kClient := &K8sClient{
		dynClient: fakeClient,
		resolver:  resolver,
		namespace: "default",
	}

	thread := &starlark.Thread{Name: "test-thread"}

	// Apply manifest with ONLY kept-service (old-service is omitted)
	newManifest := `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: kept-service
  namespace: default
  labels:
    app: my-stack
spec:
  replicas: 2
`
	args := starlark.Tuple{starlark.String(newManifest)}
	labelsDict := starlark.NewDict(1)
	_ = labelsDict.SetKey(starlark.String("app"), starlark.String("my-stack"))
	kwargs := []starlark.Tuple{
		{starlark.String("prune"), starlark.Bool(true)},
		{starlark.String("prune_labels"), labelsDict},
	}

	_, err := kClient.apply(thread, nil, args, kwargs)
	if err != nil {
		t.Fatalf("apply with prune failed: %v", err)
	}

	// Verify old-service is deleted
	_, err = fakeClient.Resource(deployGVR).Namespace("default").Get(ctx, "old-service", metav1.GetOptions{})
	if err == nil {
		t.Errorf("expected old-service to be pruned/deleted, but it still exists")
	}

	// Verify other-service is NOT deleted (different field manager)
	_, err = fakeClient.Resource(deployGVR).Namespace("default").Get(ctx, "other-service", metav1.GetOptions{})
	if err != nil {
		t.Errorf("expected other-service to remain, got err: %v", err)
	}

	// Verify kept-service exists
	_, err = fakeClient.Resource(deployGVR).Namespace("default").Get(ctx, "kept-service", metav1.GetOptions{})
	if err != nil {
		t.Errorf("expected kept-service to exist, got err: %v", err)
	}
}

func TestDiff_ZeroDriftShortCircuitSortedFieldsAndUnifiedDiff(t *testing.T) {
	deployGVR := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	scheme := runtime.NewScheme()
	fakeClient := setupControlFakeClient(scheme, map[schema.GroupVersionResource]string{
		deployGVR: "DeploymentList",
	})
	ctx := t.Context()

	liveObj := &unstructuredObj{
		Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]any{
				"name":            "same",
				"namespace":       "default",
				"resourceVersion": "42",
				"generation":      int64(3),
				"managedFields":   []any{map[string]any{"manager": "starkite"}},
			},
			"spec": map[string]any{
				"replicas": int64(2),
			},
		},
	}
	if _, err := fakeClient.Resource(deployGVR).Namespace("default").Create(ctx, liveObj, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	kClient := &K8sClient{
		dynClient: fakeClient,
		resolver:  NewResolver(nil),
		namespace: "default",
	}
	thread := &starlark.Thread{Name: "diff-zero"}

	unchangedManifest := `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: same
  namespace: default
spec:
  replicas: 2
`
	res, err := kClient.diff(thread, nil, starlark.Tuple{starlark.String(unchangedManifest)}, nil)
	if err != nil {
		t.Fatalf("diff error: %v", err)
	}
	st := res.(*starlarkstruct.Struct)
	if hasDrift, _ := st.Attr("has_drift"); hasDrift != starlark.False {
		t.Fatalf("expected has_drift=False on 0-drift object, got %v", hasDrift)
	}
	if diffTxt, _ := st.Attr("diff"); diffTxt != starlark.String("") {
		t.Fatalf("expected empty diff on 0-drift object, got %v", diffTxt)
	}

	// Multi-field drift paths must be deterministically sorted.
	a := map[string]any{
		"spec": map[string]any{"zeta": 1, "alpha": 2, "mid": map[string]any{"b": 1, "a": 2}},
	}
	b := map[string]any{
		"spec": map[string]any{"zeta": 9, "alpha": 8, "mid": map[string]any{"b": 9, "a": 8}},
	}
	drifted := findDriftedFields("", a, b)
	if !slices.IsSorted(drifted) || len(drifted) != 4 {
		t.Fatalf("expected 4 sorted drifted fields, got %v", drifted)
	}

	// Verify O(N) formatUnifiedDiff handles large outputs and duplicate lines accurately.
	var oldSB, newSB strings.Builder
	for i := range 500 {
		fmt.Fprintf(&oldSB, "item: common\nline-%d\n", i)
		fmt.Fprintf(&newSB, "item: common\nline-%d-updated\n", i)
	}
	ud := formatUnifiedDiff(oldSB.String(), newSB.String())
	if !strings.Contains(ud, "  item: common\n+ line-0-updated\n- line-0\n") || !strings.Contains(ud, "+ line-499-updated\n- line-499\n") {
		t.Fatalf("unexpected unified diff output head:\n%s", ud[:min(200, len(ud))])
	}
}
