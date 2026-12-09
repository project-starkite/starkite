package k8s

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/project-starkite/starkite/libkite"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func newOpsTestDynamicClient() *dynamicfake.FakeDynamicClient {
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Version: "v1", Resource: "pods"}:                                                     "PodList",
		{Version: "v1", Resource: "nodes"}:                                                    "NodeList",
		{Version: "v1", Resource: "events"}:                                                   "EventList",
		{Version: "v1", Resource: "services"}:                                                 "ServiceList",
		{Group: "apps", Version: "v1", Resource: "deployments"}:                               "DeploymentList",
		{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}:           "HorizontalPodAutoscalerList",
		{Group: "events.k8s.io", Version: "v1", Resource: "events"}:                           "EventList",
		{Group: "gateway.networking.k8s.io", Version: "v1beta1", Resource: "referencegrants"}: "ReferenceGrantList",
		{Group: "metrics.k8s.io", Version: "v1", Resource: "nodes"}:                           "NodeMetricsList",
		{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "nodes"}:                      "NodeMetricsList",
		{Group: "metrics.k8s.io", Version: "v1", Resource: "pods"}:                            "PodMetricsList",
		{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "pods"}:                       "PodMetricsList",
	})
}

func TestK8sDrain_EvictionPDBRetryTerminationAndGuards(t *testing.T) {
	prevRetry := drainRetryInterval
	prevPoll := drainPollInterval
	drainRetryInterval = 5 * time.Millisecond
	drainPollInterval = 5 * time.Millisecond
	defer func() {
		drainRetryInterval = prevRetry
		drainPollInterval = prevPoll
	}()

	fakeDyn := newOpsTestDynamicClient()
	ctx := t.Context()

	nodeGVR := schema.GroupVersionResource{Version: "v1", Resource: "nodes"}
	podGVR := schema.GroupVersionResource{Version: "v1", Resource: "pods"}

	seed := func(gvr schema.GroupVersionResource, ns string, obj map[string]any) {
		t.Helper()
		u := &unstructured.Unstructured{Object: obj}
		var err error
		if ns != "" {
			_, err = fakeDyn.Resource(gvr).Namespace(ns).Create(ctx, u, metav1.CreateOptions{})
		} else {
			_, err = fakeDyn.Resource(gvr).Create(ctx, u, metav1.CreateOptions{})
		}
		if err != nil {
			t.Fatalf("seed %s: %v", gvr.Resource, err)
		}
	}

	seed(nodeGVR, "", map[string]any{
		"apiVersion": "v1",
		"kind":       "Node",
		"metadata":   map[string]any{"name": "worker-1"},
		"spec":       map[string]any{},
	})
	seed(podGVR, "default", map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   map[string]any{"name": "standalone", "namespace": "default"},
		"spec":       map[string]any{"nodeName": "worker-1"},
	})
	seed(podGVR, "kube-system", map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]any{
			"name":      "ds-agent",
			"namespace": "kube-system",
			"ownerReferences": []any{
				map[string]any{"apiVersion": "apps/v1", "kind": "DaemonSet", "name": "ds", "uid": "ds-1", "controller": true},
			},
		},
		"spec": map[string]any{"nodeName": "worker-1"},
	})
	seed(podGVR, "kube-system", map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]any{
			"name":        "static-kubelet",
			"namespace":   "kube-system",
			"annotations": map[string]any{"kubernetes.io/config.mirror": "abc"},
		},
		"spec": map[string]any{"nodeName": "worker-1"},
	})
	seed(podGVR, "default", map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]any{
			"name":      "completed-job-pod",
			"namespace": "default",
		},
		"spec":   map[string]any{"nodeName": "worker-1"},
		"status": map[string]any{"phase": "Succeeded"},
	})
	seed(podGVR, "default", map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]any{
			"name":      "app-pod",
			"namespace": "default",
			"uid":       "app-uid-1",
			"ownerReferences": []any{
				map[string]any{"apiVersion": "apps/v1", "kind": "ReplicaSet", "name": "app-rs", "uid": "rs-1", "controller": true},
			},
		},
		"spec": map[string]any{
			"nodeName": "worker-1",
			"volumes":  []any{map[string]any{"name": "tmp", "emptyDir": map[string]any{}}},
		},
	})

	var evictionAttempts atomic.Int32
	var recordedGrace int64 = -99
	fakeDyn.PrependReactor("create", "pods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		ca, ok := action.(clienttesting.CreateActionImpl)
		if !ok || ca.GetSubresource() != "eviction" {
			return false, nil, nil
		}
		evObj := ca.GetObject().(*unstructured.Unstructured)
		if grace, found, _ := unstructured.NestedInt64(evObj.Object, "deleteOptions", "gracePeriodSeconds"); found {
			recordedGrace = grace
		}
		attempt := evictionAttempts.Add(1)
		if attempt == 1 {
			return true, nil, &apierrors.StatusError{
				ErrStatus: metav1.Status{
					Status:  metav1.StatusFailure,
					Reason:  metav1.StatusReasonTooManyRequests,
					Code:    http.StatusTooManyRequests,
					Message: "Cannot evict pod as it would violate the pod's disruption budget.",
				},
			}
		}
		_ = fakeDyn.Tracker().Delete(podGVR, ca.GetNamespace(), evObj.GetName())
		return true, evObj, nil
	})

	client := &K8sClient{
		dynClient: fakeDyn,
		resolver:  NewResolver(nil),
		namespace: "default",
	}
	thread := &starlark.Thread{Name: "test-drain"}

	// Pre-flight rejects DaemonSet, standalone, and emptyDir pods before evicting anything.
	if _, err := client.drain(thread, nil, starlark.Tuple{starlark.String("worker-1")}, nil); err == nil {
		t.Fatal("expected pre-flight error when DaemonSet/standalone/emptyDir pods are present")
	} else {
		msg := err.Error()
		for _, want := range []string{"DaemonSet-managed pod kube-system/ds-agent", "standalone pod default/standalone", "emptyDir"} {
			if !strings.Contains(msg, want) {
				t.Errorf("drain guard error %q missing %q", msg, want)
			}
		}
	}
	if evictionAttempts.Load() != 0 {
		t.Fatalf("expected 0 eviction calls on pre-flight failure, got %d", evictionAttempts.Load())
	}

	// Granting flags succeeds with PDB 429 retry, grace_period=0, mirror+completed skipping, and emptyDir/force flags.
	res, err := client.drain(thread, nil, starlark.Tuple{starlark.String("worker-1")}, []starlark.Tuple{
		{starlark.String("force"), starlark.True},
		{starlark.String("ignore_daemonsets"), starlark.True},
		{starlark.String("delete_emptydir_data"), starlark.True},
		{starlark.String("grace_period"), starlark.MakeInt(0)},
	})
	if err != nil {
		t.Fatalf("drain with flags failed: %v", err)
	}
	st := res.(*starlarkstruct.Struct)
	evictedVal, _ := st.Attr("evicted")
	evictedList := evictedVal.(*starlark.List)
	errVal, _ := st.Attr("errors")
	errList := errVal.(*starlark.List)
	if errList.Len() != 0 {
		t.Errorf("unexpected drain errors: %v", errList)
	}
	if evictedList.Len() != 2 {
		t.Fatalf("expected 2 evicted pods (standalone + app-pod), got %v", evictedList)
	}
	if recordedGrace != 0 {
		t.Errorf("expected gracePeriodSeconds=0 on Eviction, got %d", recordedGrace)
	}
	if evictionAttempts.Load() != 3 { // 1 (429 retry) + 2 successful evictions
		t.Errorf("expected 3 eviction calls (including 429 retry), got %d", evictionAttempts.Load())
	}
}

