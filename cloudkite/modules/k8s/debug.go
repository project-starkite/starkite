package k8s

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/project-starkite/starkite/libkite"
)

var debugPollInterval = 400 * time.Millisecond

func parseCommandArg(op string, command starlark.Value) ([]string, error) {
	if command == nil || command == starlark.None {
		return nil, nil
	}
	switch v := command.(type) {
	case starlark.String:
		return []string{"/bin/sh", "-c", string(v)}, nil
	case *starlark.List:
		cmd := make([]string, 0, v.Len())
		for i := range v.Len() {
			s, ok := starlark.AsString(v.Index(i))
			if !ok {
				return nil, fmt.Errorf("%s: command list elements must be strings", op)
			}
			cmd = append(cmd, s)
		}
		return cmd, nil
	default:
		return nil, fmt.Errorf("%s: command must be string or list, got %s", op, command.Type())
	}
}

func sanitizeDNS1123Label(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	prevDash := false
	for i := range len(s) {
		ch := s[i]
		isAlphaNum := (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')
		if isAlphaNum {
			b.WriteByte(ch)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "node"
	}
	if len(out) > 40 {
		out = strings.TrimRight(out[:40], "-")
	}
	return out
}

func readDebugContainerLogs(ctx context.Context, clientset kubernetes.Interface, ns, podName, containerName string) string {
	logCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	logReq := clientset.CoreV1().Pods(ns).GetLogs(podName, &corev1.PodLogOptions{
		Container: containerName,
	})
	stream, err := logReq.Stream(logCtx)
	if err != nil {
		return ""
	}
	defer stream.Close()
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, io.LimitReader(stream, defaultLogLimitBytes))
	return buf.String()
}

func inspectContainerStatuses(statuses []corev1.ContainerStatus, containerName string) (found bool, terminated *corev1.ContainerStateTerminated, running bool, failReason, failMsg string) {
	for i := range statuses {
		cs := &statuses[i]
		if cs.Name != containerName {
			continue
		}
		found = true
		if cs.State.Waiting != nil {
			switch cs.State.Waiting.Reason {
			case "ErrImagePull", "ImagePullBackOff", "CreateContainerConfigError", "InvalidImageName", "RunContainerError":
				return true, nil, false, cs.State.Waiting.Reason, cs.State.Waiting.Message
			}
		}
		if cs.State.Terminated != nil {
			return true, cs.State.Terminated, false, "", ""
		}
		if cs.State.Running != nil {
			return true, nil, true, "", ""
		}
	}
	return false, nil, false, "", ""
}

func pollDebugContainer(ctx context.Context, clientset kubernetes.Interface, op, ns, podName, containerName string, ephemeral bool, waitForTermination bool) (string, int, error) {
	ticker := time.NewTicker(debugPollInterval)
	defer ticker.Stop()

	checkOnce := func() (done bool, stdout string, exitCode int, err error) {
		currentPod, getErr := clientset.CoreV1().Pods(ns).Get(ctx, podName, metav1.GetOptions{})
		if getErr != nil {
			if ctx.Err() != nil {
				return false, "", 0, fmt.Errorf("%s: canceled waiting for container %q: %w", op, containerName, ctx.Err())
			}
			if apierrors.IsNotFound(getErr) || apierrors.IsForbidden(getErr) || apierrors.IsUnauthorized(getErr) {
				return false, "", 0, fmt.Errorf("%s: get pod %q: %w", op, podName, getErr)
			}
			return false, "", 0, nil
		}

		statuses := currentPod.Status.ContainerStatuses
		if ephemeral {
			statuses = currentPod.Status.EphemeralContainerStatuses
		}
		found, terminated, running, failReason, failMsg := inspectContainerStatuses(statuses, containerName)
		if !found {
			return false, "", 0, nil
		}
		if failReason != "" {
			if failMsg != "" {
				return false, "", 0, fmt.Errorf("%s: container %q %s: %s", op, containerName, failReason, failMsg)
			}
			return false, "", 0, fmt.Errorf("%s: container %q %s", op, containerName, failReason)
		}
		if terminated != nil {
			logs := readDebugContainerLogs(ctx, clientset, ns, podName, containerName)
			return true, logs, int(terminated.ExitCode), nil
		}
		if running && !waitForTermination {
			logs := readDebugContainerLogs(ctx, clientset, ns, podName, containerName)
			return true, logs, 0, nil
		}
		return false, "", 0, nil
	}

	if done, stdout, exitCode, err := checkOnce(); done || err != nil {
		return stdout, exitCode, err
	}

	for {
		select {
		case <-ctx.Done():
			return "", 0, fmt.Errorf("%s: timeout waiting for container %q: %w", op, containerName, ctx.Err())
		case <-ticker.C:
		}
		if done, stdout, exitCode, err := checkOnce(); done || err != nil {
			return stdout, exitCode, err
		}
	}
}

func cleanupDebugPod(parentCtx context.Context, clientset kubernetes.Interface, ns, podName string) bool {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(parentCtx), 45*time.Second)
	defer cancel()

	grace := int64(5)
	if err := clientset.CoreV1().Pods(ns).Delete(cleanCtx, podName, metav1.DeleteOptions{
		GracePeriodSeconds: &grace,
	}); err != nil {
		return apierrors.IsNotFound(err)
	}

	ticker := time.NewTicker(debugPollInterval)
	defer ticker.Stop()
	for {
		if _, getErr := clientset.CoreV1().Pods(ns).Get(cleanCtx, podName, metav1.GetOptions{}); apierrors.IsNotFound(getErr) {
			return true
		}
		select {
		case <-cleanCtx.Done():
			return false
		case <-ticker.C:
		}
	}
}

