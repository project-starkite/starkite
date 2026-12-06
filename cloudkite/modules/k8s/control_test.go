package k8s

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/project-starkite/starkite/libkite"
	"go.starlark.net/starlark"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/client-go/util/workqueue"
)

func TestControlSelfEchoSuppression(t *testing.T) {
	c := &K8sController{
		echoKeys: make(map[string]time.Time),
	}

	// Record self-echo from status update
	c.RecordSelfEcho("app-uid-123", "45678")

	// Verify echo is detected
	if !c.isSelfEcho("app-uid-123", "45678") {
		t.Fatal("expected isSelfEcho to return true for recorded echo")
	}

	// Verify echo is consumed (one-shot suppression)
	if c.isSelfEcho("app-uid-123", "45678") {
		t.Fatal("expected isSelfEcho to return false after consumption")
	}

	// Verify non-matching rv
	if c.isSelfEcho("app-uid-123", "99999") {
		t.Fatal("expected isSelfEcho to return false for different resourceVersion")
	}
}

func TestControlGenerationFilter(t *testing.T) {
	tests := []struct {
		name              string
		generationChanged bool
		oldGen            int64
		newGen            int64
		shouldEnqueue     bool
	}{
		{
			name:              "status-only update dropped when generationChanged is true",
			generationChanged: true,
			oldGen:            2,
			newGen:            2,
			shouldEnqueue:     false,
		},
		{
			name:              "spec update enqueued when generation changed",
			generationChanged: true,
			oldGen:            2,
			newGen:            3,
			shouldEnqueue:     true,
		},
		{
			name:              "update enqueued when generationChanged is false",
			generationChanged: false,
			oldGen:            2,
			newGen:            2,
			shouldEnqueue:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			queue := workqueue.NewRateLimitingQueue(workqueue.DefaultItemBasedRateLimiter())
			defer queue.ShutDown()

			c := &K8sController{
				generationChanged: tt.generationChanged,
				queue:             queue,
				cache:             make(map[string]*unstructured.Unstructured),
			}

			key := "default/test-app"
			oldObj := &unstructured.Unstructured{
				Object: map[string]any{
					"apiVersion": "example.io/v1",
					"kind":       "TestApp",
					"metadata": map[string]any{
						"name":       "test-app",
						"namespace":  "default",
						"generation": tt.oldGen,
					},
				},
			}
			c.cache[key] = oldObj

			newObj := &unstructured.Unstructured{
				Object: map[string]any{
					"apiVersion": "example.io/v1",
					"kind":       "TestApp",
					"metadata": map[string]any{
						"name":       "test-app",
						"namespace":  "default",
						"generation": tt.newGen,
					},
				},
			}

			// Simulate watch event logic
			c.cacheMu.Lock()
			cachedOld := c.cache[key]
			c.cache[key] = newObj.DeepCopy()
			c.cacheMu.Unlock()

			dropped := false
			if c.generationChanged {
				if cachedOld != nil && newObj.GetGeneration() != 0 && cachedOld.GetGeneration() == newObj.GetGeneration() {
					dropped = true
				}
			}

			if !dropped {
				c.queue.Add(queueItem{key: key, eventType: "MODIFIED", old: cachedOld})
			}

			enqueued := c.queue.Len() > 0
			if enqueued != tt.shouldEnqueue {
				t.Fatalf("queue len = %d (enqueued=%v), want shouldEnqueue=%v", c.queue.Len(), enqueued, tt.shouldEnqueue)
			}
		})
	}
}

func TestControlAutoWatch(t *testing.T) {
	parentGVR := schema.GroupVersionResource{Group: "example.io", Version: "v1", Resource: "testapps"}
	childGVR := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}

	ctx := t.Context()

	c := &K8sController{
		ctx:         ctx,
		gvr:         parentGVR,
		watchedGVRs: make(map[schema.GroupVersionResource]context.CancelFunc),
	}

	// AutoWatch child GVR
	c.AutoWatch(childGVR)
	c.autoWatchMu.Lock()
	_, exists := c.watchedGVRs[childGVR]
	c.autoWatchMu.Unlock()
	if !exists {
		t.Fatal("expected childGVR to be registered in watchedGVRs")
	}

	// AutoWatch primary GVR should be ignored
	c.AutoWatch(parentGVR)
	c.autoWatchMu.Lock()
	_, parentExists := c.watchedGVRs[parentGVR]
	c.autoWatchMu.Unlock()
	if parentExists {
		t.Fatal("primary GVR should not be added to watchedGVRs")
	}
}

func TestControlReconcileFunctionSignatures(t *testing.T) {
	thread := &starlark.Thread{Name: "test-thread"}

	// Strictly 1-argument reconcile(cr)
	starSrc1 := `
def reconcile(cr):
    return "reconciled-" + cr.metadata.name
`
	globals1, err := starlark.ExecFile(thread, "test1.star", starSrc1, nil)
	if err != nil {
		t.Fatalf("ExecFile 1: %v", err)
	}
	reconcile1 := globals1["reconcile"].(starlark.Callable)

	ctrl1 := &K8sController{reconcileFn: reconcile1}
	testObj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{
				"name": "my-app",
			},
		},
	}
	attrDict := unstructuredToAttrDict(testObj)

	res1, err := ctrl1.callReconcile(thread, attrDict)
	if err != nil {
		t.Fatalf("callReconcile 1-arg failed: %v", err)
	}
	if str, ok := starlark.AsString(res1); !ok || str != "reconciled-my-app" {
		t.Fatalf("callReconcile 1-arg got %v, want reconciled-my-app", res1)
	}

	// 2-argument reconcile(event, cr) must fail without silent fallback
	starSrc2 := `
def reconcile(event, cr):
    return event + ":" + cr.metadata.name
`
	globals2, err := starlark.ExecFile(thread, "test2.star", starSrc2, nil)
	if err != nil {
		t.Fatalf("ExecFile 2: %v", err)
	}
	reconcile2 := globals2["reconcile"].(starlark.Callable)

	ctrl2 := &K8sController{reconcileFn: reconcile2}
	if _, err := ctrl2.callReconcile(thread, attrDict); err == nil {
		t.Fatal("expected error for 2-arg on_reconcile handler")
	}
}

func TestControlReconcileDesiredChildrenAndOrphanPruning(t *testing.T) {
	parentGVR := schema.GroupVersionResource{Group: "example.io", Version: "v1", Resource: "testapps"}
	deployGVR := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	svcGVR := schema.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}

	scheme := runtime.NewScheme()
	customListKinds := map[schema.GroupVersionResource]string{
		parentGVR: "TestAppList",
		deployGVR: "DeploymentList",
		svcGVR:    "ServiceList",
	}
	fakeClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme, customListKinds)

	// Simulate Server-Side Apply in fake client
	fakeClient.PrependReactor("patch", "*", func(action clienttesting.Action) (handled bool, ret runtime.Object, err error) {
		patchAction := action.(clienttesting.PatchAction)
		var obj unstructured.Unstructured
		if err := json.Unmarshal(patchAction.GetPatch(), &obj.Object); err != nil {
			return true, nil, err
		}
		tracker := fakeClient.Tracker()
		gvr := patchAction.GetResource()
		ns := patchAction.GetNamespace()
		_, getErr := tracker.Get(gvr, ns, patchAction.GetName())
		if getErr != nil {
			_ = tracker.Create(gvr, &obj, ns)
		} else {
			_ = tracker.Update(gvr, &obj, ns)
		}
		return true, &obj, nil
	})

	ctx := t.Context()

	resolver := NewResolver(nil)
	kClient := &K8sClient{
		dynClient: fakeClient,
		resolver:  resolver,
		namespace: "default",
	}

	c := &K8sController{
		kind:        "TestApp",
		gvr:         parentGVR,
		namespaced:  true,
		namespace:   "default",
		client:      kClient,
		ctx:         ctx,
		watchedGVRs: make(map[schema.GroupVersionResource]context.CancelFunc),
	}

	// Pre-register deployGVR and svcGVR in watchedGVRs
	c.watchedGVRs[deployGVR] = func() {}
	c.watchedGVRs[svcGVR] = func() {}

	parentUID := "parent-uuid-999"
	parentObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "example.io/v1",
			"kind":       "TestApp",
			"metadata": map[string]any{
				"name":      "test-app",
				"namespace": "default",
				"uid":       parentUID,
			},
		},
	}

	// Pre-create an orphan Service owned by parent in the fake dynamic client
	orphanSvc := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Service",
			"metadata": map[string]any{
				"name":      "test-app-svc",
				"namespace": "default",
				"ownerReferences": []any{
					map[string]any{
						"apiVersion": "example.io/v1",
						"kind":       "TestApp",
						"name":       "test-app",
						"uid":        parentUID,
					},
				},
			},
		},
	}
	_, err := fakeClient.Resource(svcGVR).Namespace("default").Create(ctx, orphanSvc, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("failed to create initial orphan service: %v", err)
	}

	// Reconciler returns ONLY a Deployment (Service should be pruned!)
	deployDict := starlark.NewDict(4)
	_ = deployDict.SetKey(starlark.String("apiVersion"), starlark.String("apps/v1"))
	_ = deployDict.SetKey(starlark.String("kind"), starlark.String("Deployment"))
	metaDict := starlark.NewDict(2)
	_ = metaDict.SetKey(starlark.String("name"), starlark.String("test-app-deploy"))
	_ = metaDict.SetKey(starlark.String("namespace"), starlark.String("default"))
	_ = deployDict.SetKey(starlark.String("metadata"), metaDict)

	childrenList := starlark.NewList([]starlark.Value{deployDict})

	// Execute reconcileDesiredChildren
	err = c.reconcileDesiredChildren(parentObj, childrenList)
	if err != nil {
		t.Fatalf("reconcileDesiredChildren failed: %v", err)
	}

	// 1. Verify Deployment was applied with ownerReference
	appliedDeploy, err := fakeClient.Resource(deployGVR).Namespace("default").Get(ctx, "test-app-deploy", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("expected test-app-deploy to exist: %v", err)
	}
	ownerRefs := appliedDeploy.GetOwnerReferences()
	if len(ownerRefs) == 0 || ownerRefs[0].UID != "parent-uuid-999" {
		t.Fatalf("expected ownerReference to parent, got: %+v", ownerRefs)
	}
	if ownerRefs[0].Controller == nil || !*ownerRefs[0].Controller {
		t.Fatalf("expected controller=true on ownerReference")
	}

	// 2. Verify orphan Service was pruned
	_, err = fakeClient.Resource(svcGVR).Namespace("default").Get(ctx, "test-app-svc", metav1.GetOptions{})
	if err == nil {
		t.Fatal("expected orphan service test-app-svc to be deleted/pruned, but it still exists")
	}
}

