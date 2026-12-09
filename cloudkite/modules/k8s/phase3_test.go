package k8s

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/project-starkite/starkite/libkite"
)

func newPhase3DynamicClient(objects ...runtime.Object) *dynamicfake.FakeDynamicClient {
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Version: "v1", Resource: "pods"}:                                     "PodList",
		{Version: "v1", Resource: "nodes"}:                                    "NodeList",
		{Version: "v1", Resource: "services"}:                                 "ServiceList",
		{Version: "v1", Resource: "events"}:                                   "EventList",
		{Version: "v1", Resource: "persistentvolumeclaims"}:                   "PersistentVolumeClaimList",
		{Group: "resource.k8s.io", Version: "v1", Resource: "resourceclaims"}: "ResourceClaimList",
		{Group: "events.k8s.io", Version: "v1", Resource: "events"}:           "EventList",
		{Group: "apps", Version: "v1", Resource: "deployments"}:               "DeploymentList",
		{Group: "apps", Version: "v1", Resource: "replicasets"}:               "ReplicaSetList",
		{Group: "apps", Version: "v1", Resource: "statefulsets"}:              "StatefulSetList",
		{Group: "apps", Version: "v1", Resource: "controllerrevisions"}:       "ControllerRevisionList",
		{Group: "metrics.k8s.io", Version: "v1", Resource: "nodes"}:           "NodeMetricsList",
		{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "nodes"}:      "NodeMetricsList",
		{Group: "metrics.k8s.io", Version: "v1", Resource: "pods"}:            "PodMetricsList",
		{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "pods"}:       "PodMetricsList",
		{Group: "example.io", Version: "v1", Resource: "widgets"}:             "WidgetList",
	}, objects...)
}