func TestK8sAutoscale_KindCasingAndZeroMin(t *testing.T) {
	fakeDyn := newOpsTestDynamicClient()
	client := &K8sClient{
		dynClient: fakeDyn,
		resolver:  NewResolver(nil),
		namespace: "default",
	}
	thread := &starlark.Thread{Name: "test-autoscale"}

	resZero, err := client.autoscale(thread, nil, starlark.Tuple{
		starlark.String("deploy"),
		starlark.String("api"),
	}, []starlark.Tuple{
		{starlark.String("min"), starlark.MakeInt(0)},
		{starlark.String("max"), starlark.MakeInt(5)},
		{starlark.String("cpu_percent"), starlark.MakeInt(70)},
	})
	if err != nil {
		t.Fatalf("autoscale(min=0) failed: %v", err)
	}
	m0 := resZero.(*AttrDict).ToMap()
	spec0 := m0["spec"].(map[string]any)
	ref0 := spec0["scaleTargetRef"].(map[string]any)
	if ref0["kind"] != "Deployment" {
		t.Errorf("scaleTargetRef.kind = %v, want Deployment", ref0["kind"])
	}
	if ref0["apiVersion"] != "apps/v1" {
		t.Errorf("scaleTargetRef.apiVersion = %v, want apps/v1", ref0["apiVersion"])
	}
	if spec0["minReplicas"] != int64(0) {
		t.Errorf("minReplicas = %v, want 0", spec0["minReplicas"])
	}

	resDefault, err := client.autoscale(thread, nil, starlark.Tuple{
		starlark.String("sts"),
		starlark.String("db"),
	}, nil)
	if err != nil {
		t.Fatalf("autoscale default min failed: %v", err)
	}
	spec1 := resDefault.(*AttrDict).ToMap()["spec"].(map[string]any)
	ref1 := spec1["scaleTargetRef"].(map[string]any)
	if ref1["kind"] != "StatefulSet" {
		t.Errorf("scaleTargetRef.kind = %v, want StatefulSet", ref1["kind"])
	}
	if spec1["minReplicas"] != int64(1) {
		t.Errorf("default minReplicas = %v, want 1", spec1["minReplicas"])
	}
}