func setupControlFakeClient(scheme *runtime.Scheme, customListKinds map[schema.GroupVersionResource]string) *dynamicfake.FakeDynamicClient {
	fakeClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme, customListKinds)

	fakeClient.PrependReactor("patch", "*", func(action clienttesting.Action) (bool, runtime.Object, error) {
		patchAction := action.(clienttesting.PatchAction)
		gvr := patchAction.GetResource()
		ns := patchAction.GetNamespace()
		tracker := fakeClient.Tracker()

		obj, err := tracker.Get(gvr, ns, patchAction.GetName())
		var patchMap map[string]any
		if err := json.Unmarshal(patchAction.GetPatch(), &patchMap); err != nil {
			return true, nil, err
		}

		if err != nil {
			if patchAction.GetPatchType() == types.ApplyPatchType {
				newObj := &unstructured.Unstructured{Object: patchMap}
				_ = tracker.Create(gvr, newObj, ns)
				return true, newObj, nil
			}
			return true, nil, err
		}
		u := obj.(*unstructured.Unstructured).DeepCopy()

		if patchAction.GetPatchType() == types.ApplyPatchType {
			mergePatchMaps(u.Object, patchMap)
		}

		if metaPatch, ok := patchMap["metadata"].(map[string]any); ok {
			if finVal, ok := metaPatch["finalizers"]; ok {
				if finSlice, ok := finVal.([]any); ok {
					var fins []string
					for _, f := range finSlice {
						fins = append(fins, f.(string))
					}
					u.SetFinalizers(fins)
				} else if finVal == nil {
					u.SetFinalizers(nil)
				}
			}
		}

		if err := tracker.Update(gvr, u, ns); err != nil {
			return true, nil, err
		}
		return true, u, nil
	})

	fakeClient.PrependReactor("update", "*", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() == "status" {
			updateAction := action.(clienttesting.UpdateAction)
			u := updateAction.GetObject().(*unstructured.Unstructured)
			gvr := updateAction.GetResource()
			ns := updateAction.GetNamespace()
			if err := fakeClient.Tracker().Update(gvr, u, ns); err != nil {
				return true, nil, err
			}
			return true, u, nil
		}
		return false, nil, nil
	})

	return fakeClient
}

func mergePatchMaps(target, patch map[string]any) {
	for k, v := range patch {
		if vMap, ok := v.(map[string]any); ok {
			if tMap, ok := target[k].(map[string]any); ok {
				mergePatchMaps(tMap, vMap)
				continue
			}
		}
		target[k] = v
	}
}

func TestControlAutomaticFinalizerInjection(t *testing.T) {
	parentGVR := schema.GroupVersionResource{Group: "example.io", Version: "v1", Resource: "testapps"}
	scheme := runtime.NewScheme()
	fakeClient := setupControlFakeClient(scheme, map[schema.GroupVersionResource]string{
		parentGVR: "TestAppList",
	})
	ctx := t.Context()

	// Active parent object with NO finalizers
	parentObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "example.io/v1",
			"kind":       "TestApp",
			"metadata": map[string]any{
				"name":       "test-app",
				"namespace":  "default",
				"uid":        "parent-uuid-1",
				"generation": int64(1),
			},
		},
	}
	_, err := fakeClient.Resource(parentGVR).Namespace("default").Create(ctx, parentObj, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("failed to create test parent: %v", err)
	}

	var reconciledNames []string
	var finalizedNames []string
	predeclared := starlark.StringDict{
		"record_reconcile": starlark.NewBuiltin("record_reconcile", func(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var name string
			if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "name", &name); err != nil {
				return nil, err
			}
			reconciledNames = append(reconciledNames, name)
			return starlark.None, nil
		}),
		"record_finalize": starlark.NewBuiltin("record_finalize", func(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var name string
			if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "name", &name); err != nil {
				return nil, err
			}
			finalizedNames = append(finalizedNames, name)
			return starlark.None, nil
		}),
	}
	thread := &starlark.Thread{Name: "test-thread"}
	starSrc := `
def reconcile(cr):
    record_reconcile(cr.metadata.name)
def finalize(cr):
    record_finalize(cr.metadata.name)
`
	globals, err := starlark.ExecFile(thread, "test_finalize.star", starSrc, predeclared)
	if err != nil {
		t.Fatalf("ExecFile: %v", err)
	}

	c := &K8sController{
		kind:          "TestApp",
		gvr:           parentGVR,
		namespaced:    true,
		namespace:     "default",
		autoStatus:    true,
		finalizerName: "testapps.example.io/finalizer",
		finalizeFn:    globals["finalize"].(starlark.Callable),
		reconcileFn:   globals["reconcile"].(starlark.Callable),
		client: &K8sClient{
			dynClient: fakeClient,
			namespace: "default",
		},
		ctx:      ctx,
		cache:    map[string]*unstructured.Unstructured{"default/test-app": parentObj.DeepCopy()},
		echoKeys: make(map[string]time.Time),
	}

	// Dispatch ADDED item
	err = c.dispatch(queueItem{key: "default/test-app", eventType: "ADDED"})
	if err != nil {
		t.Fatalf("dispatch error: %v", err)
	}

	// 1. Verify finalizer was injected into the stored object
	gotObj, err := fakeClient.Resource(parentGVR).Namespace("default").Get(ctx, "test-app", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed to get parent after dispatch: %v", err)
	}
	fins := gotObj.GetFinalizers()
	if len(fins) != 1 || fins[0] != "testapps.example.io/finalizer" {
		t.Fatalf("expected finalizers [testapps.example.io/finalizer], got: %v", fins)
	}

	// 2. Verify reconcile ran and finalize did NOT run
	if len(reconciledNames) != 1 || reconciledNames[0] != "test-app" {
		t.Fatalf("expected reconcile to be called once with test-app, got %v", reconciledNames)
	}
	if len(finalizedNames) != 0 {
		t.Fatalf("expected finalize to NOT be called for active resource, got %d calls", len(finalizedNames))
	}

	// 3. Verify Ready condition was automatically set to True
	conds, _, _ := unstructured.NestedSlice(gotObj.Object, "status", "conditions")
	if len(conds) != 1 {
		t.Fatalf("expected 1 condition, got %v", conds)
	}
	cond := conds[0].(map[string]any)
	if cond["type"] != "Ready" || cond["status"] != "True" || cond["reason"] != "Reconciled" {
		t.Fatalf("unexpected ready condition: %+v", cond)
	}
}