func TestK8sTopMetrics_V1_V1Beta1Fallback_AndAuthError(t *testing.T) {
	node1 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Node",
		"metadata": map[string]any{"name": "node-a"},
		"status": map[string]any{
			"capacity":    map[string]any{"cpu": "4", "memory": "8Gi"},
			"allocatable": map[string]any{"cpu": "2", "memory": "1024Mi"},
		},
	}}
	node2 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Node",
		"metadata": map[string]any{"name": "node-b"},
		"status": map[string]any{
			"capacity":    map[string]any{"cpu": "4", "memory": "8Gi"},
			"allocatable": map[string]any{"cpu": "4", "memory": "1024Mi"},
		},
	}}
	pod1 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "api-1", "namespace": "prod", "labels": map[string]any{"app": "api"}},
		"spec": map[string]any{
			"containers": []any{
				map[string]any{"name": "app", "resources": map[string]any{"requests": map[string]any{"cpu": "100m", "memory": "64Mi"}}},
				map[string]any{"name": "proxy", "resources": map[string]any{"requests": map[string]any{"cpu": "50m", "memory": "32Mi"}}},
			},
		},
		"status": map[string]any{"phase": "Running"},
	}}
	pod2 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "web-1", "namespace": "staging", "labels": map[string]any{"app": "web"}},
		"spec": map[string]any{
			"containers": []any{
				map[string]any{"name": "web", "resources": map[string]any{"requests": map[string]any{"cpu": "200m", "memory": "128Mi"}}},
			},
		},
		"status": map[string]any{"phase": "Running"},
	}}

	nm1 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "metrics.k8s.io/v1", "kind": "NodeMetrics",
		"metadata": map[string]any{"name": "node-a"},
		"usage":    map[string]any{"cpu": "500m", "memory": "512Mi"},
	}}
	nm2 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "metrics.k8s.io/v1", "kind": "NodeMetrics",
		"metadata": map[string]any{"name": "node-b"},
		"usage":    map[string]any{"cpu": "2000m", "memory": "256Mi"},
	}}
	pm1 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "metrics.k8s.io/v1", "kind": "PodMetrics",
		"metadata": map[string]any{"name": "api-1", "namespace": "prod", "labels": map[string]any{"app": "api"}},
		"containers": []any{
			map[string]any{"name": "app", "usage": map[string]any{"cpu": "120m", "memory": "100Mi"}},
			map[string]any{"name": "proxy", "usage": map[string]any{"cpu": "30m", "memory": "28Mi"}},
		},
	}}

	dyn := newPhase3DynamicClient(node1, node2, pod1, pod2)
	_, _ = dyn.Resource(schema.GroupVersionResource{Group: "metrics.k8s.io", Version: "v1", Resource: "nodes"}).Create(t.Context(), nm1, metav1.CreateOptions{})
	_, _ = dyn.Resource(schema.GroupVersionResource{Group: "metrics.k8s.io", Version: "v1", Resource: "nodes"}).Create(t.Context(), nm2, metav1.CreateOptions{})
	_, _ = dyn.Resource(schema.GroupVersionResource{Group: "metrics.k8s.io", Version: "v1", Resource: "pods"}).Namespace("prod").Create(t.Context(), pm1, metav1.CreateOptions{})
	kc := &K8sClient{dynClient: dyn, resolver: NewResolver(nil), namespace: "prod"}
	th := newTestPermThread(t, "test-metrics", libkite.SandboxNetPermissions())

	// 1. top_nodes v1 metrics + sort_by="cpu"
	nodesVal, err := kc.topNodes(th, nil, nil, []starlark.Tuple{{starlark.String("sort_by"), starlark.String("cpu")}})
	if err != nil {
		t.Fatalf("top_nodes v1 failed: %v", err)
	}
	nodesList := nodesVal.(*starlark.List)
	n0 := nodesList.Index(0).(*starlarkstruct.Struct)
	n1 := nodesList.Index(1).(*starlarkstruct.Struct)
	if structAttr(t, n0, "name") != starlark.String("node-b") ||
		structAttr(t, n0, "cpu_usage") != starlark.String("2000m") ||
		structAttr(t, n0, "metrics_available") != starlark.True {
		t.Fatalf("unexpected node-b row: %v", n0)
	}
	if structAttr(t, n1, "cpu_percent") != starlark.Float(25) || structAttr(t, n1, "memory_percent") != starlark.Float(50) {
		t.Fatalf("unexpected node-a percents: %v", n1)
	}

	// 2. top_pods v1 metrics + containers=True
	podsVal, err := kc.topPods(th, nil, nil, []starlark.Tuple{
		{starlark.String("containers"), starlark.True},
	})
	if err != nil {
		t.Fatalf("top_pods v1 failed: %v", err)
	}
	p0 := podsVal.(*starlark.List).Index(0).(*starlarkstruct.Struct)
	if structAttr(t, p0, "cpu_usage") != starlark.String("150m") ||
		structAttr(t, p0, "memory_usage") != starlark.String("128Mi") ||
		structAttr(t, p0, "metrics_available") != starlark.True {
		t.Fatalf("unexpected pod metrics: %v", p0)
	}
	contList := structAttr(t, p0, "containers").(*starlark.List)
	if contList.Len() != 2 || structAttr(t, contList.Index(0).(*starlarkstruct.Struct), "cpu_usage") != starlark.String("120m") {
		t.Fatalf("unexpected pod container metrics: %v", contList)
	}

	// 3. v1 returns 404 NotFound -> automatic v1beta1 fallback
	betaDyn := newPhase3DynamicClient(node1)
	_, _ = betaDyn.Resource(schema.GroupVersionResource{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "nodes"}).Create(t.Context(), &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "metrics.k8s.io/v1beta1", "kind": "NodeMetrics",
		"metadata": map[string]any{"name": "node-a"},
		"usage":    map[string]any{"cpu": "750m", "memory": "256Mi"},
	}}, metav1.CreateOptions{})
	betaDyn.PrependReactor("list", "nodes", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if action.GetResource().Group == "metrics.k8s.io" && action.GetResource().Version == "v1" {
			return true, nil, apierrors.NewNotFound(schema.GroupResource{Group: "metrics.k8s.io", Resource: "nodes"}, "")
		}
		return false, nil, nil
	})
	betaKC := &K8sClient{dynClient: betaDyn, resolver: NewResolver(nil), namespace: "prod"}
	betaVal, err := betaKC.topNodes(th, nil, nil, nil)
	if err != nil {
		t.Fatalf("top_nodes v1beta1 fallback failed: %v", err)
	}
	b0 := betaVal.(*starlark.List).Index(0).(*starlarkstruct.Struct)
	if structAttr(t, b0, "metrics_available") != starlark.True || structAttr(t, b0, "cpu_usage") != starlark.String("750m") {
		t.Fatalf("expected v1beta1 fallback usage 750m, got %v", b0)
	}

	// 4. Hard 403 Forbidden propagates instead of falling back silently
	authDyn := newPhase3DynamicClient(node1)
	authDyn.PrependReactor("list", "nodes", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if action.GetResource().Group == "metrics.k8s.io" {
			return true, nil, &apierrors.StatusError{ErrStatus: apierrors.NewForbidden(schema.GroupResource{Group: "metrics.k8s.io", Resource: "nodes"}, "", nil).ErrStatus}
		}
		return false, nil, nil
	})
	authKC := &K8sClient{dynClient: authDyn, resolver: NewResolver(nil)}
	if _, err := authKC.topNodes(th, nil, nil, nil); err == nil || !apierrors.IsForbidden(err) {
		t.Fatalf("expected 403 Forbidden error from top_nodes, got %v", err)
	}
}