func TestK8sScale_SubresourceAndValidation(t *testing.T) {
	fakeDyn := newOpsTestDynamicClient()
	deployGVR := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	_, err := fakeDyn.Resource(deployGVR).Namespace("default").Create(t.Context(), &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata":   map[string]any{"name": "api", "namespace": "default"},
			"spec":       map[string]any{"replicas": int64(1)},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}

	var patchSubresource string
	fakeDyn.PrependReactor("patch", "deployments", func(action clienttesting.Action) (bool, runtime.Object, error) {
		patchSubresource = action.GetSubresource()
		return false, nil, nil
	})

	client := &K8sClient{
		dynClient: fakeDyn,
		resolver:  NewResolver(nil),
		namespace: "default",
	}
	thread := &starlark.Thread{Name: "test-scale"}

	res, err := client.scale(thread, nil, starlark.Tuple{
		starlark.String("deployment"),
		starlark.String("api"),
		starlark.MakeInt(4),
	}, nil)
	if err != nil {
		t.Fatalf("scale failed: %v", err)
	}
	if patchSubresource != "scale" {
		t.Errorf("scale patch subresource = %q, want \"scale\"", patchSubresource)
	}
	spec := res.(*AttrDict).ToMap()["spec"].(map[string]any)
	if spec["replicas"] != int64(4) {
		t.Errorf("replicas = %v, want 4", spec["replicas"])
	}

	if _, err := client.scale(thread, nil, starlark.Tuple{
		starlark.String("deployment"),
		starlark.String("api"),
		starlark.MakeInt(-1),
	}, nil); err == nil {
		t.Fatal("expected error for negative replicas")
	}
}