func TestControlFinalizeExecutionAndStripping(t *testing.T) {
	parentGVR := schema.GroupVersionResource{Group: "example.io", Version: "v1", Resource: "testapps"}
	scheme := runtime.NewScheme()
	fakeClient := setupControlFakeClient(scheme, map[schema.GroupVersionResource]string{
		parentGVR: "TestAppList",
	})
	ctx := t.Context()

	now := metav1.Now()
	// Deleting parent object with finalizer present
	parentObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "example.io/v1",
			"kind":       "TestApp",
			"metadata": map[string]any{
				"name":              "test-app",
				"namespace":         "default",
				"uid":               "parent-uuid-2",
				"generation":        int64(2),
				"deletionTimestamp": now.Format(time.RFC3339),
				"finalizers": []any{
					"testapps.example.io/finalizer",
				},
			},
		},
	}
	_, err := fakeClient.Resource(parentGVR).Namespace("default").Create(ctx, parentObj, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("failed to create test parent: %v", err)
	}

	var reconciledNames []string
	var finalizedNames []string
	predeclared := starlark.StringDict{
		"record_reconcile": starlark.NewBuiltin("record_reconcile", func(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var name string
			if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "name", &name); err != nil {
				return nil, err
			}
			reconciledNames = append(reconciledNames, name)
			return starlark.None, nil
		}),
		"record_finalize": starlark.NewBuiltin("record_finalize", func(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var name string
			if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "name", &name); err != nil {
				return nil, err
			}
			finalizedNames = append(finalizedNames, name)
			return starlark.None, nil
		}),
	}
	thread := &starlark.Thread{Name: "test-thread"}
	starSrc := `
def reconcile(cr):
    record_reconcile(cr.metadata.name)
def finalize(cr):
    record_finalize(cr.metadata.name)
`
	globals, err := starlark.ExecFile(thread, "test_finalize2.star", starSrc, predeclared)
	if err != nil {
		t.Fatalf("ExecFile: %v", err)
	}

	c := &K8sController{
		kind:          "TestApp",
		gvr:           parentGVR,
		namespaced:    true,
		namespace:     "default",
		autoStatus:    true,
		finalizerName: "testapps.example.io/finalizer",
		finalizeFn:    globals["finalize"].(starlark.Callable),
		reconcileFn:   globals["reconcile"].(starlark.Callable),
		client: &K8sClient{
			dynClient: fakeClient,
			namespace: "default",
		},
		ctx:      ctx,
		cache:    map[string]*unstructured.Unstructured{"default/test-app": parentObj.DeepCopy()},
		echoKeys: make(map[string]time.Time),
	}

	// Dispatch MODIFIED item on deleting object
	err = c.dispatch(queueItem{key: "default/test-app", eventType: "MODIFIED"})
	if err != nil {
		t.Fatalf("dispatch error: %v", err)
	}

	// 1. Verify finalize was called and reconcile was NOT called
	if len(finalizedNames) != 1 || finalizedNames[0] != "test-app" {
		t.Fatalf("expected finalize to be called once with test-app, got %v", finalizedNames)
	}
	if len(reconciledNames) != 0 {
		t.Fatalf("expected reconcile to NOT be called on deleting resource, got %d", len(reconciledNames))
	}

	// 2. Verify finalizer was stripped cleanly
	gotObj, err := fakeClient.Resource(parentGVR).Namespace("default").Get(ctx, "test-app", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed to get parent after dispatch: %v", err)
	}
	if len(gotObj.GetFinalizers()) != 0 {
		t.Fatalf("expected finalizers to be empty after finalize, got: %v", gotObj.GetFinalizers())
	}
}

func TestControlFinalizeErrorRetention(t *testing.T) {
	parentGVR := schema.GroupVersionResource{Group: "example.io", Version: "v1", Resource: "testapps"}
	scheme := runtime.NewScheme()
	fakeClient := setupControlFakeClient(scheme, map[schema.GroupVersionResource]string{
		parentGVR: "TestAppList",
	})
	ctx := t.Context()

	now := metav1.Now()
	// Deleting parent object with finalizer present
	parentObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "example.io/v1",
			"kind":       "TestApp",
			"metadata": map[string]any{
				"name":              "test-app",
				"namespace":         "default",
				"uid":               "parent-uuid-3",
				"generation":        int64(2),
				"deletionTimestamp": now.Format(time.RFC3339),
				"finalizers": []any{
					"testapps.example.io/finalizer",
				},
			},
		},
	}
	_, err := fakeClient.Resource(parentGVR).Namespace("default").Create(ctx, parentObj, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("failed to create test parent: %v", err)
	}

	thread := &starlark.Thread{Name: "test-thread"}
	starSrc := `
def finalize(cr):
    fail("external dependency cleanup failed")
`
	globals, err := starlark.ExecFile(thread, "test_finalize_err.star", starSrc, nil)
	if err != nil {
		t.Fatalf("ExecFile: %v", err)
	}

	c := &K8sController{
		kind:          "TestApp",
		gvr:           parentGVR,
		namespaced:    true,
		namespace:     "default",
		autoStatus:    true,
		finalizerName: "testapps.example.io/finalizer",
		finalizeFn:    globals["finalize"].(starlark.Callable),
		client: &K8sClient{
			dynClient: fakeClient,
			namespace: "default",
		},
		ctx:      ctx,
		cache:    map[string]*unstructured.Unstructured{"default/test-app": parentObj.DeepCopy()},
		echoKeys: make(map[string]time.Time),
	}

	// Dispatch item on deleting object — finalize will fail
	err = c.dispatch(queueItem{key: "default/test-app", eventType: "MODIFIED"})
	if err == nil {
		t.Fatal("expected dispatch error when finalize fails, got nil")
	}

	// 1. Verify finalizer was RETAINED (not stripped)
	gotObj, err := fakeClient.Resource(parentGVR).Namespace("default").Get(ctx, "test-app", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed to get parent after dispatch: %v", err)
	}
	fins := gotObj.GetFinalizers()
	if len(fins) != 1 || fins[0] != "testapps.example.io/finalizer" {
		t.Fatalf("expected finalizer to be retained, got: %v", fins)
	}

	// 2. Verify Ready condition set to False with FinalizeError
	conds, _, _ := unstructured.NestedSlice(gotObj.Object, "status", "conditions")
	if len(conds) != 1 {
		t.Fatalf("expected 1 condition, got %v", conds)
	}
	cond := conds[0].(map[string]any)
	if cond["type"] != "Ready" || cond["status"] != "False" || cond["reason"] != "FinalizeError" {
		t.Fatalf("unexpected ready condition: %+v", cond)
	}
}

func TestControlReadyConditionInference(t *testing.T) {
	parentGVR := schema.GroupVersionResource{Group: "example.io", Version: "v1", Resource: "testapps"}
	scheme := runtime.NewScheme()
	fakeClient := setupControlFakeClient(scheme, map[schema.GroupVersionResource]string{
		parentGVR: "TestAppList",
	})
	ctx := t.Context()

	parentObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "example.io/v1",
			"kind":       "TestApp",
			"metadata": map[string]any{
				"name":       "test-app",
				"namespace":  "default",
				"uid":        "parent-uuid-4",
				"generation": int64(1),
			},
		},
	}
	_, err := fakeClient.Resource(parentGVR).Namespace("default").Create(ctx, parentObj, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("failed to create test parent: %v", err)
	}

	shouldFail := false
	predeclared := starlark.StringDict{
		"should_fail": starlark.NewBuiltin("should_fail", func(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			return starlark.Bool(shouldFail), nil
		}),
	}

	thread := &starlark.Thread{Name: "test-thread"}
	starSrc := `
def reconcile(cr):
    if should_fail():
        fail("reconciliation exploded")
    return None
`
	globals, err := starlark.ExecFile(thread, "test_ready.star", starSrc, predeclared)
	if err != nil {
		t.Fatalf("ExecFile: %v", err)
	}

	c := &K8sController{
		kind:        "TestApp",
		gvr:         parentGVR,
		namespaced:  true,
		namespace:   "default",
		autoStatus:  true,
		reconcileFn: globals["reconcile"].(starlark.Callable),
		client: &K8sClient{
			dynClient: fakeClient,
			namespace: "default",
		},
		ctx:      ctx,
		cache:    map[string]*unstructured.Unstructured{"default/test-app": parentObj.DeepCopy()},
		echoKeys: make(map[string]time.Time),
	}

	// 1. First reconciliation: should set Ready=True
	err = c.dispatch(queueItem{key: "default/test-app", eventType: "ADDED"})
	if err != nil {
		t.Fatalf("dispatch error: %v", err)
	}
	got1, _ := fakeClient.Resource(parentGVR).Namespace("default").Get(ctx, "test-app", metav1.GetOptions{})
	conds1, _, _ := unstructured.NestedSlice(got1.Object, "status", "conditions")
	if len(conds1) != 1 {
		t.Fatalf("expected 1 condition, got %v", conds1)
	}
	cond1 := conds1[0].(map[string]any)
	if cond1["status"] != "True" || cond1["reason"] != "Reconciled" {
		t.Fatalf("expected Ready=True/Reconciled, got: %+v", cond1)
	}
	t1 := cond1["lastTransitionTime"].(string)
	if t1 == "" {
		t.Fatal("expected non-empty lastTransitionTime")
	}

	// 2. Second reconciliation (success again): lastTransitionTime must be PRESERVED
	time.Sleep(10 * time.Millisecond)
	err = c.dispatch(queueItem{key: "default/test-app", eventType: "MODIFIED"})
	if err != nil {
		t.Fatalf("dispatch 2 error: %v", err)
	}
	got2, _ := fakeClient.Resource(parentGVR).Namespace("default").Get(ctx, "test-app", metav1.GetOptions{})
	conds2, _, _ := unstructured.NestedSlice(got2.Object, "status", "conditions")
	cond2 := conds2[0].(map[string]any)
	t2 := cond2["lastTransitionTime"].(string)
	if t2 != t1 {
		t.Fatalf("lastTransitionTime changed when status was unchanged: got %s, want %s", t2, t1)
	}

	// 3. Third reconciliation: trigger error -> Ready=False, reason="ReconcileError"
	shouldFail = true
	err = c.dispatch(queueItem{key: "default/test-app", eventType: "MODIFIED"})
	if err == nil {
		t.Fatal("expected error on failed reconcile")
	}
	got3, _ := fakeClient.Resource(parentGVR).Namespace("default").Get(ctx, "test-app", metav1.GetOptions{})
	conds3, _, _ := unstructured.NestedSlice(got3.Object, "status", "conditions")
	cond3 := conds3[0].(map[string]any)
	if cond3["status"] != "False" || cond3["reason"] != "ReconcileError" {
		t.Fatalf("expected Ready=False/ReconcileError, got: %+v", cond3)
	}
}