func TestK8sAllNamespaces_CrossNamespaceQueriesAndConflicts(t *testing.T) {
	podA := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": "p-a", "namespace": "ns-a"},
	}}
	podB := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": "p-b", "namespace": "ns-b"},
	}}
	pvcA := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": map[string]any{"name": "v-a", "namespace": "ns-a"},
	}}
	pvcB := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": map[string]any{"name": "v-b", "namespace": "ns-b"},
	}}
	claimA := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "resource.k8s.io/v1", "kind": "ResourceClaim", "metadata": map[string]any{"name": "c-a", "namespace": "ns-a"},
	}}
	claimB := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "resource.k8s.io/v1", "kind": "ResourceClaim", "metadata": map[string]any{"name": "c-b", "namespace": "ns-b"},
	}}
	evA := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "events.k8s.io/v1", "kind": "Event",
		"metadata": map[string]any{"name": "e-a", "namespace": "ns-a", "creationTimestamp": time.Now().UTC().Format(time.RFC3339)},
		"reason":   "Started", "type": "Normal",
	}}
	evB := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "events.k8s.io/v1", "kind": "Event",
		"metadata": map[string]any{"name": "e-b", "namespace": "ns-b", "creationTimestamp": time.Now().UTC().Format(time.RFC3339)},
		"reason":   "Failed", "type": "Warning",
	}}

	dyn := newPhase3DynamicClient(podA, podB, pvcA, pvcB, claimA, claimB, evA, evB)
	fakeW := watch.NewFake()
	go func() {
		fakeW.Add(podA)
		fakeW.Add(podB)
		fakeW.Stop()
	}()
	var watchNS string
	dyn.PrependWatchReactor("pods", func(action clienttesting.Action) (bool, watch.Interface, error) {
		watchNS = action.GetNamespace()
		return true, fakeW, nil
	})

	kc := &K8sClient{dynClient: dyn, resolver: NewResolver(nil), namespace: "ns-a"}
	th := newTestPermThread(t, "test-all-ns", libkite.SandboxNetPermissions())

	allNS := []starlark.Tuple{{starlark.String("all_namespaces"), starlark.True}}

	listVal, err := kc.listResources(th, nil, starlark.Tuple{starlark.String("pod")}, allNS)
	if err != nil || listVal.(*starlark.List).Len() != 2 {
		t.Fatalf("list(all_namespaces=True) got %v, err=%v", listVal, err)
	}
	topVal, err := kc.topPods(th, nil, nil, allNS)
	if err != nil || topVal.(*starlark.List).Len() != 2 {
		t.Fatalf("top_pods(all_namespaces=True) got %v, err=%v", topVal, err)
	}
	pvcVal, err := kc.pvcs(th, nil, nil, allNS)
	if err != nil || pvcVal.(*starlark.List).Len() != 2 {
		t.Fatalf("pvcs(all_namespaces=True) got %v, err=%v", pvcVal, err)
	}
	claimVal, err := kc.claims(th, nil, nil, allNS)
	if err != nil || claimVal.(*starlark.List).Len() != 2 {
		t.Fatalf("claims(all_namespaces=True) got %v, err=%v", claimVal, err)
	}
	evVal, err := kc.events(th, nil, nil, allNS)
	if err != nil || evVal.(*starlark.List).Len() != 2 {
		t.Fatalf("events(all_namespaces=True) got %v, err=%v", evVal, err)
	}
	wVal, err := kc.watch(th, nil, starlark.Tuple{starlark.String("pod")}, allNS)
	if err != nil || wVal.(*starlark.List).Len() != 2 || watchNS != "" {
		t.Fatalf("watch(all_namespaces=True) got %v (watchNS=%q), err=%v", wVal, watchNS, err)
	}

	// Conflicting namespace + all_namespaces=True must error across all 6 functions.
	conflictKw := []starlark.Tuple{
		{starlark.String("namespace"), starlark.String("ns-a")},
		{starlark.String("all_namespaces"), starlark.True},
	}
	checks := []func() error{
		func() error {
			_, e := kc.listResources(th, nil, starlark.Tuple{starlark.String("pod")}, conflictKw)
			return e
		},
		func() error { _, e := kc.watch(th, nil, starlark.Tuple{starlark.String("pod")}, conflictKw); return e },
		func() error { _, e := kc.topPods(th, nil, nil, conflictKw); return e },
		func() error { _, e := kc.pvcs(th, nil, nil, conflictKw); return e },
		func() error { _, e := kc.claims(th, nil, nil, conflictKw); return e },
		func() error { _, e := kc.events(th, nil, nil, conflictKw); return e },
	}
	for i, fn := range checks {
		if e := fn(); e == nil || !strings.Contains(e.Error(), "all_namespaces") {
			t.Errorf("check[%d] expected conflict error, got %v", i, e)
		}
	}
}