func TestK8sExpose_ExtractsWorkloadAndPodSelectors(t *testing.T) {
	fakeDyn := newOpsTestDynamicClient()
	ctx := t.Context()

	deployGVR := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	podGVR := schema.GroupVersionResource{Version: "v1", Resource: "pods"}

	_, _ = fakeDyn.Resource(deployGVR).Namespace("default").Create(ctx, &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata":   map[string]any{"name": "orders", "namespace": "default"},
			"spec": map[string]any{
				"selector": map[string]any{
					"matchLabels": map[string]any{
						"app.kubernetes.io/name": "orders-api",
						"tier":                   "backend",
					},
				},
			},
		},
	}, metav1.CreateOptions{})

	_, _ = fakeDyn.Resource(podGVR).Namespace("default").Create(ctx, &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata": map[string]any{
				"name":      "worker",
				"namespace": "default",
				"labels":    map[string]any{"job": "nightly", "env": "prod"},
			},
		},
	}, metav1.CreateOptions{})

	_, _ = fakeDyn.Resource(deployGVR).Namespace("default").Create(ctx, &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata":   map[string]any{"name": "bare", "namespace": "default"},
			"spec":       map[string]any{},
		},
	}, metav1.CreateOptions{})

	client := &K8sClient{
		dynClient: fakeDyn,
		resolver:  NewResolver(nil),
		namespace: "default",
	}
	thread := &starlark.Thread{Name: "test-expose"}

	svcDeploy, err := client.expose(thread, nil, starlark.Tuple{
		starlark.String("deploy"),
		starlark.String("orders"),
		starlark.MakeInt(8080),
	}, nil)
	if err != nil {
		t.Fatalf("expose(deploy) failed: %v", err)
	}
	sel := svcDeploy.(*AttrDict).ToMap()["spec"].(map[string]any)["selector"].(map[string]any)
	if sel["app.kubernetes.io/name"] != "orders-api" || sel["tier"] != "backend" {
		t.Errorf("deployment expose selector = %v", sel)
	}

	svcPod, err := client.expose(thread, nil, starlark.Tuple{
		starlark.String("pod"),
		starlark.String("worker"),
		starlark.MakeInt(9000),
	}, nil)
	if err != nil {
		t.Fatalf("expose(pod) failed: %v", err)
	}
	selPod := svcPod.(*AttrDict).ToMap()["spec"].(map[string]any)["selector"].(map[string]any)
	if selPod["job"] != "nightly" || selPod["env"] != "prod" {
		t.Errorf("pod expose selector = %v", selPod)
	}

	svcBare, err := client.expose(thread, nil, starlark.Tuple{
		starlark.String("deploy"),
		starlark.String("bare"),
		starlark.MakeInt(80),
	}, nil)
	if err != nil {
		t.Fatalf("expose(bare) failed: %v", err)
	}
	selBare := svcBare.(*AttrDict).ToMap()["spec"].(map[string]any)["selector"].(map[string]any)
	if selBare["app"] != "bare" || len(selBare) != 1 {
		t.Errorf("bare expose selector = %v, want {app:bare}", selBare)
	}
}

func TestK8sLabelAndAnnotate_NoneDeletion(t *testing.T) {
	fakeDyn := newOpsTestDynamicClient()
	podGVR := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	_, _ = fakeDyn.Resource(podGVR).Namespace("default").Create(t.Context(), &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata": map[string]any{
				"name":        "web",
				"namespace":   "default",
				"labels":      map[string]any{"keep": "yes", "drop": "bye"},
				"annotations": map[string]any{"note": "stay", "stale": "gone"},
			},
		},
	}, metav1.CreateOptions{})

	client := &K8sClient{
		dynClient: fakeDyn,
		resolver:  NewResolver(nil),
		namespace: "default",
	}
	thread := &starlark.Thread{Name: "test-label-none"}

	lblDict := starlark.NewDict(2)
	_ = lblDict.SetKey(starlark.String("drop"), starlark.None)
	_ = lblDict.SetKey(starlark.String("env"), starlark.String("prod"))

	resLbl, err := client.label(thread, nil, starlark.Tuple{
		starlark.String("pod"),
		starlark.String("web"),
		lblDict,
	}, nil)
	if err != nil {
		t.Fatalf("label with None failed: %v", err)
	}
	labels := resLbl.(*AttrDict).ToMap()["metadata"].(map[string]any)["labels"].(map[string]any)
	if _, exists := labels["drop"]; exists {
		t.Errorf("expected 'drop' label to be removed, got %v", labels)
	}
	if labels["keep"] != "yes" || labels["env"] != "prod" {
		t.Errorf("unexpected labels after merge patch: %v", labels)
	}

	annStruct := starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"stale": starlark.None,
		"owner": starlark.String("platform"),
	})
	resAnn, err := client.annotate(thread, nil, starlark.Tuple{
		starlark.String("pod"),
		starlark.String("web"),
		annStruct,
	}, nil)
	if err != nil {
		t.Fatalf("annotate with None failed: %v", err)
	}
	anns := resAnn.(*AttrDict).ToMap()["metadata"].(map[string]any)["annotations"].(map[string]any)
	if _, exists := anns["stale"]; exists {
		t.Errorf("expected 'stale' annotation to be removed, got %v", anns)
	}
	if anns["note"] != "stay" || anns["owner"] != "platform" {
		t.Errorf("unexpected annotations after merge patch: %v", anns)
	}
}