func TestControlLifecycleEventEmission(t *testing.T) {
	ctx := t.Context()

	parentGVR := schema.GroupVersionResource{Group: "example.io", Version: "v1", Resource: "testapps"}
	scheme := runtime.NewScheme()

	parentObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "example.io/v1",
			"kind":       "TestApp",
			"metadata": map[string]any{
				"name":            "test-app",
				"namespace":       "default",
				"uid":             "app-12345",
				"resourceVersion": "1",
				"generation":      int64(1),
			},
			"spec": map[string]any{
				"replicas": int64(1),
			},
		},
	}

	fakeDynClient := dynamicfake.NewSimpleDynamicClient(scheme, parentObj)
	fakeClientset := fake.NewSimpleClientset()

	var shouldFail bool
	thread := &starlark.Thread{Name: "test-thread"}
	predeclared := starlark.StringDict{
		"should_fail": starlark.NewBuiltin("should_fail", func(t *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			return starlark.Bool(shouldFail), nil
		}),
	}
	starSrc := `
def reconcile(cr):
    if should_fail():
        fail("simulated reconcile failure")
    return None

def finalize(cr):
    if should_fail():
        fail("simulated finalize failure")
    return None
`
	globals, err := starlark.ExecFile(thread, "test_events.star", starSrc, predeclared)
	if err != nil {
		t.Fatalf("ExecFile: %v", err)
	}

	c := &K8sController{
		kind:          "TestApp",
		gvr:           parentGVR,
		namespaced:    true,
		namespace:     "default",
		autoStatus:    true,
		finalizerName: "example.io/finalizer",
		finalizeFn:    globals["finalize"].(starlark.Callable),
		reconcileFn:   globals["reconcile"].(starlark.Callable),
		client: &K8sClient{
			dynClient: fakeDynClient,
			clientset: fakeClientset,
			namespace: "default",
		},
		ctx:      ctx,
		cache:    map[string]*unstructured.Unstructured{"default/test-app": parentObj.DeepCopy()},
		echoKeys: make(map[string]time.Time),
	}

	// 1. Normal reconcile success -> Event: Normal Reconciled
	err = c.dispatch(queueItem{key: "default/test-app", eventType: "ADDED"})
	if err != nil {
		t.Fatalf("dispatch error: %v", err)
	}

	events, err := fakeClientset.CoreV1().Events("default").List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatalf("List events error: %v", err)
	}
	var foundReconciled bool
	for _, e := range events.Items {
		if e.Reason == "Reconciled" && e.Type == corev1.EventTypeNormal {
			foundReconciled = true
			if e.InvolvedObject.Name != "test-app" || e.InvolvedObject.Kind != "TestApp" {
				t.Fatalf("unexpected involvedObject: %+v", e.InvolvedObject)
			}
			break
		}
	}
	if !foundReconciled {
		t.Fatalf("expected Normal/Reconciled event to be emitted; events found: %+v", events.Items)
	}

	// 2. Reconcile failure -> Event: Warning ReconcileError
	shouldFail = true
	err = c.dispatch(queueItem{key: "default/test-app", eventType: "MODIFIED"})
	if err == nil {
		t.Fatal("expected error on failed reconcile")
	}
	events, _ = fakeClientset.CoreV1().Events("default").List(ctx, metav1.ListOptions{})
	var foundReconcileError bool
	for _, e := range events.Items {
		if e.Reason == "ReconcileError" && e.Type == corev1.EventTypeWarning {
			foundReconcileError = true
			if e.InvolvedObject.Name != "test-app" || e.InvolvedObject.Kind != "TestApp" {
				t.Fatalf("unexpected involvedObject: %+v", e.InvolvedObject)
			}
			break
		}
	}
	if !foundReconcileError {
		t.Fatalf("expected Warning/ReconcileError event to be emitted; events found: %+v", events.Items)
	}

	// 3. Teardown with finalizer: trigger teardown
	shouldFail = false
	deletingObj := parentObj.DeepCopy()
	now := metav1.Now()
	deletingObj.SetDeletionTimestamp(&now)
	deletingObj.SetFinalizers([]string{"example.io/finalizer"})
	c.cache["default/test-app"] = deletingObj
	_, _ = fakeDynClient.Resource(parentGVR).Namespace("default").Update(ctx, deletingObj, metav1.UpdateOptions{})

	err = c.dispatch(queueItem{key: "default/test-app", eventType: "MODIFIED"})
	if err != nil {
		t.Fatalf("dispatch teardown error: %v", err)
	}
	events, _ = fakeClientset.CoreV1().Events("default").List(ctx, metav1.ListOptions{})
	var foundFinalizing, foundFinalized bool
	for _, e := range events.Items {
		if e.Reason == "Finalizing" && e.Type == corev1.EventTypeNormal {
			foundFinalizing = true
		}
		if e.Reason == "Finalized" && e.Type == corev1.EventTypeNormal {
			foundFinalized = true
		}
	}
	if !foundFinalizing {
		t.Fatal("expected Finalizing event")
	}
	if !foundFinalized {
		t.Fatal("expected Finalized event")
	}
}

func TestControlHealthServer(t *testing.T) {
	c := &K8sController{
		healthPort: 8081,
	}
	handler := c.healthHandler(t.Context())

	// 1. /healthz -> 200 OK
	req := httptest.NewRequest("GET", "/healthz", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /healthz code = %d, want 200", rr.Code)
	}
	if rr.Body.String() != "ok\n" && rr.Body.String() != "ok" {
		t.Fatalf("GET /healthz body = %q", rr.Body.String())
	}

	// 2. /readyz without leader election -> 200 OK
	c.enableLeaderElection = false
	req = httptest.NewRequest("GET", "/readyz", nil)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /readyz (no leader election) code = %d, want 200", rr.Code)
	}

	// 3. /readyz with leader election enabled and not leading -> 503
	c.enableLeaderElection = true
	c.leading.Store(false)
	req = httptest.NewRequest("GET", "/readyz", nil)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /readyz (standby) code = %d, want 503", rr.Code)
	}

	// 4. /readyz with leader election enabled and leading -> 200
	c.leading.Store(true)
	req = httptest.NewRequest("GET", "/readyz", nil)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /readyz (leading) code = %d, want 200", rr.Code)
	}

	// 5. unknown route -> 404
	req = httptest.NewRequest("GET", "/unknown", nil)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("GET /unknown code = %d, want 404", rr.Code)
	}
}

func TestControlEnqueueMappedKeys(t *testing.T) {
	queue := workqueue.NewRateLimitingQueue(workqueue.DefaultItemBasedRateLimiter())
	defer queue.ShutDown()

	c := &K8sController{
		namespaced: true,
		namespace:  "prod",
		queue:      queue,
	}

	// 1. String key with namespace
	c.enqueueMappedKeys(starlark.String("default/app-a"))
	// 2. String key bare name (should prepend controller namespace)
	c.enqueueMappedKeys(starlark.String("app-b"))
	// 3. List of strings
	c.enqueueMappedKeys(starlark.NewList([]starlark.Value{
		starlark.String("staging/app-c"),
		starlark.String("app-d"),
	}))
	// 4. Dict with name & namespace
	d1 := starlark.NewDict(2)
	_ = d1.SetKey(starlark.String("name"), starlark.String("app-e"))
	_ = d1.SetKey(starlark.String("namespace"), starlark.String("infra"))
	c.enqueueMappedKeys(d1)
	// 5. Dict with name only
	d2 := starlark.NewDict(1)
	_ = d2.SetKey(starlark.String("name"), starlark.String("app-f"))
	c.enqueueMappedKeys(d2)
	// 6. AttrDict
	ad := NewAttrDict(map[string]any{"name": "app-g", "namespace": "custom"})
	c.enqueueMappedKeys(ad)
	// 7. None -> should not enqueue
	c.enqueueMappedKeys(starlark.None)

	expectedKeys := []string{
		"default/app-a",
		"prod/app-b",
		"staging/app-c",
		"prod/app-d",
		"infra/app-e",
		"prod/app-f",
		"custom/app-g",
	}

	for _, want := range expectedKeys {
		if queue.Len() == 0 {
			t.Fatalf("expected queue to contain %s, but queue is empty", want)
		}
		item, _ := queue.Get()
		queue.Done(item)
		qItem := item.(queueItem)
		if qItem.key != want {
			t.Fatalf("queue item key = %s, want %s", qItem.key, want)
		}
	}

	if queue.Len() != 0 {
		t.Fatalf("expected queue to be empty, got len %d", queue.Len())
	}
}

func TestControlWatchRelatedMapping(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	secretGVR := schema.GroupVersionResource{Group: "", Version: "v1", Resource: "secrets"}
	fakeWatcher := watch.NewFake()
	scheme := runtime.NewScheme()
	fakeDynClient := dynamicfake.NewSimpleDynamicClient(scheme)
	fakeDynClient.PrependWatchReactor("secrets", func(action clienttesting.Action) (bool, watch.Interface, error) {
		return true, fakeWatcher, nil
	})

	thread := &starlark.Thread{Name: "test-related-thread"}
	starSrc := `
def map_secret(secret):
    name = secret.metadata.name
    if name.startswith("app-config-"):
        app_name = name[len("app-config-"):]
        return "default/" + app_name
    return None
`
	globals, err := starlark.ExecFile(thread, "test_related.star", starSrc, nil)
	if err != nil {
		t.Fatalf("ExecFile: %v", err)
	}

	queue := workqueue.NewRateLimitingQueue(workqueue.DefaultItemBasedRateLimiter())
	defer queue.ShutDown()

	c := &K8sController{
		kind:       "TestApp",
		namespaced: true,
		namespace:  "default",
		queue:      queue,
		client: &K8sClient{
			dynClient: fakeDynClient,
			namespace: "default",
		},
		ctx:    ctx,
		thread: thread,
	}

	relWatcher := relatedWatcher{
		kind:       "secrets",
		gvr:        secretGVR,
		namespaced: true,
		mapFn:      globals["map_secret"].(starlark.Callable),
	}

	// Run doWatchRelated in background
	errCh := make(chan error, 1)
	go func() {
		errCh <- c.doWatchRelated(relWatcher)
	}()

	// Inject a secret event
	secretObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Secret",
			"metadata": map[string]any{
				"name":      "app-config-my-service",
				"namespace": "default",
			},
		},
	}
	fakeWatcher.Modify(secretObj)

	// Verify primary resource key "default/my-service" is enqueued
	deadline := time.Now().Add(2 * time.Second)
	for queue.Len() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if queue.Len() == 0 {
		t.Fatal("timed out waiting for mapped key in queue")
	}

	item, _ := queue.Get()
	queue.Done(item)
	qItem := item.(queueItem)
	if qItem.key != "default/my-service" {
		t.Fatalf("enqueued key = %s, want default/my-service", qItem.key)
	}

	cancel()
	fakeWatcher.Stop()
	<-errCh
}