func TestK8sDelete_LabelsIgnoreNotFoundAndWaitTimeout(t *testing.T) {
	prevPoll := deletePollInterval
	deletePollInterval = 5 * time.Millisecond
	defer func() { deletePollInterval = prevPoll }()

	pod1 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "app-1", "namespace": "default", "labels": map[string]any{"app": "batch"}},
	}}
	pod2 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "app-2", "namespace": "default", "labels": map[string]any{"app": "batch"}},
	}}
	finalizedPod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "stuck-pod", "namespace": "default"},
	}}

	dyn := newPhase3DynamicClient(pod1, pod2, finalizedPod)
	var stuckGetCalls atomic.Int32
	dyn.PrependReactor("delete-collection", "pods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		dc := action.(clienttesting.DeleteCollectionAction)
		list, err := dyn.Tracker().List(action.GetResource(), schema.GroupVersionKind{Version: "v1", Kind: "Pod"}, dc.GetNamespace())
		if err != nil {
			return true, nil, err
		}
		sel := dc.GetListRestrictions().Labels
		ul := list.(*unstructured.UnstructuredList)
		for i := range ul.Items {
			if sel == nil || sel.Matches(labels.Set(ul.Items[i].GetLabels())) {
				_ = dyn.Tracker().Delete(action.GetResource(), dc.GetNamespace(), ul.Items[i].GetName())
			}
		}
		return true, nil, nil
	})
	dyn.PrependReactor("delete", "pods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		da := action.(clienttesting.DeleteAction)
		if da.GetName() == "stuck-pod" {
			return true, nil, nil // Simulate finalizer blocking deletion in etcd
		}
		return false, nil, nil
	})
	dyn.PrependReactor("get", "pods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		ga := action.(clienttesting.GetAction)
		if ga.GetName() == "stuck-pod" && stuckGetCalls.Add(1) <= 100 {
			return false, nil, nil
		}
		return false, nil, nil
	})

	kc := &K8sClient{dynClient: dyn, resolver: NewResolver(nil), namespace: "default"}
	th := newTestPermThread(t, "test-delete", libkite.SandboxNetPermissions())

	// 1. Delete by label selector (2 matched + wait=True succeeds)
	delLbl, err := kc.del(th, nil, starlark.Tuple{starlark.String("pod")}, []starlark.Tuple{
		{starlark.String("labels"), starlark.String("app=batch")},
		{starlark.String("wait"), starlark.True},
		{starlark.String("timeout"), starlark.String("1s")},
	})
	if err != nil {
		t.Fatalf("delete(labels=...) failed: %v", err)
	}
	st := delLbl.(*starlarkstruct.Struct)
	if structAttr(t, st, "deleted") != starlark.True || structAttr(t, st, "count") != starlark.MakeInt(2) || structAttr(t, st, "not_found") != starlark.False {
		t.Fatalf("unexpected delete struct: %v", st)
	}

	// 2. Delete by label selector when 0 remain -> count=0, not_found=True, deleted=False
	emptyVal, err := kc.del(th, nil, starlark.Tuple{starlark.String("pod")}, []starlark.Tuple{
		{starlark.String("labels"), starlark.String("app=batch")},
	})
	if err != nil {
		t.Fatalf("delete empty labels failed: %v", err)
	}
	eSt := emptyVal.(*starlarkstruct.Struct)
	if structAttr(t, eSt, "deleted") != starlark.False || structAttr(t, eSt, "count") != starlark.MakeInt(0) || structAttr(t, eSt, "not_found") != starlark.True {
		t.Fatalf("unexpected empty selector delete: %v", eSt)
	}

	// 3. ignore_not_found=True suppresses 404 on named delete
	nfVal, err := kc.del(th, nil, starlark.Tuple{starlark.String("pod"), starlark.String("missing")}, []starlark.Tuple{
		{starlark.String("ignore_not_found"), starlark.True},
	})
	if err != nil {
		t.Fatalf("delete(ignore_not_found=True) failed: %v", err)
	}
	nfSt := nfVal.(*starlarkstruct.Struct)
	if structAttr(t, nfSt, "deleted") != starlark.False || structAttr(t, nfSt, "count") != starlark.MakeInt(0) || structAttr(t, nfSt, "not_found") != starlark.True {
		t.Fatalf("unexpected not_found delete struct: %v", nfSt)
	}

	// 4. Finalizer-blocked wait times out with clear error
	_, err = kc.del(th, nil, starlark.Tuple{starlark.String("pod"), starlark.String("stuck-pod")}, []starlark.Tuple{
		{starlark.String("wait"), starlark.True},
		{starlark.String("timeout"), starlark.String("35ms")},
	})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error on stuck finalizer, got %v", err)
	}
}