// debugPod attaches an ephemeral container or creates a cloned debug pod copy (zero-shell diagnostics).
// Signature: k8s.debug_pod(name, image="nicolaka/netshoot", target_container="", command=None, copy_to="", share_processes=False, cleanup=None, namespace="", timeout="3m")
// Returns: struct(stdout=str, stderr=str, code=int, container=str, pod=str, copied_from=str, cleaned_up=bool)
func (c *K8sClient) debugPod(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "exec", "exec", c.permResource()); err != nil {
		return nil, err
	}

	var command starlark.Value
	filteredKwargs := filterKwargValue(kwargs, "command", &command)
	remaining := args
	if command == nil && len(args) > 3 {
		command = args[3]
		remaining = args[:3]
	}

	var cleanupVal starlark.Value
	filteredKwargs = filterKwargValue(filteredKwargs, "cleanup", &cleanupVal)

	var p struct {
		Name            string `name:"name" position:"0" required:"true"`
		Image           string `name:"image" position:"1"`
		TargetContainer string `name:"target_container" position:"2"`
		CopyTo          string `name:"copy_to"`
		ShareProcesses  bool   `name:"share_processes"`
		Namespace       string `name:"namespace"`
		Timeout         string `name:"timeout"`
	}
	p.Image = "nicolaka/netshoot"
	p.Timeout = "3m"
	if err := startype.Args(remaining, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}
	if p.Image == "" {
		p.Image = "nicolaka/netshoot"
	}
	if p.Timeout == "" {
		p.Timeout = "3m"
	}

	cmd, err := parseCommandArg("k8s.debug_pod", command)
	if err != nil {
		return nil, err
	}

	shouldCleanup := len(cmd) > 0
	if cleanupVal != nil && cleanupVal != starlark.None {
		b, ok := cleanupVal.(starlark.Bool)
		if !ok {
			return nil, fmt.Errorf("k8s.debug_pod: cleanup must be bool or None, got %s", cleanupVal.Type())
		}
		shouldCleanup = bool(b)
	}

	ns := c.effectiveNamespace(p.Namespace)

	clientset, err := c.getClientset()
	if err != nil {
		return nil, fmt.Errorf("k8s.debug_pod: %w", err)
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.debug_pod: %w", err)
	}
	defer cancel()

	debugContainerName := fmt.Sprintf("debugger-%d", time.Now().UnixNano()%1000000)

	// Pod-copy mode: clone original Pod spec with clean scheduling/metadata and debug container.
	if p.CopyTo != "" {
		if err := libkite.Check(thread, "k8s", "write", "debug_pod", c.permResource()); err != nil {
			return nil, err
		}

		srcPod, getErr := clientset.CoreV1().Pods(ns).Get(ctx, p.Name, metav1.GetOptions{})
		if getErr != nil {
			return nil, fmt.Errorf("k8s.debug_pod: get pod %q: %w", p.Name, getErr)
		}

		if c.isDryRun(false) {
			return newK8sStruct(starlark.StringDict{
				"stdout":      starlark.String(""),
				"stderr":      starlark.String(""),
				"code":        starlark.MakeInt(0),
				"container":   starlark.String(debugContainerName),
				"pod":         starlark.String(p.CopyTo),
				"copied_from": starlark.String(p.Name),
				"cleaned_up":  starlark.Bool(shouldCleanup),
			}), nil
		}

		cloneSpec := srcPod.Spec.DeepCopy()
		cloneSpec.NodeName = ""
		cloneSpec.EphemeralContainers = nil
		if p.ShareProcesses {
			share := true
			cloneSpec.ShareProcessNamespace = &share
		}
		if len(cmd) > 0 {
			cloneSpec.RestartPolicy = corev1.RestartPolicyNever
		}
		cloneSpec.Containers = append(cloneSpec.Containers, corev1.Container{
			Name:                     debugContainerName,
			Image:                    p.Image,
			Command:                  cmd,
			ImagePullPolicy:          corev1.PullIfNotPresent,
			TerminationMessagePolicy: corev1.TerminationMessageReadFile,
			Stdin:                    len(cmd) == 0,
			TTY:                      len(cmd) == 0,
		})

		clone := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      p.CopyTo,
				Namespace: ns,
				Labels: map[string]string{
					"app.kubernetes.io/managed-by": "starkite",
					"starkite.io/debug-copy-of":    p.Name,
				},
			},
			Spec: *cloneSpec,
		}

		stdout, exitCode, cleanedUp, cloneErr := func() (out string, code int, cleaned bool, runErr error) {
			if _, createErr := clientset.CoreV1().Pods(ns).Create(ctx, clone, metav1.CreateOptions{}); createErr != nil {
				return "", 0, false, fmt.Errorf("k8s.debug_pod: create cloned pod %q: %w", p.CopyTo, createErr)
			}
			if shouldCleanup {
				defer func() {
					cleaned = cleanupDebugPod(ctx, clientset, ns, p.CopyTo)
				}()
			}
			out, code, runErr = pollDebugContainer(ctx, clientset, "k8s.debug_pod", ns, p.CopyTo, debugContainerName, false, len(cmd) > 0)
			return out, code, cleaned, runErr
		}()
		if cloneErr != nil {
			return nil, cloneErr
		}

		return newK8sStruct(starlark.StringDict{
			"stdout":      starlark.String(stdout),
			"stderr":      starlark.String(""),
			"code":        starlark.MakeInt(exitCode),
			"container":   starlark.String(debugContainerName),
			"pod":         starlark.String(p.CopyTo),
			"copied_from": starlark.String(p.Name),
			"cleaned_up":  starlark.Bool(cleanedUp),
		}), nil
	}

	// Ephemeral container attach mode
	pod, err := clientset.CoreV1().Pods(ns).Get(ctx, p.Name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("k8s.debug_pod: get pod %q: %w", p.Name, err)
	}

	if c.isDryRun(false) {
		return newK8sStruct(starlark.StringDict{
			"stdout":      starlark.String(""),
			"stderr":      starlark.String(""),
			"code":        starlark.MakeInt(0),
			"container":   starlark.String(debugContainerName),
			"pod":         starlark.String(p.Name),
			"copied_from": starlark.String(""),
			"cleaned_up":  starlark.False,
		}), nil
	}

	ec := corev1.EphemeralContainer{
		TargetContainerName: p.TargetContainer,
		EphemeralContainerCommon: corev1.EphemeralContainerCommon{
			Name:                     debugContainerName,
			Image:                    p.Image,
			Command:                  cmd,
			ImagePullPolicy:          corev1.PullIfNotPresent,
			TerminationMessagePolicy: corev1.TerminationMessageReadFile,
		},
	}

	pod.Spec.EphemeralContainers = append(pod.Spec.EphemeralContainers, ec)
	_, err = clientset.CoreV1().Pods(ns).UpdateEphemeralContainers(ctx, p.Name, pod, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("k8s.debug_pod: inject ephemeral container: %w", err)
	}

	stdout, exitCode, err := pollDebugContainer(ctx, clientset, "k8s.debug_pod", ns, p.Name, debugContainerName, true, len(cmd) > 0)
	if err != nil {
		return nil, err
	}

	return newK8sStruct(starlark.StringDict{
		"stdout":      starlark.String(stdout),
		"stderr":      starlark.String(""),
		"code":        starlark.MakeInt(exitCode),
		"container":   starlark.String(debugContainerName),
		"pod":         starlark.String(p.Name),
		"copied_from": starlark.String(""),
		"cleaned_up":  starlark.False,
	}), nil
}

