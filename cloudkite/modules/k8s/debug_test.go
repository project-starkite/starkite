package k8s

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	clienttesting "k8s.io/client-go/testing"

	"github.com/project-starkite/starkite/libkite"
)

func withFastDebugPoll(t *testing.T) {
	t.Helper()
	prev := debugPollInterval
	debugPollInterval = 5 * time.Millisecond
	t.Cleanup(func() {
		debugPollInterval = prev
	})
}

func newAdminPermThread(t *testing.T, name string) *starlark.Thread {
	t.Helper()
	cfg := libkite.SandboxNetPermissions()
	cfg.Allow = append(cfg.Allow, "k8s.admin", "k8s.write", "k8s.exec", "k8s.read")
	return newTestPermThread(t, name, cfg)
}

func TestK8sDebugPod_EphemeralAndCopyModes(t *testing.T) {
	withFastDebugPoll(t)

	srcPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "api-0",
			Namespace: "prod",
			Labels:    map[string]string{"app": "api"},
		},
		Spec: corev1.PodSpec{
			NodeName: "worker-1",
			Containers: []corev1.Container{
				{Name: "app", Image: "nginx:1.27"},
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	cs := k8sfake.NewSimpleClientset(srcPod)

	cs.PrependReactor("update", "pods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "ephemeralcontainers" {
			return false, nil, nil
		}
		ua := action.(clienttesting.UpdateAction)
		pod := ua.GetObject().(*corev1.Pod).DeepCopy()
		for _, ec := range pod.Spec.EphemeralContainers {
			pod.Status.EphemeralContainerStatuses = append(pod.Status.EphemeralContainerStatuses, corev1.ContainerStatus{
				Name: ec.Name,
				State: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{ExitCode: 0},
				},
			})
		}
		_ = cs.Tracker().Update(corev1.SchemeGroupVersion.WithResource("pods"), pod, pod.Namespace)
		return true, pod, nil
	})

	var sawCloneSpec *corev1.Pod
	cs.PrependReactor("create", "pods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		ca := action.(clienttesting.CreateAction)
		pod := ca.GetObject().(*corev1.Pod).DeepCopy()
		sawCloneSpec = pod.DeepCopy()
		for _, ctr := range pod.Spec.Containers {
			if !strings.HasPrefix(ctr.Name, "debugger-") {
				continue
			}
			if len(ctr.Command) > 0 {
				pod.Status.ContainerStatuses = append(pod.Status.ContainerStatuses, corev1.ContainerStatus{
					Name: ctr.Name,
					State: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{ExitCode: 0},
					},
				})
			} else {
				pod.Status.ContainerStatuses = append(pod.Status.ContainerStatuses, corev1.ContainerStatus{
					Name: ctr.Name,
					State: corev1.ContainerState{
						Running: &corev1.ContainerStateRunning{},
					},
				})
			}
		}
		_ = cs.Tracker().Add(pod)
		return true, pod, nil
	})

	kc := &K8sClient{
		clientset: cs,
		resolver:  NewResolver(nil),
		namespace: "prod",
		restCfg:   &rest.Config{Host: "https://cluster.example.com:6443"},
	}

	// 1. Permission denied without k8s.exec/k8s.write
	denyCfg := libkite.SandboxNetPermissions()
	denyCfg.Deny = []string{"k8s.exec"}
	denyThread := newTestPermThread(t, "deny-debug-pod", denyCfg)
	if _, err := kc.debugPod(denyThread, nil, starlark.Tuple{starlark.String("api-0")}, nil); err == nil {
		t.Fatal("expected debug_pod permission error when k8s.exec is denied")
	}

	// Copy mode requires k8s.write in addition to k8s.exec
	execOnlyCfg := libkite.SandboxNetPermissions()
	execOnlyCfg.Allow = append(execOnlyCfg.Allow, "k8s.exec")
	execOnlyCfg.Deny = []string{"k8s.write"}
	execOnlyThread := newTestPermThread(t, "deny-copy-write", execOnlyCfg)
	if _, err := kc.debugPod(execOnlyThread, nil, starlark.Tuple{starlark.String("api-0")}, []starlark.Tuple{
		{starlark.String("copy_to"), starlark.String("api-debug-copy")},
	}); err == nil {
		t.Fatal("expected debug_pod copy_to permission error when k8s.write is denied")
	}

	th := newAdminPermThread(t, "allow-debug-pod")

	// 2. Ephemeral container attach mode
	ephVal, err := kc.debugPod(th, nil, starlark.Tuple{starlark.String("api-0")}, []starlark.Tuple{
		{starlark.String("target_container"), starlark.String("app")},
		{starlark.String("command"), starlark.String("id")},
	})
	if err != nil {
		t.Fatalf("debug_pod ephemeral failed: %v", err)
	}
	ephSt := ephVal.(*starlarkstruct.Struct)
	if structAttr(t, ephSt, "pod") != starlark.String("api-0") {
		t.Fatalf("expected pod=api-0, got %v", ephSt)
	}
	if structAttr(t, ephSt, "copied_from") != starlark.String("") || structAttr(t, ephSt, "cleaned_up") != starlark.False {
		t.Fatalf("unexpected ephemeral copied_from/cleaned_up: %v", ephSt)
	}

	// 3. Copy mode with command -> cleanup defaults to True, NodeName cleared, ShareProcessNamespace=True
	copyVal, err := kc.debugPod(th, nil, starlark.Tuple{starlark.String("api-0")}, []starlark.Tuple{
		{starlark.String("copy_to"), starlark.String("api-copy-1")},
		{starlark.String("share_processes"), starlark.True},
		{starlark.String("command"), starlark.String("ps aux")},
	})
	if err != nil {
		t.Fatalf("debug_pod copy_to failed: %v", err)
	}
	copySt := copyVal.(*starlarkstruct.Struct)
	if structAttr(t, copySt, "pod") != starlark.String("api-copy-1") ||
		structAttr(t, copySt, "copied_from") != starlark.String("api-0") ||
		structAttr(t, copySt, "cleaned_up") != starlark.True {
		t.Fatalf("unexpected copy_to struct: %v", copySt)
	}
	if sawCloneSpec == nil {
		t.Fatal("expected clone pod creation")
	}
	if sawCloneSpec.Spec.NodeName != "" {
		t.Fatalf("expected clone NodeName cleared, got %q", sawCloneSpec.Spec.NodeName)
	}
	if len(sawCloneSpec.Spec.EphemeralContainers) != 0 {
		t.Fatalf("expected clone EphemeralContainers stripped, got %+v", sawCloneSpec.Spec.EphemeralContainers)
	}
	if sawCloneSpec.Spec.ShareProcessNamespace == nil || !*sawCloneSpec.Spec.ShareProcessNamespace {
		t.Fatalf("expected ShareProcessNamespace=true, got %+v", sawCloneSpec.Spec.ShareProcessNamespace)
	}
	if sawCloneSpec.Labels["app"] != "" || sawCloneSpec.Labels["starkite.io/debug-copy-of"] != "api-0" {
		t.Fatalf("expected stripped source workload labels and copy tracking label, got %+v", sawCloneSpec.Labels)
	}
	if _, getErr := cs.CoreV1().Pods("prod").Get(context.Background(), "api-copy-1", metav1.GetOptions{}); !apierrors.IsNotFound(getErr) {
		t.Fatalf("expected clone pod to be cleaned up, got err=%v", getErr)
	}

	// 4. Copy mode without command -> cleanup defaults to False so interactive pod remains
	keepVal, err := kc.debugPod(th, nil, starlark.Tuple{starlark.String("api-0")}, []starlark.Tuple{
		{starlark.String("copy_to"), starlark.String("api-copy-keep")},
	})
	if err != nil {
		t.Fatalf("debug_pod copy_to keep failed: %v", err)
	}
	keepSt := keepVal.(*starlarkstruct.Struct)
	if structAttr(t, keepSt, "cleaned_up") != starlark.False {
		t.Fatalf("expected cleaned_up=False without command, got %v", keepSt)
	}
	if _, getErr := cs.CoreV1().Pods("prod").Get(context.Background(), "api-copy-keep", metav1.GetOptions{}); getErr != nil {
		t.Fatalf("expected kept clone pod to remain, got %v", getErr)
	}

	// 5. Explicit cleanup=False overrides command default
	noCleanVal, err := kc.debugPod(th, nil, starlark.Tuple{starlark.String("api-0")}, []starlark.Tuple{
		{starlark.String("copy_to"), starlark.String("api-copy-noclean")},
		{starlark.String("command"), starlark.String("uname -a")},
		{starlark.String("cleanup"), starlark.False},
	})
	if err != nil {
		t.Fatalf("debug_pod cleanup=False failed: %v", err)
	}
	if structAttr(t, noCleanVal.(*starlarkstruct.Struct), "cleaned_up") != starlark.False {
		t.Fatal("expected cleaned_up=False when cleanup=False")
	}
	if _, getErr := cs.CoreV1().Pods("prod").Get(context.Background(), "api-copy-noclean", metav1.GetOptions{}); getErr != nil {
		t.Fatalf("expected pod to remain when cleanup=False, got %v", getErr)
	}
}