func TestK8sRollout_HistoryUndoWaitAndStatefulSet(t *testing.T) {
	prevPoll := rolloutPollInterval
	rolloutPollInterval = 5 * time.Millisecond
	defer func() { rolloutPollInterval = prevPoll }()

	dep := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{
			"name":        "api",
			"namespace":   "default",
			"uid":         "dep-uid-1",
			"generation":  int64(2),
			"annotations": map[string]any{"deployment.kubernetes.io/revision": "2"},
		},
		"spec": map[string]any{
			"replicas": int64(2),
			"selector": map[string]any{"matchLabels": map[string]any{"app": "api"}},
			"template": map[string]any{
				"spec": map[string]any{"containers": []any{map[string]any{"name": "app", "image": "app:v2"}}},
			},
		},
		"status": map[string]any{
			"replicas": int64(2), "readyReplicas": int64(1), "updatedReplicas": int64(2), "availableReplicas": int64(1), "observedGeneration": int64(1),
		},
	}}
	rs1 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "ReplicaSet",
		"metadata": map[string]any{
			"name": "api-111", "namespace": "default", "creationTimestamp": "2026-12-01T10:00:00Z",
			"labels":          map[string]any{"app": "api"},
			"ownerReferences": []any{map[string]any{"kind": "Deployment", "name": "api", "uid": "dep-uid-1"}},
			"annotations":     map[string]any{"deployment.kubernetes.io/revision": "1", "kubernetes.io/change-cause": "initial deploy"},
		},
		"spec": map[string]any{
			"template": map[string]any{
				"metadata": map[string]any{"labels": map[string]any{"app": "api"}},
				"spec":     map[string]any{"containers": []any{map[string]any{"name": "app", "image": "app:v1"}}},
			},
		},
	}}
	rs2 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "ReplicaSet",
		"metadata": map[string]any{
			"name": "api-222", "namespace": "default", "creationTimestamp": "2026-12-02T10:00:00Z",
			"labels":          map[string]any{"app": "api"},
			"ownerReferences": []any{map[string]any{"kind": "Deployment", "name": "api", "uid": "dep-uid-1"}},
			"annotations":     map[string]any{"deployment.kubernetes.io/revision": "2", "kubernetes.io/change-cause": "bump to v2"},
		},
		"spec": map[string]any{
			"template": map[string]any{
				"metadata": map[string]any{"labels": map[string]any{"app": "api"}},
				"spec":     map[string]any{"containers": []any{map[string]any{"name": "app", "image": "app:v2"}}},
			},
		},
	}}

	sts := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "StatefulSet",
		"metadata": map[string]any{"name": "db", "namespace": "default", "uid": "sts-uid-1"},
		"spec": map[string]any{
			"selector": map[string]any{"matchLabels": map[string]any{"app": "db"}},
			"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "db", "image": "postgres:17"}}}},
		},
	}}
	cr1 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "ControllerRevision",
		"metadata": map[string]any{
			"name": "db-rev1", "namespace": "default", "creationTimestamp": "2026-12-01T00:00:00Z",
			"ownerReferences": []any{map[string]any{"kind": "StatefulSet", "name": "db", "uid": "sts-uid-1"}},
		},
		"revision": int64(1),
		"data": map[string]any{
			"spec": map[string]any{"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "db", "image": "postgres:16"}}}}},
		},
	}}
	cr2 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "ControllerRevision",
		"metadata": map[string]any{
			"name": "db-rev2", "namespace": "default", "creationTimestamp": "2026-12-02T00:00:00Z",
			"ownerReferences": []any{map[string]any{"kind": "StatefulSet", "name": "db", "uid": "sts-uid-1"}},
		},
		"revision": int64(2),
		"data": map[string]any{
			"spec": map[string]any{"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "db", "image": "postgres:17"}}}}},
		},
	}}

	dyn := newPhase3DynamicClient(dep, rs1, rs2, sts, cr1, cr2)
	var getCount atomic.Int32
	dyn.PrependReactor("get", "deployments", func(action clienttesting.Action) (bool, runtime.Object, error) {
		n := getCount.Add(1)
		cur, err := dyn.Tracker().Get(action.GetResource(), "default", "api")
		if err != nil {
			return true, nil, err
		}
		u := cur.(*unstructured.Unstructured).DeepCopy()
		if n >= 3 {
			u.Object["status"] = map[string]any{
				"replicas": int64(2), "readyReplicas": int64(2), "updatedReplicas": int64(2), "availableReplicas": int64(2), "observedGeneration": int64(2),
			}
		}
		return true, u, nil
	})

	kc := &K8sClient{dynClient: dyn, resolver: NewResolver(nil), namespace: "default"}

	// Read-only permission allows history, denies undo
	readThread := newTestPermThread(t, "read-only", &libkite.PermissionConfig{
		Allow:   []string{"k8s.read"},
		Default: libkite.DefaultDeny,
	})
	histVal, err := kc.rollout(readThread, nil, starlark.Tuple{starlark.String("deploy"), starlark.String("api")}, []starlark.Tuple{
		{starlark.String("action"), starlark.String("history")},
	})
	if err != nil {
		t.Fatalf("rollout history failed: %v", err)
	}
	histList := histVal.(*starlark.List)
	if histList.Len() != 2 {
		t.Fatalf("expected 2 revisions, got %d", histList.Len())
	}
	r1 := histList.Index(0).(*starlarkstruct.Struct)
	r2 := histList.Index(1).(*starlarkstruct.Struct)
	if structAttr(t, r1, "revision") != starlark.MakeInt(1) || structAttr(t, r1, "current") != starlark.False ||
		structAttr(t, r2, "revision") != starlark.MakeInt(2) || structAttr(t, r2, "current") != starlark.True {
		t.Fatalf("unexpected history revisions: %v / %v", r1, r2)
	}
	if _, err := kc.rollout(readThread, nil, starlark.Tuple{starlark.String("deploy"), starlark.String("api")}, []starlark.Tuple{
		{starlark.String("action"), starlark.String("undo")},
	}); err == nil || !libkite.IsPermissionError(err) {
		t.Fatalf("expected k8s.write denial on undo, got %v", err)
	}

	// StatefulSet ControllerRevision history + Deployment undo with wait=True
	netThread := newTestPermThread(t, "rw", libkite.SandboxNetPermissions())
	stsHist, err := kc.rollout(netThread, nil, starlark.Tuple{starlark.String("statefulset"), starlark.String("db")}, []starlark.Tuple{
		{starlark.String("action"), starlark.String("history")},
	})
	if err != nil || stsHist.(*starlark.List).Len() != 2 {
		t.Fatalf("statefulset rollout history failed: %v, err=%v", stsHist, err)
	}

	undoVal, err := kc.rollout(netThread, nil, starlark.Tuple{starlark.String("deploy"), starlark.String("api")}, []starlark.Tuple{
		{starlark.String("action"), starlark.String("undo")},
		{starlark.String("wait"), starlark.True},
		{starlark.String("timeout"), starlark.String("2s")},
	})
	if err != nil {
		t.Fatalf("rollout undo wait=True failed: %v", err)
	}
	undoneDict := undoVal.(*AttrDict)
	specVal, _ := undoneDict.Attr("spec")
	tmplVal, _ := specVal.(*AttrDict).Attr("template")
	tSpecVal, _ := tmplVal.(*AttrDict).Attr("spec")
	contsVal, _ := tSpecVal.(*AttrDict).Attr("containers")
	imgVal, _ := contsVal.(*starlark.List).Index(0).(*AttrDict).Attr("image")
	if imgVal != starlark.String("app:v1") {
		t.Fatalf("expected rolled back image app:v1, got %v", imgVal)
	}
}