func TestK8sClientEvent(t *testing.T) {
	fakeClientset := fake.NewSimpleClientset()
	client := &K8sClient{
		clientset: fakeClientset,
		namespace: "default",
	}

	thread := &starlark.Thread{Name: "test-event"}
	targetObj := NewAttrDict(map[string]any{
		"apiVersion": "example.io/v1",
		"kind":       "TestApp",
		"metadata": map[string]any{
			"name":      "my-app",
			"namespace": "default",
			"uid":       "12345",
		},
	})

	args := starlark.Tuple{
		targetObj,
		starlark.String("Synced"),
		starlark.String("Resource is in sync"),
	}
	kwargs := []starlark.Tuple{
		{starlark.String("type"), starlark.String("Normal")},
	}

	val, err := client.event(thread, nil, args, kwargs)
	if err != nil {
		t.Fatalf("client.event failed: %v", err)
	}
	evtDict, ok := val.(*AttrDict)
	if !ok {
		t.Fatalf("expected *AttrDict, got %T", val)
	}
	if evtDict.ToMap()["kind"] != "Event" {
		t.Fatalf("expected Event kind, got %v", evtDict.ToMap()["kind"])
	}

	events, err := fakeClientset.CoreV1().Events("default").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("List events error: %v", err)
	}
	if len(events.Items) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events.Items))
	}
	e := events.Items[0]
	if e.Reason != "Synced" || e.Message != "Resource is in sync" || e.Type != corev1.EventTypeNormal {
		t.Fatalf("unexpected event: %+v", e)
	}
	if e.InvolvedObject.Name != "my-app" || e.InvolvedObject.Kind != "TestApp" {
		t.Fatalf("unexpected involvedObject: %+v", e.InvolvedObject)
	}
}

func TestPortForwardHandle_StopIdempotent(t *testing.T) {
	h := &PortForwardHandle{
		localPort: 8080,
		stopCh:    make(chan struct{}),
	}

	// Multiple Stop() calls and Starlark builtin stop() calls must not panic.
	h.Stop()
	h.Stop()

	stopAttr, err := h.Attr("stop")
	if err != nil {
		t.Fatalf("Attr(stop): %v", err)
	}
	stopFn := stopAttr.(*starlark.Builtin)
	thread := &starlark.Thread{Name: "test-pf-stop"}
	if _, err := starlark.Call(thread, stopFn, nil, nil); err != nil {
		t.Fatalf("stop() builtin failed: %v", err)
	}
	if _, err := starlark.Call(thread, stopFn, nil, nil); err != nil {
		t.Fatalf("second stop() builtin failed: %v", err)
	}
}

func TestControllerConcurrentDispatch_NoRace(t *testing.T) {
	scheme := runtime.NewScheme()
	gvr := schema.GroupVersionResource{Group: "example.io", Version: "v1", Resource: "testapps"}
	fakeDyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme, map[schema.GroupVersionResource]string{
		gvr: "TestAppList",
	})
	fakeClientset := fake.NewSimpleClientset()

	thread := &starlark.Thread{Name: "test-concurrent-dispatch"}
	globals, err := starlark.ExecFile(thread, "reconcile.star", `
seen = []
def reconcile(event, obj):
    seen.append(obj.metadata.name)
    obj.metadata["mutated"] = "yes"
    return None
`, nil)
	if err != nil {
		t.Fatalf("ExecFile: %v", err)
	}

	reconcileFn := globals["reconcile"].(starlark.Callable)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c := &K8sController{
		gvr:         gvr,
		kind:        "TestApp",
		namespaced:  true,
		namespace:   "default",
		reconcileFn: reconcileFn,
		client: &K8sClient{
			dynClient: fakeDyn,
			clientset: fakeClientset,
			namespace: "default",
		},
		thread:      thread,
		cache:       make(map[string]*unstructured.Unstructured),
		echoKeys:    make(map[string]time.Time),
		watchedGVRs: make(map[schema.GroupVersionResource]context.CancelFunc),
		ctx:         ctx,
		cancel:      cancel,
	}

	baseObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "example.io/v1",
			"kind":       "TestApp",
			"metadata": map[string]any{
				"name":      "shared-app",
				"namespace": "default",
				"uid":       "uid-1",
			},
		},
	}
	c.cache["default/shared-app"] = baseObj.DeepCopy()

	done := make(chan struct{})
	for range 4 {
		go func() {
			defer func() { done <- struct{}{} }()
			for range 10 {
				_ = c.dispatch(queueItem{
					key:       "default/shared-app",
					eventType: string(watch.Modified),
					old:       baseObj,
				})
			}
		}()
	}
	for range 4 {
		<-done
	}
}

func TestNewChildThreadAndHealthBindFailure(t *testing.T) {
	// 1. Without Runtime: preserves Print and Permissions from parent thread.
	checker, err := libkite.NewPermissionChecker(&libkite.PermissionConfig{Default: libkite.DefaultDeny})
	if err != nil {
		t.Fatal(err)
	}
	var printed []string
	parent := &starlark.Thread{
		Name: "parent",
		Print: func(_ *starlark.Thread, msg string) {
			printed = append(printed, msg)
		},
	}
	libkite.SetPermissions(parent, checker)

	ctx := t.Context()
	child, stop := newChildThread(parent, "child-plain", ctx)
	defer stop()

	child.Print(child, "hello")
	if len(printed) != 1 || printed[0] != "hello" {
		t.Fatalf("expected Print propagation, got %v", printed)
	}
	if libkite.GetPermissions(child) == nil {
		t.Fatal("expected permissions propagated to child thread")
	}

	// 2. With Runtime: creates managed runtime thread preserving GetRuntime.
	rt, err := libkite.NewTrusted(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	rtThread := rt.NewThread("rt-parent")
	childRT, stopRT := newChildThread(rtThread, "child-rt", ctx)
	defer stopRT()
	if libkite.GetRuntime(childRT) != rt {
		t.Fatal("expected childRT to inherit Runtime")
	}

	// 3. Health server bind conflict must fail controller.run() synchronously.
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	occupiedPort := ln.Addr().(*net.TCPAddr).Port

	bindCtx, bindCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer bindCancel()
	bindThread := &starlark.Thread{Name: "ctrl-bind"}
	libkite.SetThreadContext(bindThread, bindCtx)

	c := &K8sController{
		kind:       "Deployment",
		healthPort: occupiedPort,
		reconcileFn: starlark.NewBuiltin("reconcile", func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
			return starlark.None, nil
		}),
		client: &K8sClient{resolver: NewResolver(nil)},
	}
	if _, err := c.runMethod(bindThread, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "health server listen") {
		t.Fatalf("expected health server listen error on occupied port, got %v", err)
	}
}

func TestControllerAutoWatchShutdownNoRace(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	resources := []string{"configmaps", "secrets", "services", "pods", "jobs", "deployments", "roles", "ingresses"}
	customListKinds := make(map[schema.GroupVersionResource]string, len(resources))
	for _, res := range resources {
		customListKinds[schema.GroupVersionResource{Group: "example.io", Version: "v1", Resource: res}] = res + "List"
	}
	fakeDynClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), customListKinds)
	fakeDynClient.PrependWatchReactor("*", func(action clienttesting.Action) (bool, watch.Interface, error) {
		return true, watch.NewFake(), nil
	})

	c := &K8sController{
		kind: "TestApp",
		gvr:  schema.GroupVersionResource{Group: "example.io", Version: "v1", Resource: "testapps"},
		client: &K8sClient{
			dynClient: fakeDynClient,
			namespace: "default",
		},
		ctx:         ctx,
		watchedGVRs: make(map[schema.GroupVersionResource]context.CancelFunc),
	}

	done := make(chan struct{}, len(resources))
	for _, res := range resources {
		gvr := schema.GroupVersionResource{Group: "example.io", Version: "v1", Resource: res}
		go func() {
			defer func() { done <- struct{}{} }()
			c.AutoWatch(gvr)
		}()
	}

	time.Sleep(5 * time.Millisecond)
	cancel()
	c.autoWatchMu.Lock()
	c.stopping = true
	for _, cancelWatch := range c.watchedGVRs {
		cancelWatch()
	}
	c.autoWatchMu.Unlock()
	c.watchWG.Wait()

	for range resources {
		<-done
	}

	lateGVR := schema.GroupVersionResource{Group: "example.io", Version: "v1", Resource: "cronjobs"}
	c.AutoWatch(lateGVR)
	if _, exists := c.watchedGVRs[lateGVR]; exists {
		t.Fatal("expected AutoWatch after shutdown not to register new watcher")
	}
}