func TestK8sDebugNode_CapabilityGate_HostMount_AndGuaranteedCleanupOnTimeout(t *testing.T) {
	withFastDebugPoll(t)

	cs := k8sfake.NewSimpleClientset()
	var createdPods []*corev1.Pod
	terminateDebugger := true

	cs.PrependReactor("create", "pods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		ca := action.(clienttesting.CreateAction)
		pod := ca.GetObject().(*corev1.Pod).DeepCopy()
		createdPods = append(createdPods, pod.DeepCopy())
		if terminateDebugger {
			pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
				Name: "debugger",
				State: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{ExitCode: 0},
				},
			}}
		}
		_ = cs.Tracker().Add(pod)
		return true, pod, nil
	})

	kc := &K8sClient{
		clientset: cs,
		resolver:  NewResolver(nil),
		namespace: "prod",
		restCfg:   &rest.Config{Host: "https://cluster.example.com:6443"},
	}

	// 1. Default SandboxNetPermissions denies k8s.admin and surfaces remediation hint
	sandboxTh := newTestPermThread(t, "sandbox-net-only", libkite.SandboxNetPermissions())
	_, denyErr := kc.debugNode(sandboxTh, nil, starlark.Tuple{starlark.String("worker-1")}, nil)
	if denyErr == nil {
		t.Fatal("expected debug_node to be denied under SandboxNetPermissions")
	}
	if !strings.Contains(denyErr.Error(), "k8s.admin") {
		t.Fatalf("expected denial to mention k8s.admin, got: %v", denyErr)
	}

	adminTh := newAdminPermThread(t, "allow-debug-node")

	// 2. Dry-run preview returns node/pod struct without creating pods
	dryClient := &K8sClient{
		clientset: cs,
		resolver:  NewResolver(nil),
		config:    &libkite.ModuleConfig{DryRun: true},
		restCfg:   &rest.Config{Host: "https://cluster.example.com:6443"},
	}
	dryVal, err := dryClient.debugNode(adminTh, nil, starlark.Tuple{starlark.String("worker-1")}, nil)
	if err != nil {
		t.Fatalf("dry-run debug_node failed: %v", err)
	}
	drySt := dryVal.(*starlarkstruct.Struct)
	if structAttr(t, drySt, "node") != starlark.String("worker-1") || structAttr(t, drySt, "cleaned_up") != starlark.True {
		t.Fatalf("unexpected dry-run debug_node struct: %v", drySt)
	}
	if len(createdPods) != 0 {
		t.Fatalf("expected no pods created during dry-run, got %d", len(createdPods))
	}

	// 3. Normal execution with positional image mounts host / at /host, privileged=true, HostPID/Network/IPC, and cleans up
	resVal, err := kc.debugNode(adminTh, nil, starlark.Tuple{starlark.String("Worker Node 01"), starlark.String("busybox")}, []starlark.Tuple{
		{starlark.String("command"), starlark.NewList([]starlark.Value{starlark.String("chroot"), starlark.String("/host")})},
		{starlark.String("namespace"), starlark.String("kube-system")},
	})
	if err != nil {
		t.Fatalf("debug_node failed: %v", err)
	}
	st := resVal.(*starlarkstruct.Struct)
	if structAttr(t, st, "cleaned_up") != starlark.True || structAttr(t, st, "namespace") != starlark.String("kube-system") {
		t.Fatalf("unexpected debug_node result: %v", st)
	}
	if len(createdPods) != 1 {
		t.Fatalf("expected 1 created node debug pod, got %d", len(createdPods))
	}
	spec := createdPods[0].Spec
	if spec.NodeName != "Worker Node 01" || !spec.HostPID || !spec.HostNetwork || !spec.HostIPC {
		t.Fatalf("expected host namespaces & nodeName, got %+v", spec)
	}
	if len(spec.Containers) != 1 || spec.Containers[0].Image != "busybox" || spec.Containers[0].SecurityContext == nil || !*spec.Containers[0].SecurityContext.Privileged {
		t.Fatalf("expected privileged busybox debugger container, got %+v", spec.Containers)
	}
	if len(spec.Volumes) != 1 || spec.Volumes[0].HostPath == nil || spec.Volumes[0].HostPath.Path != "/" ||
		len(spec.Containers[0].VolumeMounts) != 1 || spec.Containers[0].VolumeMounts[0].MountPath != "/host" {
		t.Fatalf("expected host / -> /host mount, got volumes=%+v mounts=%+v", spec.Volumes, spec.Containers[0].VolumeMounts)
	}
	if _, getErr := cs.CoreV1().Pods("kube-system").Get(context.Background(), createdPods[0].Name, metav1.GetOptions{}); !apierrors.IsNotFound(getErr) {
		t.Fatalf("expected node debug pod deleted after success, got err=%v", getErr)
	}

	// 4. Timeout/cancel STILL triggers guaranteed WithoutCancel cleanup
	terminateDebugger = false
	_, timeoutErr := kc.debugNode(adminTh, nil, starlark.Tuple{starlark.String("worker-2")}, []starlark.Tuple{
		{starlark.String("command"), starlark.String("sleep 60")},
		{starlark.String("timeout"), starlark.String("30ms")},
	})
	if timeoutErr == nil {
		t.Fatal("expected timeout error when debug container never finishes")
	}
	if len(createdPods) != 2 {
		t.Fatalf("expected second node debug pod to have been created, got %d", len(createdPods))
	}
	if _, getErr := cs.CoreV1().Pods("default").Get(context.Background(), createdPods[1].Name, metav1.GetOptions{}); !apierrors.IsNotFound(getErr) {
		t.Fatalf("expected WithoutCancel cleanup to delete timed-out pod %q, got err=%v", createdPods[1].Name, getErr)
	}
}