func TestK8sWaitFor_StatusFalse_Selectors_And_Predicate(t *testing.T) {
	widgetPending := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "example.io/v1", "kind": "Widget",
		"metadata": map[string]any{"name": "w1", "namespace": "default", "labels": map[string]any{"tier": "core"}, "resourceVersion": "1"},
		"status":   map[string]any{"conditions": []any{map[string]any{"type": "Synced", "status": "False", "message": "sync paused"}}},
	}}
	podA := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "worker-1", "namespace": "default", "labels": map[string]any{"role": "worker"}, "resourceVersion": "1"},
		"status":   map[string]any{"phase": "Running", "conditions": []any{map[string]any{"type": "Ready", "status": "True"}}},
	}}
	podB := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "worker-2", "namespace": "default", "labels": map[string]any{"role": "worker"}, "resourceVersion": "1"},
		"status":   map[string]any{"phase": "Pending", "conditions": []any{map[string]any{"type": "Ready", "status": "False"}}},
	}}

	dyn := newPhase3DynamicClient(widgetPending, podA, podB)
	fakeW := watch.NewFake()
	dyn.PrependWatchReactor("pods", func(action clienttesting.Action) (bool, watch.Interface, error) {
		return true, fakeW, nil
	})
	go func() {
		time.Sleep(15 * time.Millisecond)
		updatedB := podB.DeepCopy()
		updatedB.Object["status"] = map[string]any{"phase": "Running", "conditions": []any{map[string]any{"type": "Ready", "status": "True"}}}
		fakeW.Modify(updatedB)
	}()

	kc := &K8sClient{dynClient: dyn, resolver: NewResolver(nil), namespace: "default"}
	kc.resolver.lastSync = time.Now()
	kc.resolver.cache["widget"] = resolvedGVR{
		gvr: schema.GroupVersionResource{Group: "example.io", Version: "v1", Resource: "widgets"}, kind: "Widget", namespaced: true,
	}
	th := newTestPermThread(t, "test-wait", libkite.SandboxNetPermissions())

	// 1. status="False" on arbitrary CRD condition
	resNeg, err := kc.waitFor(th, nil, starlark.Tuple{starlark.String("widget"), starlark.String("w1")}, []starlark.Tuple{
		{starlark.String("condition"), starlark.String("Synced")},
		{starlark.String("status"), starlark.String("False")},
		{starlark.String("timeout"), starlark.String("1s")},
	})
	if err != nil {
		t.Fatalf("wait_for(status=False) failed: %v", err)
	}
	if structAttr(t, resNeg.(*starlarkstruct.Struct), "ready") != starlark.True {
		t.Fatalf("expected ready=True for Synced==False: %v", resNeg)
	}

	// 2. labels= waiting for all matched pods + custom predicate
	pred := starlark.NewBuiltin("is_running", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		obj := args[0].(*AttrDict)
		st, _ := obj.Attr("status")
		ph, _ := st.(*AttrDict).Attr("phase")
		return starlark.Bool(ph == starlark.String("Running")), nil
	})
	resMulti, err := kc.waitFor(th, nil, starlark.Tuple{starlark.String("pod")}, []starlark.Tuple{
		{starlark.String("labels"), starlark.String("role=worker")},
		{starlark.String("predicate"), pred},
		{starlark.String("timeout"), starlark.String("2s")},
	})
	if err != nil {
		t.Fatalf("wait_for(labels=..., predicate=...) failed: %v", err)
	}
	stMulti := resMulti.(*starlarkstruct.Struct)
	if structAttr(t, stMulti, "ready") != starlark.True {
		t.Fatalf("expected selector wait ready=True: %v", stMulti)
	}
	if structAttr(t, stMulti, "resources").(*starlark.List).Len() != 2 {
		t.Fatalf("expected 2 matched resources, got %v", stMulti)
	}

	// 3. Reject invalid status or non-callable predicate
	_, err = kc.waitFor(th, nil, starlark.Tuple{starlark.String("pod"), starlark.String("worker-1")}, []starlark.Tuple{
		{starlark.String("predicate"), starlark.String("not-callable")},
	})
	if err == nil || !strings.Contains(err.Error(), "callable") {
		t.Fatalf("expected predicate type error, got %v", err)
	}

	// Verify API error mapping does not silently succeed on unauthorized access
	err = apierrors.NewUnauthorized("denied")
	if isMetricsUnavailableError(err) {
		t.Errorf("401 Unauthorized must not be classified as Metrics Server unavailable (%d)", http.StatusUnauthorized)
	}
}