func TestK8sRollout_ReadPermissionsAndGenerationCheck(t *testing.T) {
	fakeDyn := newOpsTestDynamicClient()
	deployGVR := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	_, _ = fakeDyn.Resource(deployGVR).Namespace("default").Create(t.Context(), &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]any{
				"name":       "web",
				"namespace":  "default",
				"generation": int64(2),
			},
			"spec": map[string]any{"replicas": int64(3)},
			"status": map[string]any{
				"observedGeneration": int64(1),
				"replicas":           int64(3),
				"readyReplicas":      int64(3),
				"updatedReplicas":    int64(3),
				"availableReplicas":  int64(3),
			},
		},
	}, metav1.CreateOptions{})

	readOnlyPerms, err := libkite.NewPermissionChecker(&libkite.PermissionConfig{
		Allow:   []string{"k8s.read"},
		Default: libkite.DefaultDeny,
	})
	if err != nil {
		t.Fatal(err)
	}
	client := &K8sClient{
		dynClient: fakeDyn,
		resolver:  NewResolver(nil),
		namespace: "default",
	}
	thread := &starlark.Thread{Name: "test-rollout"}
	libkite.SetPermissions(thread, readOnlyPerms)

	// status requires only k8s.read and detects observedGeneration < generation.
	res, err := client.rollout(thread, nil, starlark.Tuple{
		starlark.String("deployment"),
		starlark.String("web"),
	}, nil)
	if err != nil {
		t.Fatalf("rollout(status) with k8s.read failed: %v", err)
	}
	if got, _ := res.(*starlarkstruct.Struct).Attr("complete"); got != starlark.False {
		t.Errorf("expected complete=false while observedGeneration lags generation, got %v", got)
	}

	// restart still demands k8s.write.
	if _, err := client.rollout(thread, nil, starlark.Tuple{
		starlark.String("deployment"),
		starlark.String("web"),
	}, []starlark.Tuple{
		{starlark.String("action"), starlark.String("restart")},
	}); err == nil || !libkite.IsPermissionError(err) {
		t.Errorf("expected PermissionError on rollout(restart) without k8s.write, got %v", err)
	}

	// Empty status when spec.replicas=3 must be incomplete.
	_, _ = fakeDyn.Resource(deployGVR).Namespace("default").Update(t.Context(), &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]any{
				"name":       "web",
				"namespace":  "default",
				"generation": int64(1),
			},
			"spec":   map[string]any{"replicas": int64(3)},
			"status": map[string]any{},
		},
	}, metav1.UpdateOptions{})
	resPending, err := client.rollout(thread, nil, starlark.Tuple{
		starlark.String("deployment"),
		starlark.String("web"),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := resPending.(*starlarkstruct.Struct).Attr("complete"); got != starlark.False {
		t.Errorf("expected complete=false when spec.replicas=3 and status empty, got %v", got)
	}

	// Converged observedGeneration >= generation and all replicas match spec.replicas.
	_, _ = fakeDyn.Resource(deployGVR).Namespace("default").Update(t.Context(), &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]any{
				"name":       "web",
				"namespace":  "default",
				"generation": int64(2),
			},
			"spec": map[string]any{"replicas": int64(3)},
			"status": map[string]any{
				"observedGeneration": int64(2),
				"replicas":           int64(3),
				"readyReplicas":      int64(3),
				"updatedReplicas":    int64(3),
				"availableReplicas":  int64(3),
			},
		},
	}, metav1.UpdateOptions{})
	resDone, err := client.rollout(thread, nil, starlark.Tuple{
		starlark.String("deployment"),
		starlark.String("web"),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := resDone.(*starlarkstruct.Struct).Attr("complete"); got != starlark.True {
		t.Errorf("expected complete=true once observedGeneration and counts match, got %v", got)
	}
}

func TestK8sDescribe_EventsV1AndClusterScoped(t *testing.T) {
	fakeDyn := newOpsTestDynamicClient()
	ctx := t.Context()

	nodeGVR := schema.GroupVersionResource{Version: "v1", Resource: "nodes"}
	evV1GVR := schema.GroupVersionResource{Group: "events.k8s.io", Version: "v1", Resource: "events"}

	_, _ = fakeDyn.Resource(nodeGVR).Create(ctx, &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Node",
			"metadata":   map[string]any{"name": "node-a", "uid": "node-a-uid"},
			"status": map[string]any{
				"conditions": []any{
					map[string]any{"type": "Ready", "status": "True"},
				},
			},
		},
	}, metav1.CreateOptions{})

	_, _ = fakeDyn.Resource(evV1GVR).Namespace("default").Create(ctx, &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "events.k8s.io/v1",
			"kind":       "Event",
			"metadata":   map[string]any{"name": "node-a.ev1", "namespace": "default"},
			"type":       "Normal",
			"reason":     "NodeReady",
			"note":       "Node node-a status is now: NodeReady",
			"series":     map[string]any{"count": int64(4)},
			"regarding": map[string]any{
				"kind": "Node",
				"name": "node-a",
				"uid":  "node-a-uid",
			},
		},
	}, metav1.CreateOptions{})

	client := &K8sClient{
		dynClient: fakeDyn,
		resolver:  NewResolver(nil),
		namespace: "default",
	}
	thread := &starlark.Thread{Name: "test-describe"}

	res, err := client.describe(thread, nil, starlark.Tuple{
		starlark.String("node"),
		starlark.String("node-a"),
	}, nil)
	if err != nil {
		t.Fatalf("describe(node) failed: %v", err)
	}
	st := res.(*starlarkstruct.Struct)
	eventsVal, _ := st.Attr("events")
	events := eventsVal.(*starlark.List)
	if events.Len() != 1 {
		t.Fatalf("expected 1 events.k8s.io/v1 event on cluster-scoped node, got %v", events)
	}
	evStruct := events.Index(0).(*starlarkstruct.Struct)
	evReason, _ := evStruct.Attr("reason")
	evCount, _ := evStruct.Attr("count")
	evMsg, _ := evStruct.Attr("message")
	if evReason != starlark.String("NodeReady") || evCount != starlark.MakeInt64(4) {
		t.Errorf("unexpected describe event payload: reason=%v count=%v", evReason, evCount)
	}
	if evMsg != starlark.String("Node node-a status is now: NodeReady") {
		t.Errorf("unexpected describe event message: %v", evMsg)
	}
}