func TestK8sCleanupDebugPod_WaitsThroughTerminating(t *testing.T) {
	withFastDebugPoll(t)

	termPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "term-pod", Namespace: "default"},
	}
	cs := k8sfake.NewSimpleClientset(termPod)

	var sawGrace int64 = -1
	cs.PrependReactor("delete", "pods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		da := action.(clienttesting.DeleteAction)
		if g := da.GetDeleteOptions().GracePeriodSeconds; g != nil {
			sawGrace = *g
		}
		return true, nil, nil
	})

	getCalls := 0
	cs.PrependReactor("get", "pods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		getCalls++
		if getCalls < 3 {
			return true, termPod.DeepCopy(), nil
		}
		return true, nil, apierrors.NewNotFound(corev1.Resource("pods"), "term-pod")
	})

	if !cleanupDebugPod(context.Background(), cs, "default", "term-pod") {
		t.Fatal("expected cleanupDebugPod to return true once pod disappears")
	}
	if sawGrace != 5 {
		t.Fatalf("expected Delete grace period 5s, got %d", sawGrace)
	}
	if getCalls != 3 {
		t.Fatalf("expected cleanupDebugPod to poll until 3rd Get NotFound, got %d gets", getCalls)
	}
}

func TestK8sTriage_DiagnosticsAndGuidance(t *testing.T) {
	healthyPod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "web-ok", "namespace": "prod", "uid": "uid-ok", "labels": map[string]any{"app": "api"}},
		"status": map[string]any{
			"phase": "Running",
			"conditions": []any{
				map[string]any{"type": "Ready", "status": "True"},
			},
			"containerStatuses": []any{
				map[string]any{"name": "app", "ready": true, "restartCount": int64(0), "state": map[string]any{"running": map[string]any{}}},
			},
		},
	}}

	oomPod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "oom-pod", "namespace": "prod", "uid": "uid-oom", "labels": map[string]any{"app": "oom"}},
		"status": map[string]any{
			"phase": "Running",
			"conditions": []any{
				map[string]any{"type": "Ready", "status": "False"},
			},
			"containerStatuses": []any{
				map[string]any{
					"name":         "worker",
					"ready":        false,
					"restartCount": int64(2),
					"lastState": map[string]any{
						"terminated": map[string]any{"reason": "OOMKilled", "exitCode": int64(137)},
					},
					"state": map[string]any{
						"waiting": map[string]any{"reason": "CrashLoopBackOff"},
					},
				},
			},
		},
	}}

	crashPod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "api-crash", "namespace": "prod", "uid": "uid-crash", "labels": map[string]any{"app": "api"}},
		"status": map[string]any{
			"phase": "Running",
			"conditions": []any{
				map[string]any{"type": "Ready", "status": "False"},
			},
			"containerStatuses": []any{
				map[string]any{
					"name":         "app",
					"ready":        false,
					"restartCount": int64(4),
					"lastState": map[string]any{
						"terminated": map[string]any{"reason": "Error", "exitCode": int64(42)},
					},
					"state": map[string]any{
						"waiting": map[string]any{"reason": "CrashLoopBackOff"},
					},
				},
			},
		},
	}}

	schedPod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "pending-pod", "namespace": "prod", "uid": "uid-pending"},
		"status": map[string]any{
			"phase": "Pending",
			"conditions": []any{
				map[string]any{
					"type":    "PodScheduled",
					"status":  "False",
					"reason":  "Unschedulable",
					"message": "0/2 nodes are available: Insufficient memory",
				},
			},
		},
	}}

	mountPod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "mount-pod", "namespace": "prod", "uid": "uid-mount"},
		"status": map[string]any{
			"phase": "Pending",
			"conditions": []any{
				map[string]any{"type": "Ready", "status": "False"},
			},
		},
	}}

	probePod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "probe-pod", "namespace": "prod", "uid": "uid-probe"},
		"status": map[string]any{
			"phase": "Running",
			"conditions": []any{
				map[string]any{"type": "Ready", "status": "False"},
			},
		},
	}}

	apiDeploy := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "api", "namespace": "prod"},
		"spec": map[string]any{
			"selector": map[string]any{"matchLabels": map[string]any{"app": "api"}},
		},
	}}
	emptyDeploy := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "empty", "namespace": "prod"},
		"spec": map[string]any{
			"selector": map[string]any{"matchLabels": map[string]any{"app": "missing"}},
		},
	}}

	mountEv := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata": map[string]any{"name": "mount-ev-1", "namespace": "prod"},
		"involvedObject": map[string]any{
			"kind": "Pod", "name": "mount-pod", "namespace": "prod", "uid": "uid-mount",
		},
		"type":    "Warning",
		"reason":  "FailedMount",
		"message": "MountVolume.SetUp failed for volume \"cfg\": configmap \"missing\" not found",
	}}
	probeEv := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata": map[string]any{"name": "probe-ev-1", "namespace": "prod"},
		"involvedObject": map[string]any{
			"kind": "Pod", "name": "probe-pod", "namespace": "prod", "uid": "uid-probe",
		},
		"type":    "Warning",
		"reason":  "Unhealthy",
		"message": "Liveness probe failed: HTTP probe failed with statuscode: 500",
	}}

	dyn := newPhase3DynamicClient(healthyPod, oomPod, crashPod, schedPod, mountPod, probePod, apiDeploy, emptyDeploy, mountEv, probeEv)
	cs := k8sfake.NewSimpleClientset()
	kc := &K8sClient{
		clientset: cs,
		dynClient: dyn,
		resolver:  NewResolver(nil),
		namespace: "prod",
		restCfg:   &rest.Config{Host: "https://cluster.example.com:6443"},
	}
	th := newAdminPermThread(t, "test-triage")

	// 1. Healthy pod
	v, err := kc.triage(th, nil, starlark.Tuple{starlark.String("pod"), starlark.String("web-ok")}, nil)
	if err != nil {
		t.Fatalf("triage healthy failed: %v", err)
	}
	st := v.(*starlarkstruct.Struct)
	if structAttr(t, st, "is_healthy") != starlark.True || structAttr(t, st, "primary_reason") != starlark.String("Healthy") {
		t.Fatalf("expected healthy triage result, got %v", st)
	}

	// 2. OOMKilled pod
	v, err = kc.triage(th, nil, starlark.Tuple{starlark.String("pod/oom-pod")}, nil)
	if err != nil {
		t.Fatalf("triage oom failed: %v", err)
	}
	st = v.(*starlarkstruct.Struct)
	if structAttr(t, st, "is_healthy") != starlark.False ||
		structAttr(t, st, "primary_reason") != starlark.String("OOMKilled") ||
		structAttr(t, st, "exit_code") != starlark.MakeInt(137) ||
		structAttr(t, st, "restart_count") != starlark.MakeInt(2) {
		t.Fatalf("unexpected OOMKilled triage result: %v", st)
	}

	// 3. Deployment resolution selects unhealthiest pod (api-crash over web-ok) + captures previous_logs
	v, err = kc.triage(th, nil, starlark.Tuple{starlark.String("deploy/api")}, nil)
	if err != nil {
		t.Fatalf("triage deploy/api failed: %v", err)
	}
	st = v.(*starlarkstruct.Struct)
	if structAttr(t, st, "name") != starlark.String("api-crash") ||
		structAttr(t, st, "primary_reason") != starlark.String("CrashLoopBackOff") ||
		structAttr(t, st, "exit_code") != starlark.MakeInt(42) ||
		structAttr(t, st, "restart_count") != starlark.MakeInt(4) {
		t.Fatalf("unexpected deploy/api triage result: %v", st)
	}
	prevLogs, _ := starlark.AsString(structAttr(t, st, "previous_logs"))
	if prevLogs == "" {
		t.Fatal("expected non-empty previous_logs from k8sfake GetLogs for CrashLoopBackOff")
	}

	// 4. Unschedulable pod
	v, err = kc.triage(th, nil, starlark.Tuple{starlark.String("pod"), starlark.String("pending-pod")}, nil)
	if err != nil {
		t.Fatalf("triage pending-pod failed: %v", err)
	}
	st = v.(*starlarkstruct.Struct)
	if structAttr(t, st, "primary_reason") != starlark.String("Unschedulable") {
		t.Fatalf("expected Unschedulable, got %v", st)
	}

	// 5. FailedMount event diagnosis
	v, err = kc.triage(th, nil, starlark.Tuple{starlark.String("pod"), starlark.String("mount-pod")}, nil)
	if err != nil {
		t.Fatalf("triage mount-pod failed: %v", err)
	}
	st = v.(*starlarkstruct.Struct)
	if structAttr(t, st, "primary_reason") != starlark.String("FailedMount") {
		t.Fatalf("expected FailedMount, got %v", st)
	}
	evs := structAttr(t, st, "events").(*starlark.List)
	if evs.Len() == 0 {
		t.Fatal("expected Warning event attached to FailedMount triage")
	}

	// 6. ProbeFailed event diagnosis
	v, err = kc.triage(th, nil, starlark.Tuple{starlark.String("pod"), starlark.String("probe-pod")}, nil)
	if err != nil {
		t.Fatalf("triage probe-pod failed: %v", err)
	}
	st = v.(*starlarkstruct.Struct)
	if structAttr(t, st, "primary_reason") != starlark.String("ProbeFailed") ||
		structAttr(t, st, "failed_probe") != starlark.String("liveness") {
		t.Fatalf("expected ProbeFailed/liveness, got %v", st)
	}

	// 7. NoPodsFound
	v, err = kc.triage(th, nil, starlark.Tuple{starlark.String("Deployment"), starlark.String("empty")}, nil)
	if err != nil {
		t.Fatalf("triage empty deploy failed: %v", err)
	}
	if structAttr(t, v.(*starlarkstruct.Struct), "primary_reason") != starlark.String("NoPodsFound") {
		t.Fatalf("expected NoPodsFound, got %v", v)
	}
}