func TestK8sSetEnvAndSetResources_ResolvesContainerMergeKey(t *testing.T) {
	multiDep := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "multi-app", "namespace": "default"},
		"spec": map[string]any{
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{"name": "app", "image": "busybox:1.36"},
						map[string]any{"name": "sidecar", "image": "busybox:1.36"},
					},
				},
			},
		},
	}}
	emptyDep := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "empty-app", "namespace": "default"},
		"spec": map[string]any{
			"template": map[string]any{"spec": map[string]any{}},
		},
	}}

	dyn := newPhase3DynamicClient(multiDep, emptyDep)
	var recordedPatches []map[string]any
	var sawGetOnExplicit bool
	var trackExplicitGet bool
	dyn.PrependReactor("get", "deployments", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if trackExplicitGet {
			sawGetOnExplicit = true
		}
		return false, nil, nil
	})
	dyn.PrependReactor("patch", "deployments", func(action clienttesting.Action) (bool, runtime.Object, error) {
		pa := action.(clienttesting.PatchAction)
		var decoded map[string]any
		if uErr := json.Unmarshal(pa.GetPatch(), &decoded); uErr != nil {
			t.Fatalf("unmarshal patch: %v", uErr)
		}
		recordedPatches = append(recordedPatches, decoded)
		return true, multiDep.DeepCopy(), nil
	})

	kc := &K8sClient{dynClient: dyn, resolver: NewResolver(nil), namespace: "default"}
	th := newTestPermThread(t, "test-set-env-res", libkite.SandboxNetPermissions())

	extractContainers := func(patch map[string]any) []any {
		return patch["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)
	}

	// 1. set_env with container="" populates mergeKey "name" on all containers
	envDict := starlark.NewDict(2)
	_ = envDict.SetKey(starlark.String("REV"), starlark.String("2"))
	_ = envDict.SetKey(starlark.String("ENV"), starlark.String("prod"))
	if _, err := kc.setEnv(th, nil, starlark.Tuple{starlark.String("Deployment"), starlark.String("multi-app"), envDict}, nil); err != nil {
		t.Fatalf("set_env failed: %v", err)
	}
	cPatches := extractContainers(recordedPatches[0])
	if len(cPatches) != 2 || cPatches[0].(map[string]any)["name"] != "app" || cPatches[1].(map[string]any)["name"] != "sidecar" {
		t.Fatalf("expected merge keys app & sidecar in set_env patch, got %+v", cPatches)
	}

	// 2. set_resources with container="" populates mergeKey "name" on all containers
	reqs := starlark.NewDict(1)
	_ = reqs.SetKey(starlark.String("cpu"), starlark.String("100m"))
	if _, err := kc.setResources(th, nil, starlark.Tuple{starlark.String("Deployment"), starlark.String("multi-app")}, []starlark.Tuple{
		{starlark.String("requests"), reqs},
	}); err != nil {
		t.Fatalf("set_resources failed: %v", err)
	}
	resPatches := extractContainers(recordedPatches[1])
	if len(resPatches) != 2 || resPatches[0].(map[string]any)["name"] != "app" || resPatches[1].(map[string]any)["name"] != "sidecar" {
		t.Fatalf("expected merge keys app & sidecar in set_resources patch, got %+v", resPatches)
	}

	// 3. Explicit container="app" skips Get and emits single targeted container entry
	trackExplicitGet = true
	if _, err := kc.setEnv(th, nil, starlark.Tuple{starlark.String("Deployment"), starlark.String("multi-app"), envDict}, []starlark.Tuple{
		{starlark.String("container"), starlark.String("app")},
	}); err != nil {
		t.Fatalf("set_env explicit container failed: %v", err)
	}
	trackExplicitGet = false
	if sawGetOnExplicit {
		t.Fatal("expected explicit container= to avoid extra Get call")
	}
	expPatches := extractContainers(recordedPatches[2])
	if len(expPatches) != 1 || expPatches[0].(map[string]any)["name"] != "app" {
		t.Fatalf("expected single container patch for app, got %+v", expPatches)
	}

	// 4. Empty containers returns clear error
	if _, err := kc.setEnv(th, nil, starlark.Tuple{starlark.String("Deployment"), starlark.String("empty-app"), envDict}, nil); err == nil || !strings.Contains(err.Error(), "no containers found") {
		t.Fatalf("expected no containers found error, got: %v", err)
	}
}