func TestController_PerChildScopeAndWatchIndexedPruning(t *testing.T) {
	parentGVR := schema.GroupVersionResource{Group: "example.io", Version: "v1", Resource: "testapps"}
	svcGVR := schema.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}
	crGVR := schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"}

	scheme := runtime.NewScheme()
	fakeClient := setupControlFakeClient(scheme, map[schema.GroupVersionResource]string{
		parentGVR: "TestAppList",
		svcGVR:    "ServiceList",
		crGVR:     "ClusterRoleList",
	})

	var listCalls atomic.Int32
	fakeClient.PrependReactor("list", "*", func(action clienttesting.Action) (bool, runtime.Object, error) {
		listCalls.Add(1)
		return false, nil, nil
	})
	svcWatch := watch.NewFake()
	crWatch := watch.NewFake()
	fakeClient.PrependWatchReactor("services", func(_ clienttesting.Action) (bool, watch.Interface, error) {
		return true, svcWatch, nil
	})
	fakeClient.PrependWatchReactor("clusterroles", func(_ clienttesting.Action) (bool, watch.Interface, error) {
		return true, crWatch, nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c := &K8sController{
		kind:                 "TestApp",
		gvr:                  parentGVR,
		namespaced:           true,
		namespace:            "default",
		client:               &K8sClient{dynClient: fakeClient, resolver: NewResolver(nil), namespace: "default"},
		ctx:                  ctx,
		watchedGVRs:          make(map[schema.GroupVersionResource]context.CancelFunc),
		watchedGVRNamespaced: make(map[schema.GroupVersionResource]bool),
		childIndex:           make(map[schema.GroupVersionResource]map[string]childEntry),
		childSynced:          make(map[schema.GroupVersionResource]bool),
	}

	parentUID := types.UID("uid-parent-1")
	orphanSvc := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Service",
			"metadata": map[string]any{
				"name":            "orphan-svc",
				"namespace":       "default",
				"ownerReferences": []any{map[string]any{"apiVersion": "example.io/v1", "kind": "TestApp", "name": "app", "uid": string(parentUID)}},
			},
		},
	}
	orphanCR := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "rbac.authorization.k8s.io/v1",
			"kind":       "ClusterRole",
			"metadata": map[string]any{
				"name":            "orphan-cr",
				"ownerReferences": []any{map[string]any{"apiVersion": "example.io/v1", "kind": "TestApp", "name": "app", "uid": string(parentUID)}},
			},
		},
	}
	if _, err := fakeClient.Resource(svcGVR).Namespace("default").Create(ctx, orphanSvc, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := fakeClient.Resource(crGVR).Create(ctx, orphanCR, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	// Start dynamic child watches with explicit per-child scoping.
	c.autoWatchWithScope(svcGVR, true)
	c.autoWatchWithScope(crGVR, false)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.childMu.RLock()
		ready := c.childSynced[svcGVR] && c.childSynced[crGVR]
		c.childMu.RUnlock()
		if ready {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	c.childMu.RLock()
	if !c.childSynced[svcGVR] || !c.childSynced[crGVR] {
		c.childMu.RUnlock()
		t.Fatal("expected both child watchers to sync")
	}
	c.childMu.RUnlock()

	if nsScope := c.resolveChildNamespaced(crGVR); nsScope {
		t.Fatal("expected clusterroles to resolve as cluster-scoped (namespaced=false)")
	}

	// Prune must use the in-memory watch index (0 List calls!) and delete both orphans.
	callsBeforePrune := listCalls.Load()
	c.pruneOrphanedChildren(string(parentUID), "default", map[string]bool{})
	if got := listCalls.Load(); got != callsBeforePrune {
		t.Fatalf("expected 0 API List calls when child index synced, got %d new List call(s)", got-callsBeforePrune)
	}
	if _, err := fakeClient.Resource(svcGVR).Namespace("default").Get(ctx, "orphan-svc", metav1.GetOptions{}); err == nil {
		t.Fatal("expected orphan Service to be pruned via watch index")
	}
	if _, err := fakeClient.Resource(crGVR).Get(ctx, "orphan-cr", metav1.GetOptions{}); err == nil {
		t.Fatal("expected orphan ClusterRole to be pruned via watch index")
	}

	cancel()
	c.autoWatchMu.Lock()
	c.stopping = true
	for _, cw := range c.watchedGVRs {
		cw()
	}
	c.autoWatchMu.Unlock()
	c.watchWG.Wait()
}

func TestControllerComposableConfigAndImmutability(t *testing.T) {
	scheme := runtime.NewScheme()
	fakeDyn := dynamicfake.NewSimpleDynamicClient(scheme)
	client := &K8sClient{
		dynClient: fakeDyn,
		resolver:  NewResolver(nil),
		namespace: "team-a",
	}
	mod := &Module{config: &libkite.ModuleConfig{}, defaultClient: client}
	thread := &starlark.Thread{Name: "ctrl-config"}

	noopFn := starlark.NewBuiltin("noop", func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
		return starlark.None, nil
	})

	// 1. Construct via client.controller and configure all composable methods
	ctrlVal, err := client.controllerMethod(thread, nil, starlark.Tuple{starlark.String("Deployment")}, []starlark.Tuple{
		{starlark.String("workers"), starlark.MakeInt(2)},
		{starlark.String("poll"), starlark.String("10s")},
		{starlark.String("auto_status"), starlark.False},
	})
	if err != nil {
		t.Fatalf("client.controller failed: %v", err)
	}
	ctrl := ctrlVal.(*K8sController)
	if ctrl.workers != 2 || ctrl.poll != 10*time.Second || ctrl.autoStatus {
		t.Fatalf("unexpected controller options: workers=%d poll=%v autoStatus=%v", ctrl.workers, ctrl.poll, ctrl.autoStatus)
	}

	// on_finalize auto-derives group finalizer name for apps/deployments
	if _, err := ctrl.onFinalizeMethod(thread, nil, starlark.Tuple{noopFn}, nil); err != nil {
		t.Fatalf("on_finalize failed: %v", err)
	}
	if ctrl.finalizerName != "deployments.apps/finalizer" {
		t.Fatalf("auto finalizerName = %q, want deployments.apps/finalizer", ctrl.finalizerName)
	}
	if _, err := ctrl.onFinalizeMethod(thread, nil, starlark.Tuple{noopFn, starlark.String("custom.io/fin")}, nil); err != nil {
		t.Fatalf("on_finalize custom failed: %v", err)
	}
	if ctrl.finalizerName != "custom.io/fin" {
		t.Fatalf("custom finalizerName = %q, want custom.io/fin", ctrl.finalizerName)
	}

	// Core resource auto-derives <resource>/finalizer without group dot
	podCtrlVal, err := mod.controllerBuiltin(thread, nil, starlark.Tuple{starlark.String("Pod")}, nil)
	if err != nil {
		t.Fatalf("k8s.controller(Pod) failed: %v", err)
	}
	podCtrl := podCtrlVal.(*K8sController)
	if _, err := podCtrl.onFinalizeMethod(thread, nil, starlark.Tuple{noopFn}, nil); err != nil {
		t.Fatalf("pod on_finalize failed: %v", err)
	}
	if podCtrl.finalizerName != "pods/finalizer" {
		t.Fatalf("core finalizerName = %q, want pods/finalizer", podCtrl.finalizerName)
	}

	// watch, filter, leader_election, retry, and try_* wrappers
	if _, err := ctrl.watchMethod(thread, nil, starlark.Tuple{starlark.String("ConfigMap")}, nil); err != nil {
		t.Fatalf("watch owned failed: %v", err)
	}
	if _, err := ctrl.watchMethod(thread, nil, starlark.Tuple{starlark.String("Secret")}, []starlark.Tuple{{starlark.String("map"), noopFn}}); err != nil {
		t.Fatalf("watch related failed: %v", err)
	}
	if _, err := ctrl.filterMethod(thread, nil, starlark.Tuple{noopFn}, nil); err != nil {
		t.Fatalf("filter failed: %v", err)
	}
	if _, err := ctrl.leaderElectionMethod(thread, nil, nil, nil); err != nil {
		t.Fatalf("leader_election failed: %v", err)
	}
	if !ctrl.enableLeaderElection || ctrl.leaderElectionID != "Deployment-controller" || ctrl.leaderElectionNS != "team-a" {
		t.Fatalf("unexpected leader election defaults: enabled=%v id=%q ns=%q", ctrl.enableLeaderElection, ctrl.leaderElectionID, ctrl.leaderElectionNS)
	}
	if _, err := ctrl.retryMethod(thread, nil, nil, []starlark.Tuple{
		{starlark.String("max_retries"), starlark.MakeInt(3)},
		{starlark.String("backoff"), starlark.String("2s")},
	}); err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	if ctrl.maxRetries != 3 || ctrl.backoff != 2*time.Second {
		t.Fatalf("unexpected retry settings: max=%d backoff=%v", ctrl.maxRetries, ctrl.backoff)
	}
	for _, attr := range []string{"try_run", "try_start", "try_stop", "try_on_reconcile"} {
		if v, err := ctrl.Attr(attr); err != nil || v == nil {
			t.Fatalf("ctrl.Attr(%q) = (%v, %v), want non-nil builtin", attr, v, err)
		}
	}

	// 2. Reject invalid constructor and method arguments
	if _, err := newK8sController(client, starlark.Tuple{starlark.String("")}, nil); err == nil {
		t.Fatal("expected error for empty kind")
	}
	if _, err := newK8sController(client, starlark.Tuple{starlark.String("Pod")}, []starlark.Tuple{{starlark.String("workers"), starlark.MakeInt(0)}}); err == nil {
		t.Fatal("expected error for workers=0")
	}
	if _, err := newK8sController(client, starlark.Tuple{starlark.String("Pod")}, []starlark.Tuple{{starlark.String("poll"), starlark.String("-1s")}}); err == nil {
		t.Fatal("expected error for negative poll")
	}
	if _, err := ctrl.onReconcileMethod(thread, nil, starlark.Tuple{starlark.String("bad")}, nil); err == nil {
		t.Fatal("expected error for non-callable on_reconcile")
	}
	if _, err := ctrl.watchMethod(thread, nil, starlark.Tuple{starlark.String("Secret")}, []starlark.Tuple{{starlark.String("map"), starlark.String("bad")}}); err == nil {
		t.Fatal("expected error for non-callable watch map")
	}

	// 3. Frozen controller rejects further mutation
	ctrl.Freeze()
	if _, err := ctrl.onReconcileMethod(thread, nil, starlark.Tuple{noopFn}, nil); err == nil || !strings.Contains(err.Error(), "frozen") {
		t.Fatalf("expected frozen error on on_reconcile, got %v", err)
	}
	if _, err := ctrl.watchMethod(thread, nil, starlark.Tuple{starlark.String("Pod")}, nil); err == nil || !strings.Contains(err.Error(), "frozen") {
		t.Fatalf("expected frozen error on watch, got %v", err)
	}
}

func TestControllerStrictArityAndDeletedRouting(t *testing.T) {
	parentGVR := schema.GroupVersionResource{Group: "example.io", Version: "v1", Resource: "testapps"}
	scheme := runtime.NewScheme()
	fakeDyn := setupControlFakeClient(scheme, map[schema.GroupVersionResource]string{
		parentGVR: "TestAppList",
	})
	ctx := t.Context()

	activeObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "example.io/v1",
			"kind":       "TestApp",
			"metadata": map[string]any{
				"name":      "app-a",
				"namespace": "default",
				"uid":       "uid-active",
			},
		},
	}
	deletingObj := activeObj.DeepCopy()
	now := metav1.Now()
	deletingObj.SetDeletionTimestamp(&now)

	var reconciled, deleted int
	thread := &starlark.Thread{Name: "test-arity-routing"}
	src := `
def reconcile(obj):
    mark_reconcile()

def on_delete(obj):
    mark_delete()
`
	predeclared := starlark.StringDict{
		"mark_reconcile": starlark.NewBuiltin("mark_reconcile", func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
			reconciled++
			return starlark.None, nil
		}),
		"mark_delete": starlark.NewBuiltin("mark_delete", func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
			deleted++
			return starlark.None, nil
		}),
	}
	globals, err := starlark.ExecFile(thread, "routing.star", src, predeclared)
	if err != nil {
		t.Fatalf("ExecFile: %v", err)
	}

	c := &K8sController{
		kind:        "TestApp",
		gvr:         parentGVR,
		namespaced:  true,
		namespace:   "default",
		reconcileFn: globals["reconcile"].(starlark.Callable),
		onDeleteFn:  globals["on_delete"].(starlark.Callable),
		client:      &K8sClient{dynClient: fakeDyn, namespace: "default"},
		ctx:         ctx,
		thread:      thread,
		cache: map[string]*unstructured.Unstructured{
			"default/app-active":   activeObj.DeepCopy(),
			"default/app-deleting": deletingObj.DeepCopy(),
		},
		echoKeys: make(map[string]time.Time),
	}

	// 1. Active ADDED invokes on_reconcile(obj)
	if err := c.dispatch(queueItem{key: "default/app-active", eventType: string(watch.Added)}); err != nil {
		t.Fatalf("dispatch ADDED active: %v", err)
	}
	if reconciled != 1 || deleted != 0 {
		t.Fatalf("after active ADDED: reconciled=%d deleted=%d, want 1/0", reconciled, deleted)
	}

	// 2. DELETED routes strictly to on_delete(obj) and NEVER calls on_reconcile
	if err := c.dispatch(queueItem{key: "default/app-active", eventType: string(watch.Deleted)}); err != nil {
		t.Fatalf("dispatch DELETED: %v", err)
	}
	if reconciled != 1 || deleted != 1 {
		t.Fatalf("after DELETED: reconciled=%d deleted=%d, want 1/1", reconciled, deleted)
	}

	// 3. Even when on_delete is nil, DELETED must NOT fall back to on_reconcile
	c.cache["default/app-active"] = activeObj.DeepCopy()
	c.onDeleteFn = nil
	if err := c.dispatch(queueItem{key: "default/app-active", eventType: string(watch.Deleted)}); err != nil {
		t.Fatalf("dispatch DELETED without on_delete: %v", err)
	}
	if reconciled != 1 {
		t.Fatalf("DELETED without on_delete invoked on_reconcile: count=%d", reconciled)
	}

	// 4. Deleting object (deletionTimestamp set) must NOT invoke on_reconcile
	if err := c.dispatch(queueItem{key: "default/app-deleting", eventType: string(watch.Modified)}); err != nil {
		t.Fatalf("dispatch MODIFIED deleting: %v", err)
	}
	if reconciled != 1 {
		t.Fatalf("deleting object invoked on_reconcile: count=%d", reconciled)
	}
}