func TestK8sTopPods_SumsContainersAndSorts(t *testing.T) {
	fakeDyn := newOpsTestDynamicClient()
	ctx := t.Context()
	podGVR := schema.GroupVersionResource{Version: "v1", Resource: "pods"}

	_, _ = fakeDyn.Resource(podGVR).Namespace("default").Create(ctx, &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata":   map[string]any{"name": "multi", "namespace": "default"},
			"spec": map[string]any{
				"containers": []any{
					map[string]any{
						"name": "app",
						"resources": map[string]any{
							"requests": map[string]any{"cpu": "250m", "memory": "128Mi"},
						},
					},
					map[string]any{
						"name": "sidecar",
						"resources": map[string]any{
							"requests": map[string]any{"cpu": "500m", "memory": "256Mi"},
						},
					},
				},
			},
			"status": map[string]any{"phase": "Running"},
		},
	}, metav1.CreateOptions{})

	_, _ = fakeDyn.Resource(podGVR).Namespace("default").Create(ctx, &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata":   map[string]any{"name": "cpu-heavy", "namespace": "default"},
			"spec": map[string]any{
				"containers": []any{
					map[string]any{
						"name": "worker",
						"resources": map[string]any{
							"requests": map[string]any{"cpu": "1", "memory": "64Mi"},
						},
					},
				},
			},
			"status": map[string]any{"phase": "Running"},
		},
	}, metav1.CreateOptions{})

	client := &K8sClient{
		dynClient: fakeDyn,
		resolver:  NewResolver(nil),
		namespace: "default",
	}
	thread := &starlark.Thread{Name: "test-top-pods"}

	resCPU, err := client.topPods(thread, nil, nil, []starlark.Tuple{
		{starlark.String("sort_by"), starlark.String("cpu")},
	})
	if err != nil {
		t.Fatalf("top_pods(sort_by=cpu) failed: %v", err)
	}
	listCPU := resCPU.(*starlark.List)
	firstCPU := listCPU.Index(0).(*starlarkstruct.Struct)
	secondCPU := listCPU.Index(1).(*starlarkstruct.Struct)
	name0, _ := firstCPU.Attr("name")
	name1, _ := secondCPU.Attr("name")
	cpu1, _ := secondCPU.Attr("cpu_request")
	mem1, _ := secondCPU.Attr("memory_request")
	if name0.(starlark.String) != "cpu-heavy" || name1.(starlark.String) != "multi" {
		t.Errorf("sort_by=cpu order = [%v, %v], want [cpu-heavy, multi]", name0, name1)
	}
	if cpu1.(starlark.String) != "750m" || mem1.(starlark.String) != "384Mi" {
		t.Errorf("multi-container sum = (cpu=%v, mem=%v), want (750m, 384Mi)", cpu1, mem1)
	}

	resMem, err := client.topPods(thread, nil, nil, []starlark.Tuple{
		{starlark.String("sort_by"), starlark.String("memory")},
	})
	if err != nil {
		t.Fatalf("top_pods(sort_by=memory) failed: %v", err)
	}
	firstMem, _ := resMem.(*starlark.List).Index(0).(*starlarkstruct.Struct).Attr("name")
	if firstMem.(starlark.String) != "multi" {
		t.Errorf("sort_by=memory first pod = %v, want multi", firstMem)
	}
}