// debugNode creates a privileged host-debugging Pod on the specified node and guarantees cleanup.
// Signature: k8s.debug_node(node, image="ubuntu", command=None, namespace="default", timeout="3m")
// Returns: struct(stdout=str, stderr=str, code=int, pod=str, node=str, namespace=str, cleaned_up=bool)
func (c *K8sClient) debugNode(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "admin", "debug_node", c.permResource()); err != nil {
		return nil, err
	}

	var command starlark.Value
	filteredKwargs := filterKwargValue(kwargs, "command", &command)
	remaining := args
	if command == nil && len(args) > 2 {
		command = args[2]
		remaining = args[:2]
	}

	var p struct {
		Node      string `name:"node" position:"0" required:"true"`
		Image     string `name:"image" position:"1"`
		Namespace string `name:"namespace"`
		Timeout   string `name:"timeout"`
	}
	p.Image = "ubuntu"
	p.Namespace = "default"
	p.Timeout = "3m"
	if err := startype.Args(remaining, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Node) == "" {
		return nil, fmt.Errorf("k8s.debug_node: node must be non-empty")
	}
	if p.Image == "" {
		p.Image = "ubuntu"
	}
	if p.Namespace == "" {
		p.Namespace = "default"
	}
	if p.Timeout == "" {
		p.Timeout = "3m"
	}

	cmd, err := parseCommandArg("k8s.debug_node", command)
	if err != nil {
		return nil, err
	}

	clientset, err := c.getClientset()
	if err != nil {
		return nil, fmt.Errorf("k8s.debug_node: %w", err)
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.debug_node: %w", err)
	}
	defer cancel()

	podName := fmt.Sprintf("node-debugger-%s-%d", sanitizeDNS1123Label(p.Node), time.Now().UnixNano()%100000)

	if c.isDryRun(false) {
		return newK8sStruct(starlark.StringDict{
			"stdout":     starlark.String(""),
			"stderr":     starlark.String(""),
			"code":       starlark.MakeInt(0),
			"pod":        starlark.String(podName),
			"node":       starlark.String(p.Node),
			"namespace":  starlark.String(p.Namespace),
			"cleaned_up": starlark.True,
		}), nil
	}

	priv := true
	hostPathDir := corev1.HostPathDirectory
	nodePod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: p.Namespace,
			Labels: map[string]string{
				"app.kubernetes.io/managed-by": "starkite",
				"starkite.io/debug-node":       sanitizeDNS1123Label(p.Node),
			},
		},
		Spec: corev1.PodSpec{
			NodeName:      p.Node,
			HostPID:       true,
			HostNetwork:   true,
			HostIPC:       true,
			RestartPolicy: corev1.RestartPolicyNever,
			Tolerations:   []corev1.Toleration{{Operator: corev1.TolerationOpExists}},
			Volumes: []corev1.Volume{
				{
					Name: "host-root",
					VolumeSource: corev1.VolumeSource{
						HostPath: &corev1.HostPathVolumeSource{
							Path: "/",
							Type: &hostPathDir,
						},
					},
				},
			},
			Containers: []corev1.Container{
				{
					Name:                     "debugger",
					Image:                    p.Image,
					Command:                  cmd,
					ImagePullPolicy:          corev1.PullIfNotPresent,
					TerminationMessagePolicy: corev1.TerminationMessageReadFile,
					Stdin:                    len(cmd) == 0,
					TTY:                      len(cmd) == 0,
					SecurityContext: &corev1.SecurityContext{
						Privileged: &priv,
					},
					VolumeMounts: []corev1.VolumeMount{
						{
							Name:      "host-root",
							MountPath: "/host",
						},
					},
				},
			},
		},
	}

	stdout, exitCode, cleanedUp, runErr := func() (out string, code int, cleaned bool, pollErr error) {
		if _, createErr := clientset.CoreV1().Pods(p.Namespace).Create(ctx, nodePod, metav1.CreateOptions{}); createErr != nil {
			return "", 0, false, fmt.Errorf("k8s.debug_node: create pod %q: %w", podName, createErr)
		}
		// Unconditional defer cleanup using WithoutCancel ensures privileged node pods are never orphaned.
		defer func() {
			cleaned = cleanupDebugPod(ctx, clientset, p.Namespace, podName)
		}()
		out, code, pollErr = pollDebugContainer(ctx, clientset, "k8s.debug_node", p.Namespace, podName, "debugger", false, len(cmd) > 0)
		return out, code, cleaned, pollErr
	}()
	if runErr != nil {
		return nil, runErr
	}

	return newK8sStruct(starlark.StringDict{
		"stdout":     starlark.String(stdout),
		"stderr":     starlark.String(""),
		"code":       starlark.MakeInt(exitCode),
		"pod":        starlark.String(podName),
		"node":       starlark.String(p.Node),
		"namespace":  starlark.String(p.Namespace),
		"cleaned_up": starlark.Bool(cleanedUp),
	}), nil
}