func TestControllerSmartAutoStatus(t *testing.T) {
	deployGVR := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}

	t.Run("skips Ready=True when handler writes k8s.status or condition.set", func(t *testing.T) {
		scheme := runtime.NewScheme()
		fakeDyn := setupControlFakeClient(scheme, map[schema.GroupVersionResource]string{deployGVR: "DeploymentList"})
		fakeCS := fake.NewSimpleClientset()
		ctx := t.Context()

		obj := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "apps/v1",
				"kind":       "Deployment",
				"metadata": map[string]any{
					"name":       "custom-status",
					"namespace":  "default",
					"uid":        "uid-custom-status",
					"generation": int64(1),
				},
			},
		}
		if _, err := fakeDyn.Resource(deployGVR).Namespace("default").Create(ctx, obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}

		client := &K8sClient{dynClient: fakeDyn, clientset: fakeCS, resolver: NewResolver(nil), namespace: "default"}
		mod := &Module{config: &libkite.ModuleConfig{}, defaultClient: client}
		loaded, err := mod.Load(&libkite.ModuleConfig{})
		if err != nil {
			t.Fatal(err)
		}

		thread := &starlark.Thread{Name: "test-custom-status"}
		libkite.SetThreadContext(thread, ctx)
		src := `
def reconcile_status(obj):
    k8s.status(obj, {"phase": "Custom"})

def reconcile_cond(obj):
    k8s.condition.set(obj, "Available", "True", reason="Manual", message="hand managed")
`
		globals, err := starlark.ExecFile(thread, "custom_status.star", src, loaded)
		if err != nil {
			t.Fatalf("ExecFile: %v", err)
		}

		c := &K8sController{
			kind:        "Deployment",
			gvr:         deployGVR,
			namespaced:  true,
			namespace:   "default",
			autoStatus:  true,
			reconcileFn: globals["reconcile_status"].(starlark.Callable),
			client:      client,
			ctx:         ctx,
			thread:      thread,
			cache:       map[string]*unstructured.Unstructured{"default/custom-status": obj.DeepCopy()},
			echoKeys:    make(map[string]time.Time),
		}

		if err := c.dispatch(queueItem{key: "default/custom-status", eventType: string(watch.Added)}); err != nil {
			t.Fatalf("dispatch reconcile_status: %v", err)
		}
		got, _ := fakeDyn.Resource(deployGVR).Namespace("default").Get(ctx, "custom-status", metav1.GetOptions{})
		if conds, found, _ := unstructured.NestedSlice(got.Object, "status", "conditions"); found && len(conds) > 0 {
			t.Fatalf("expected auto_status to skip Ready condition after k8s.status write, got %v", conds)
		}
		evs, _ := fakeCS.CoreV1().Events("default").List(ctx, metav1.ListOptions{})
		if len(evs.Items) != 0 {
			t.Fatalf("expected 0 Normal/Reconciled events when handler owns status, got %d", len(evs.Items))
		}

		// Now switch to k8s.condition.set
		c.cache["default/custom-status"] = got.DeepCopy()
		c.reconcileFn = globals["reconcile_cond"].(starlark.Callable)
		if err := c.dispatch(queueItem{key: "default/custom-status", eventType: string(watch.Modified)}); err != nil {
			t.Fatalf("dispatch reconcile_cond: %v", err)
		}
		got2, _ := fakeDyn.Resource(deployGVR).Namespace("default").Get(ctx, "custom-status", metav1.GetOptions{})
		conds2, _, _ := unstructured.NestedSlice(got2.Object, "status", "conditions")
		if len(conds2) != 1 || conds2[0].(map[string]any)["type"] != "Available" {
			t.Fatalf("expected only handler's Available condition (no Ready overwrite), got %v", conds2)
		}
	})

	t.Run("skips redundant status patch and event on unchanged poll tick", func(t *testing.T) {
		scheme := runtime.NewScheme()
		fakeDyn := setupControlFakeClient(scheme, map[schema.GroupVersionResource]string{deployGVR: "DeploymentList"})
		fakeCS := fake.NewSimpleClientset()
		ctx := t.Context()

		var statusUpdates atomic.Int32
		fakeDyn.PrependReactor("update", "deployments", func(action clienttesting.Action) (bool, runtime.Object, error) {
			if action.GetSubresource() == "status" {
				statusUpdates.Add(1)
			}
			return false, nil, nil
		})

		obj := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "apps/v1",
				"kind":       "Deployment",
				"metadata": map[string]any{
					"name":       "poll-app",
					"namespace":  "default",
					"uid":        "uid-poll-app",
					"generation": int64(1),
				},
			},
		}
		if _, err := fakeDyn.Resource(deployGVR).Namespace("default").Create(ctx, obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}

		thread := &starlark.Thread{Name: "test-poll-noop"}
		globals, _ := starlark.ExecFile(thread, "noop.star", "def reconcile(obj):\n    return None\n", nil)

		c := &K8sController{
			kind:        "Deployment",
			gvr:         deployGVR,
			namespaced:  true,
			namespace:   "default",
			autoStatus:  true,
			reconcileFn: globals["reconcile"].(starlark.Callable),
			client:      &K8sClient{dynClient: fakeDyn, clientset: fakeCS, namespace: "default"},
			ctx:         ctx,
			thread:      thread,
			cache:       map[string]*unstructured.Unstructured{"default/poll-app": obj.DeepCopy()},
			echoKeys:    make(map[string]time.Time),
		}

		// First tick: writes Ready=True (gen=1) and emits 1 Reconciled event
		if err := c.dispatch(queueItem{key: "default/poll-app", eventType: string(watch.Added)}); err != nil {
			t.Fatal(err)
		}
		if statusUpdates.Load() != 1 {
			t.Fatalf("expected 1 status update on first reconcile, got %d", statusUpdates.Load())
		}
		evs, _ := fakeCS.CoreV1().Events("default").List(ctx, metav1.ListOptions{})
		if len(evs.Items) != 1 {
			t.Fatalf("expected 1 Reconciled event after first reconcile, got %d", len(evs.Items))
		}

		// Second tick at same generation=1: must skip both status update and Reconciled event
		if err := c.dispatch(queueItem{key: "default/poll-app", eventType: string(watch.Modified)}); err != nil {
			t.Fatal(err)
		}
		if statusUpdates.Load() != 1 {
			t.Fatalf("expected 0 new status updates on unchanged poll tick, total=%d", statusUpdates.Load())
		}
		evs, _ = fakeCS.CoreV1().Events("default").List(ctx, metav1.ListOptions{})
		if len(evs.Items) != 1 {
			t.Fatalf("expected 0 new Reconciled events on unchanged poll tick, total=%d", len(evs.Items))
		}

		// Generation bump -> 2 must write new Ready=True with observedGeneration=2
		bumped := c.cache["default/poll-app"].DeepCopy()
		bumped.SetGeneration(2)
		c.cache["default/poll-app"] = bumped
		_, _ = fakeDyn.Resource(deployGVR).Namespace("default").Update(ctx, bumped, metav1.UpdateOptions{})
		if err := c.dispatch(queueItem{key: "default/poll-app", eventType: string(watch.Modified)}); err != nil {
			t.Fatal(err)
		}
		if statusUpdates.Load() != 2 {
			t.Fatalf("expected status update after generation bump, total=%d", statusUpdates.Load())
		}
	})

	t.Run("auto_status False suppresses Ready writes while keeping Warning events", func(t *testing.T) {
		scheme := runtime.NewScheme()
		fakeDyn := setupControlFakeClient(scheme, map[schema.GroupVersionResource]string{deployGVR: "DeploymentList"})
		fakeCS := fake.NewSimpleClientset()
		ctx := t.Context()

		var statusUpdates atomic.Int32
		fakeDyn.PrependReactor("update", "deployments", func(action clienttesting.Action) (bool, runtime.Object, error) {
			if action.GetSubresource() == "status" {
				statusUpdates.Add(1)
			}
			return false, nil, nil
		})

		obj := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "apps/v1",
				"kind":       "Deployment",
				"metadata": map[string]any{
					"name":       "no-auto-app",
					"namespace":  "default",
					"uid":        "uid-no-auto",
					"generation": int64(1),
				},
			},
		}
		if _, err := fakeDyn.Resource(deployGVR).Namespace("default").Create(ctx, obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}

		shouldFail := false
		thread := &starlark.Thread{Name: "test-auto-false"}
		pre := starlark.StringDict{
			"should_fail": starlark.NewBuiltin("should_fail", func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
				return starlark.Bool(shouldFail), nil
			}),
		}
		globals, _ := starlark.ExecFile(thread, "auto_false.star", `
def reconcile(obj):
    if should_fail():
        fail("boom")
`, pre)

		c := &K8sController{
			kind:        "Deployment",
			gvr:         deployGVR,
			namespaced:  true,
			namespace:   "default",
			autoStatus:  false,
			reconcileFn: globals["reconcile"].(starlark.Callable),
			client:      &K8sClient{dynClient: fakeDyn, clientset: fakeCS, namespace: "default"},
			ctx:         ctx,
			thread:      thread,
			cache:       map[string]*unstructured.Unstructured{"default/no-auto-app": obj.DeepCopy()},
			echoKeys:    make(map[string]time.Time),
		}

		if err := c.dispatch(queueItem{key: "default/no-auto-app", eventType: string(watch.Added)}); err != nil {
			t.Fatal(err)
		}
		shouldFail = true
		if err := c.dispatch(queueItem{key: "default/no-auto-app", eventType: string(watch.Modified)}); err == nil {
			t.Fatal("expected error when should_fail=True")
		}
		if statusUpdates.Load() != 0 {
			t.Fatalf("expected 0 status updates with auto_status=False, got %d", statusUpdates.Load())
		}
		evs, _ := fakeCS.CoreV1().Events("default").List(ctx, metav1.ListOptions{})
		if len(evs.Items) != 1 || evs.Items[0].Type != corev1.EventTypeWarning || evs.Items[0].Reason != "ReconcileError" {
			t.Fatalf("expected only Warning/ReconcileError event, got %+v", evs.Items)
		}
	})
}