func TestK8sManifest_GVKPreservedAcrossCreateApplyDiff(t *testing.T) {
	fakeDyn := newOpsTestDynamicClient()
	var appliedGVRs []schema.GroupVersionResource
	fakeDyn.PrependReactor("patch", "*", func(action clienttesting.Action) (bool, runtime.Object, error) {
		pa := action.(clienttesting.PatchActionImpl)
		appliedGVRs = append(appliedGVRs, pa.GetResource())
		return true, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "gateway.networking.k8s.io/v1beta1",
			"kind":       "ReferenceGrant",
			"metadata":   map[string]any{"name": pa.GetName(), "namespace": pa.GetNamespace()},
		}}, nil
	})

	client := &K8sClient{
		dynClient: fakeDyn,
		clientset: k8sfake.NewClientset(),
		resolver:  NewResolver(nil),
		namespace: "default",
	}
	thread := &starlark.Thread{Name: "test-gvk-ops"}

	grant, err := newKubeResource(referenceGrantSchema, nil, []starlark.Tuple{
		{starlark.String("name"), starlark.String("allow-routes")},
		{starlark.String("namespace"), starlark.String("backend")},
		{starlark.String("from"), starlark.NewList([]starlark.Value{starlark.NewDict(0)})},
		{starlark.String("to"), starlark.NewList([]starlark.Value{starlark.NewDict(0)})},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := client.apply(thread, nil, starlark.Tuple{grant}, nil); err != nil {
		t.Fatalf("apply(ReferenceGrant) failed: %v", err)
	}
	if _, err := client.diff(thread, nil, starlark.Tuple{grant}, nil); err != nil {
		t.Fatalf("diff(ReferenceGrant) failed: %v", err)
	}
	for i, g := range appliedGVRs {
		if g.Group != "gateway.networking.k8s.io" || g.Version != "v1beta1" || g.Resource != "referencegrants" {
			t.Errorf("action[%d] GVR = %+v, want gateway.networking.k8s.io/v1beta1 referencegrants", i, g)
		}
	}
}