func TestControllerStartStopLifecycleAndCleanup(t *testing.T) {
	deployGVR := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	scheme := runtime.NewScheme()
	fakeDyn := setupControlFakeClient(scheme, map[schema.GroupVersionResource]string{
		deployGVR: "DeploymentList",
	})
	fakeWatch := watch.NewFake()
	fakeDyn.PrependWatchReactor("*", func(action clienttesting.Action) (bool, watch.Interface, error) {
		return true, fakeWatch, nil
	})

	client := &K8sClient{
		dynClient: fakeDyn,
		resolver:  NewResolver(nil),
		namespace: "default",
	}

	thread := &starlark.Thread{Name: "test-start-stop"}
	ctx := t.Context()
	libkite.SetThreadContext(thread, ctx)

	ctrlVal, err := client.controllerMethod(thread, nil, starlark.Tuple{starlark.String("Deployment")}, nil)
	if err != nil {
		t.Fatalf("client.controller failed: %v", err)
	}
	ctrl := ctrlVal.(*K8sController)

	// Starting without handlers must fail
	if _, err := ctrl.startMethod(thread, nil, nil, nil); err == nil {
		t.Fatal("expected error starting controller with no handlers")
	}

	handledCh := make(chan string, 1)
	if _, err := ctrl.onReconcileMethod(thread, nil, starlark.Tuple{
		starlark.NewBuiltin("reconcile", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
			nameVal, _ := args[0].(starlark.HasAttrs).Attr("metadata")
			n, _ := nameVal.(starlark.HasAttrs).Attr("name")
			select {
			case handledCh <- string(n.(starlark.String)):
			default:
			}
			return starlark.None, nil
		}),
	}, nil); err != nil {
		t.Fatalf("on_reconcile failed: %v", err)
	}

	if _, err := ctrl.startMethod(thread, nil, nil, nil); err != nil {
		t.Fatalf("ctrl.start() failed: %v", err)
	}

	// Double start and config mutation while running must fail
	if _, err := ctrl.startMethod(thread, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("expected already running error, got %v", err)
	}
	if _, err := ctrl.filterMethod(thread, nil, starlark.Tuple{starlark.NewBuiltin("f", nil)}, nil); err == nil || !strings.Contains(err.Error(), "running") {
		t.Fatalf("expected running mutation error, got %v", err)
	}

	// Trigger an event through the background watch and verify worker handles it
	fakeWatch.Add(&unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]any{
				"name":      "bg-app",
				"namespace": "default",
				"uid":       "uid-bg-1",
			},
		},
	})
	select {
	case gotName := <-handledCh:
		if gotName != "bg-app" {
			t.Fatalf("handled name = %q, want bg-app", gotName)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for background controller worker")
	}

	// stop() must drain cleanly and be idempotent
	if _, err := ctrl.stopMethod(thread, nil, nil, nil); err != nil {
		t.Fatalf("ctrl.stop() 1 failed: %v", err)
	}
	if _, err := ctrl.stopMethod(thread, nil, nil, nil); err != nil {
		t.Fatalf("ctrl.stop() 2 failed: %v", err)
	}
}
