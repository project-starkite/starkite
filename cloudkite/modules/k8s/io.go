package k8s

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/client-go/transport/spdy"
	utilexec "k8s.io/client-go/util/exec"
)

const defaultLogLimitBytes int64 = 10 << 20

func shouldFallbackTransport(err error) bool {
	return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
}

func (c *K8sClient) newRemoteExecutor(method string, reqURL *url.URL) (remotecommand.Executor, error) {
	if reqURL == nil {
		return nil, fmt.Errorf("request URL is nil")
	}
	spdyExec, spdyErr := remotecommand.NewSPDYExecutor(c.restCfg, method, reqURL)
	wsExec, wsErr := remotecommand.NewWebSocketExecutor(c.restCfg, http.MethodGet, reqURL.String())
	if wsErr != nil {
		if spdyErr != nil {
			return nil, fmt.Errorf("websocket executor (%v); spdy executor (%w)", wsErr, spdyErr)
		}
		return spdyExec, nil
	}
	if spdyErr != nil {
		return wsExec, nil
	}
	return remotecommand.NewFallbackExecutor(wsExec, spdyExec, shouldFallbackTransport)
}

func (c *K8sClient) newPortForwardDialer(reqURL *url.URL) (httpstream.Dialer, error) {
	if reqURL == nil {
		return nil, fmt.Errorf("request URL is nil")
	}
	transport, upgrader, spdyErr := spdy.RoundTripperFor(c.restCfg)
	var spdyDialer httpstream.Dialer
	if spdyErr == nil {
		spdyDialer = spdy.NewDialer(upgrader, &http.Client{Transport: transport}, http.MethodPost, reqURL)
	}
	wsDialer, wsErr := portforward.NewSPDYOverWebsocketDialer(reqURL, c.restCfg)
	if wsErr != nil {
		if spdyErr != nil {
			return nil, fmt.Errorf("websocket dialer (%v); spdy dialer (%w)", wsErr, spdyErr)
		}
		return spdyDialer, nil
	}
	if spdyDialer == nil {
		return wsDialer, nil
	}
	return portforward.NewFallbackDialer(wsDialer, spdyDialer, shouldFallbackTransport), nil
}

func normalizeTargetKindAlias(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", "pod", "pods", "po":
		return "pod"
	case "svc", "service", "services":
		return "service"
	case "deploy", "deployment", "deployments":
		return "deployment"
	case "sts", "statefulset", "statefulsets":
		return "statefulset"
	case "ds", "daemonset", "daemonsets":
		return "daemonset"
	case "rs", "replicaset", "replicasets":
		return "replicaset"
	case "job", "jobs":
		return "job"
	default:
		return strings.ToLower(strings.TrimSpace(kind))
	}
}

func parseTargetKindName(rawName, explicitKind string) (string, string, error) {
	rawName = strings.TrimSpace(rawName)
	explicit := strings.TrimSpace(explicitKind)
	if strings.Contains(rawName, "/") {
		parts := strings.SplitN(rawName, "/", 2)
		if parts[0] == "" || parts[1] == "" {
			return "", "", fmt.Errorf("invalid target reference %q (expected kind/name)", rawName)
		}
		normPrefix := normalizeTargetKindAlias(parts[0])
		if explicit != "" {
			normExplicit := normalizeTargetKindAlias(explicit)
			if normPrefix != normExplicit {
				return "", "", fmt.Errorf("conflicting kinds %q and %q for target %q", explicit, parts[0], rawName)
			}
		}
		return normPrefix, parts[1], nil
	}
	return normalizeTargetKindAlias(explicit), rawName, nil
}

func (c *K8sClient) getTargetUnstructured(ctx context.Context, ns string, gvr schema.GroupVersionResource, canonicalKind, name string) (*unstructured.Unstructured, error) {
	if c.dynClient != nil {
		return c.dynClient.Resource(gvr).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
	}
	clientset, err := c.getClientset()
	if err != nil {
		return nil, err
	}
	var obj runtime.Object
	switch canonicalKind {
	case "pod":
		obj, err = clientset.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
	case "service":
		obj, err = clientset.CoreV1().Services(ns).Get(ctx, name, metav1.GetOptions{})
	case "deployment":
		obj, err = clientset.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	case "statefulset":
		obj, err = clientset.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
	case "daemonset":
		obj, err = clientset.AppsV1().DaemonSets(ns).Get(ctx, name, metav1.GetOptions{})
	case "replicaset":
		obj, err = clientset.AppsV1().ReplicaSets(ns).Get(ctx, name, metav1.GetOptions{})
	case "job":
		obj, err = clientset.BatchV1().Jobs(ns).Get(ctx, name, metav1.GetOptions{})
	default:
		return nil, fmt.Errorf("unsupported target kind %q", canonicalKind)
	}
	if err != nil {
		return nil, err
	}
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return nil, err
	}
	return &unstructured.Unstructured{Object: m}, nil
}

func (c *K8sClient) listPodsInNamespace(ctx context.Context, ns, labelSelector string) ([]unstructured.Unstructured, error) {
	opts := metav1.ListOptions{LabelSelector: labelSelector}
	if c.dynClient != nil {
		podGVR, _, _ := c.resolver.Resolve("pod")
		list, err := c.dynClient.Resource(podGVR).Namespace(ns).List(ctx, opts)
		if err != nil {
			return nil, err
		}
		return list.Items, nil
	}
	clientset, err := c.getClientset()
	if err != nil {
		return nil, err
	}
	podList, err := clientset.CoreV1().Pods(ns).List(ctx, opts)
	if err != nil {
		return nil, err
	}
	items := make([]unstructured.Unstructured, 0, len(podList.Items))
	for i := range podList.Items {
		m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&podList.Items[i])
		if err != nil {
			return nil, err
		}
		items = append(items, unstructured.Unstructured{Object: m})
	}
	return items, nil
}

func selectorFromTargetObj(targetKind, targetName string, obj *unstructured.Unstructured) (string, error) {
	if obj == nil {
		return "", fmt.Errorf("target object is nil")
	}
	if targetKind == "service" {
		if rawSel, ok, _ := nestedField(obj.Object, "spec", "selector"); ok {
			if m, ok := rawSel.(map[string]any); ok && len(m) > 0 {
				set := labels.Set{}
				for k, v := range m {
					if s, ok := v.(string); ok {
						set[k] = s
					}
				}
				if len(set) > 0 {
					return set.AsSelector().String(), nil
				}
			}
		}
		return "", fmt.Errorf("service %q has no pod selector", targetName)
	}
	if ml, ok, _ := nestedField(obj.Object, "spec", "selector", "matchLabels"); ok {
		if m, ok := ml.(map[string]any); ok && len(m) > 0 {
			set := labels.Set{}
			for k, v := range m {
				if s, ok := v.(string); ok {
					set[k] = s
				}
			}
			if len(set) > 0 {
				return set.AsSelector().String(), nil
			}
		}
	}
	if targetKind == "job" {
		return labels.Set{"batch.kubernetes.io/job-name": targetName}.AsSelector().String(), nil
	}
	return "", fmt.Errorf("%s %q has no pod selector", targetKind, targetName)
}

func (c *K8sClient) resolveTargetPods(ctx context.Context, ns, targetKind, targetName string) ([]unstructured.Unstructured, *unstructured.Unstructured, error) {
	gvr, _, rErr := c.resolver.Resolve(targetKind)
	if rErr != nil {
		return nil, nil, rErr
	}
	if targetKind == "pod" {
		podObj, err := c.getTargetUnstructured(ctx, ns, gvr, "pod", targetName)
		if err != nil {
			return nil, nil, err
		}
		return []unstructured.Unstructured{*podObj}, podObj, nil
	}

	targetObj, err := c.getTargetUnstructured(ctx, ns, gvr, targetKind, targetName)
	if err != nil {
		return nil, nil, err
	}
	sel, err := selectorFromTargetObj(targetKind, targetName, targetObj)
	if err != nil {
		return nil, nil, err
	}
	pods, err := c.listPodsInNamespace(ctx, ns, sel)
	if err != nil {
		return nil, nil, err
	}
	slices.SortFunc(pods, func(a, b unstructured.Unstructured) int {
		return strings.Compare(a.GetName(), b.GetName())
	})
	return pods, targetObj, nil
}

func podContainerNames(pod *unstructured.Unstructured) []string {
	if pod == nil {
		return nil
	}
	containers, ok, _ := unstructuredNestedSlice(pod.Object, "spec", "containers")
	if !ok {
		return nil
	}
	names := make([]string, 0, len(containers))
	for _, c := range containers {
		if cm, ok := c.(map[string]any); ok {
			if name, _ := cm["name"].(string); name != "" {
				names = append(names, name)
			}
		}
	}
	return names
}

func fetchPodContainerLog(ctx context.Context, clientset kubernetes.Interface, ns, podName, containerName string, baseOpts *corev1.PodLogOptions, limitBytes int64) (string, error) {
	opts := *baseOpts
	if containerName != "" {
		opts.Container = containerName
	}
	req := clientset.CoreV1().Pods(ns).GetLogs(podName, &opts)
	stream, err := req.Stream(ctx)
	if err != nil {
		return "", err
	}
	defer stream.Close()

	var reader io.Reader = stream
	if limitBytes > 0 {
		reader = io.LimitReader(stream, limitBytes)
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, reader); err != nil {
		return "", fmt.Errorf("read: %w", err)
	}
	return buf.String(), nil
}

// logs retrieves logs from a pod, workload/service target, or label selector.
// Signature: k8s.logs(name="", kind="", selector="", namespace="", container="", all_containers=False, tail=0, limit_bytes=10485760, since="", previous=False, timeout="")
func (c *K8sClient) logs(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Name          string `name:"name" position:"0"`
		Kind          string `name:"kind"`
		Selector      string `name:"selector"`
		Namespace     string `name:"namespace"`
		Container     string `name:"container"`
		AllContainers bool   `name:"all_containers"`
		Tail          int    `name:"tail"`
		LimitBytes    int64  `name:"limit_bytes"`
		Since         string `name:"since"`
		Previous      bool   `name:"previous"`
		Timeout       string `name:"timeout"`
	}
	p.LimitBytes = defaultLogLimitBytes
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}
	if p.LimitBytes < 0 {
		return nil, fmt.Errorf("k8s.logs: limit_bytes must be >= 0, got %d", p.LimitBytes)
	}
	if p.Name == "" && p.Selector == "" {
		return nil, fmt.Errorf("k8s.logs: either name or selector must be specified")
	}
	if p.Name != "" && p.Selector != "" {
		return nil, fmt.Errorf("k8s.logs: cannot specify both name %q and selector %q", p.Name, p.Selector)
	}
	if p.AllContainers && p.Container != "" {
		return nil, fmt.Errorf("k8s.logs: container %q and all_containers=True cannot both be set", p.Container)
	}

	ns := c.effectiveNamespace(p.Namespace)

	clientset, err := c.getClientset()
	if err != nil {
		return nil, fmt.Errorf("k8s.logs: %w", err)
	}

	opts := &corev1.PodLogOptions{
		Previous: p.Previous,
	}
	if p.Tail > 0 {
		lines := int64(p.Tail)
		opts.TailLines = &lines
	}
	if p.LimitBytes > 0 {
		limit := p.LimitBytes
		opts.LimitBytes = &limit
	}
	if p.Since != "" {
		d, err := time.ParseDuration(p.Since)
		if err != nil {
			return nil, fmt.Errorf("k8s.logs: invalid since %q: %w", p.Since, err)
		}
		secs := int64(d.Seconds())
		opts.SinceSeconds = &secs
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.logs: %w", err)
	}
	defer cancel()

	// Helper to collect logs for one pod (either single string or {container: str} dict)
	collectPod := func(pod *unstructured.Unstructured) (starlark.Value, error) {
		if !p.AllContainers {
			text, lErr := fetchPodContainerLog(ctx, clientset, ns, pod.GetName(), p.Container, opts, p.LimitBytes)
			if lErr != nil {
				return nil, lErr
			}
			return starlark.String(text), nil
		}
		cNames := podContainerNames(pod)
		cDict := starlark.NewDict(len(cNames))
		for _, cName := range cNames {
			text, lErr := fetchPodContainerLog(ctx, clientset, ns, pod.GetName(), cName, opts, p.LimitBytes)
			if lErr != nil {
				return nil, fmt.Errorf("pod %s container %s: %w", pod.GetName(), cName, lErr)
			}
			_ = cDict.SetKey(starlark.String(cName), starlark.String(text))
		}
		return cDict, nil
	}

	// Case 1: Label selector targeting multiple pods -> dict
	if p.Selector != "" {
		pods, listErr := c.listPodsInNamespace(ctx, ns, p.Selector)
		if listErr != nil {
			return nil, fmt.Errorf("k8s.logs: %w", listErr)
		}
		slices.SortFunc(pods, func(a, b unstructured.Unstructured) int {
			return strings.Compare(a.GetName(), b.GetName())
		})
		out := starlark.NewDict(len(pods))
		for i := range pods {
			val, cErr := collectPod(&pods[i])
			if cErr != nil {
				return nil, fmt.Errorf("k8s.logs: %w", cErr)
			}
			_ = out.SetKey(starlark.String(pods[i].GetName()), val)
		}
		return out, nil
	}

	targetKind, targetName, err := parseTargetKindName(p.Name, p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.logs: %w", err)
	}

	// Case 2: Direct single pod without all_containers -> fast path string (zero extra Get)
	if targetKind == "pod" && !p.AllContainers {
		text, lErr := fetchPodContainerLog(ctx, clientset, ns, targetName, p.Container, opts, p.LimitBytes)
		if lErr != nil {
			return nil, fmt.Errorf("k8s.logs: %w", lErr)
		}
		return starlark.String(text), nil
	}

	// Case 3: Direct pod with all_containers=True, or workload/service target
	pods, _, err := c.resolveTargetPods(ctx, ns, targetKind, targetName)
	if err != nil {
		return nil, fmt.Errorf("k8s.logs: %w", err)
	}
	if targetKind == "pod" {
		val, cErr := collectPod(&pods[0])
		if cErr != nil {
			return nil, fmt.Errorf("k8s.logs: %w", cErr)
		}
		return val, nil
	}

	out := starlark.NewDict(len(pods))
	for i := range pods {
		val, cErr := collectPod(&pods[i])
		if cErr != nil {
			return nil, fmt.Errorf("k8s.logs: %w", cErr)
		}
		_ = out.SetKey(starlark.String(pods[i].GetName()), val)
	}
	return out, nil
}

// logsFollow streams logs from a pod, calling handler for each line.
// Signature: k8s.logs_follow(name, namespace="", container="", handler=None, tail=0, timeout="")
func (c *K8sClient) logsFollow(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	// handler is starlark.Callable — extract from kwargs before startype
	var handler starlark.Callable
	filteredKwargs := filterKwargCallable(kwargs, "handler", &handler)

	var p struct {
		Name      string `name:"name" position:"0" required:"true"`
		Namespace string `name:"namespace"`
		Container string `name:"container"`
		Tail      int    `name:"tail"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(args, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}

	if handler == nil {
		return nil, fmt.Errorf("k8s.logs_follow: handler is required")
	}

	ns := c.effectiveNamespace(p.Namespace)

	clientset, err := c.getClientset()
	if err != nil {
		return nil, fmt.Errorf("k8s.logs_follow: %w", err)
	}

	logOpts := &corev1.PodLogOptions{
		Follow: true,
	}
	if p.Container != "" {
		logOpts.Container = p.Container
	}
	if p.Tail > 0 {
		lines := int64(p.Tail)
		logOpts.TailLines = &lines
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.logs_follow: %w", err)
	}
	defer cancel()

	req := clientset.CoreV1().Pods(ns).GetLogs(p.Name, logOpts)
	stream, err := req.Stream(ctx)
	if err != nil {
		return nil, fmt.Errorf("k8s.logs_follow: %w", err)
	}
	defer stream.Close()

	count, err := streamLogLines(thread, stream, handler)
	if err != nil {
		return nil, err
	}
	return starlark.MakeInt(count), nil
}

func streamLogLines(thread *starlark.Thread, r io.Reader, handler starlark.Callable) (int, error) {
	count := 0
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, readErr := br.ReadString('\n')
		if len(line) > 0 && (readErr == nil || readErr == io.EOF) {
			trimmed := strings.TrimRight(line, "\n")
			if len(trimmed) > 0 || readErr == nil {
				result, callErr := starlark.Call(thread, handler, starlark.Tuple{starlark.String(trimmed)}, nil)
				if callErr != nil {
					return count, fmt.Errorf("k8s.logs_follow: handler: %w", callErr)
				}
				count++
				if b, ok := result.(starlark.Bool); ok && !bool(b) {
					return count, nil
				}
			}
		}
		if readErr == io.EOF {
			return count, nil
		}
		if readErr != nil {
			return count, fmt.Errorf("k8s.logs_follow: read: %w", readErr)
		}
	}
}

// execCmd executes a command in a pod container.
// Signature: k8s.exec(name, command, namespace="", container="", stdin="", timeout="")
// Returns: struct(stdout=string, stderr=string, code=int)
func (c *K8sClient) execCmd(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "exec", "exec", c.permResource()); err != nil {
		return nil, err
	}

	// command is starlark.Value at position 1 — extract before startype
	var command starlark.Value
	filteredKwargs := filterKwargValue(kwargs, "command", &command)
	remaining := args
	if command == nil && len(args) > 1 {
		command = args[1]
		remaining = args[:1]
	}

	var stdinVal starlark.Value
	filteredKwargs = filterKwargValue(filteredKwargs, "stdin", &stdinVal)

	var p struct {
		Name      string `name:"name" position:"0" required:"true"`
		Namespace string `name:"namespace"`
		Container string `name:"container"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(remaining, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}
	if command == nil {
		return nil, fmt.Errorf("k8s.exec: missing required argument: command")
	}

	var stdinReader io.Reader
	hasStdin := false
	if stdinVal != nil && stdinVal != starlark.None {
		switch sv := stdinVal.(type) {
		case starlark.String:
			if len(sv) > 0 {
				stdinReader = strings.NewReader(string(sv))
				hasStdin = true
			}
		case starlark.Bytes:
			if len(sv) > 0 {
				stdinReader = strings.NewReader(string(sv))
				hasStdin = true
			}
		default:
			return nil, fmt.Errorf("k8s.exec: stdin must be string or bytes, got %s", stdinVal.Type())
		}
	}

	ns := c.effectiveNamespace(p.Namespace)

	// Parse command: string → /bin/sh -c, list → direct
	var cmd []string
	switch v := command.(type) {
	case starlark.String:
		cmd = []string{"/bin/sh", "-c", string(v)}
	case *starlark.List:
		for i := range v.Len() {
			s, ok := starlark.AsString(v.Index(i))
			if !ok {
				return nil, fmt.Errorf("k8s.exec: command list elements must be strings")
			}
			cmd = append(cmd, s)
		}
	default:
		return nil, fmt.Errorf("k8s.exec: command must be string or list, got %s", command.Type())
	}

	clientset, err := c.getClientset()
	if err != nil {
		return nil, fmt.Errorf("k8s.exec: %w", err)
	}

	execOpts := &corev1.PodExecOptions{
		Command: cmd,
		Stdin:   hasStdin,
		Stdout:  true,
		Stderr:  true,
	}
	if p.Container != "" {
		execOpts.Container = p.Container
	}

	req := clientset.CoreV1().RESTClient().Post().
		Resource("pods").
		Name(p.Name).
		Namespace(ns).
		SubResource("exec").
		VersionedParams(execOpts, scheme.ParameterCodec)

	exec, err := c.newRemoteExecutor(http.MethodPost, req.URL())
	if err != nil {
		return nil, fmt.Errorf("k8s.exec: %w", err)
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.exec: %w", err)
	}
	defer cancel()

	var stdout, stderr bytes.Buffer
	streamErr := exec.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin:  stdinReader,
		Stdout: &stdout,
		Stderr: &stderr,
	})

	exitCode, err := classifyExecStreamError(streamErr)
	if err != nil {
		return nil, fmt.Errorf("k8s.exec: %w", err)
	}

	return newK8sStruct(starlark.StringDict{
		"stdout": starlark.String(stdout.String()),
		"stderr": starlark.String(stderr.String()),
		"code":   starlark.MakeInt(exitCode),
	}), nil
}

func classifyExecStreamError(streamErr error) (int, error) {
	if streamErr == nil {
		return 0, nil
	}
	if exitErr, ok := errors.AsType[utilexec.ExitError](streamErr); ok {
		return exitErr.ExitStatus(), nil
	}
	return 0, streamErr
}

func isPodReady(pod *unstructured.Unstructured) bool {
	if pod == nil {
		return false
	}
	conditions, ok, _ := unstructuredNestedSlice(pod.Object, "status", "conditions")
	if !ok {
		return false
	}
	for _, c := range conditions {
		cond, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if t, _ := cond["type"].(string); strings.EqualFold(t, "Ready") {
			if s, _ := cond["status"].(string); strings.EqualFold(s, "True") {
				return true
			}
		}
	}
	return false
}

func parsePortSpec(val starlark.Value) (int, string, error) {
	if val == nil || val == starlark.None {
		return 0, "", fmt.Errorf("port is required")
	}
	switch v := val.(type) {
	case starlark.Int:
		portNum, ok := v.Int64()
		if !ok || portNum < 1 || portNum > 65535 {
			return 0, "", fmt.Errorf("port must be between 1 and 65535, got %v", v)
		}
		return int(portNum), "", nil
	case starlark.String:
		s := strings.TrimSpace(string(v))
		if s == "" {
			return 0, "", fmt.Errorf("port name must be non-empty")
		}
		if n, err := strconv.Atoi(s); err == nil {
			if n < 1 || n > 65535 {
				return 0, "", fmt.Errorf("port must be between 1 and 65535, got %d", n)
			}
			return n, s, nil
		}
		return 0, s, nil
	default:
		return 0, "", fmt.Errorf("port must be int or string, got %s", val.Type())
	}
}

func resolveNamedPodContainerPort(pod *unstructured.Unstructured, portName string) (int, error) {
	if pod == nil {
		return 0, fmt.Errorf("pod is nil")
	}
	containers, ok, _ := unstructuredNestedSlice(pod.Object, "spec", "containers")
	if !ok {
		return 0, fmt.Errorf("pod %q has no containers declaring named port %q", pod.GetName(), portName)
	}
	for _, c := range containers {
		cm, ok := c.(map[string]any)
		if !ok {
			continue
		}
		ports, _ := cm["ports"].([]any)
		for _, pEntry := range ports {
			pm, ok := pEntry.(map[string]any)
			if !ok {
				continue
			}
			if name, _ := pm["name"].(string); name == portName {
				if cp := rolloutToInt64(pm["containerPort"]); cp > 0 {
					return int(cp), nil
				}
			}
		}
	}
	return 0, fmt.Errorf("pod %q has no containerPort named %q", pod.GetName(), portName)
}

func resolveServiceTargetPort(svc, pod *unstructured.Unstructured, reqPortNum int, reqPortName string) (int, error) {
	ports, ok, _ := unstructuredNestedSlice(svc.Object, "spec", "ports")
	if !ok || len(ports) == 0 {
		return 0, fmt.Errorf("service %q declares no ports", svc.GetName())
	}
	for _, entry := range ports {
		pm, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		svcPortNum := int(rolloutToInt64(pm["port"]))
		svcPortName, _ := pm["name"].(string)
		matched := (reqPortNum > 0 && svcPortNum == reqPortNum) || (reqPortName != "" && svcPortName == reqPortName)
		if !matched {
			continue
		}

		tpVal, hasTP := pm["targetPort"]
		if !hasTP || tpVal == nil {
			return svcPortNum, nil
		}
		switch tp := tpVal.(type) {
		case int64:
			if tp > 0 {
				return int(tp), nil
			}
		case int32:
			if tp > 0 {
				return int(tp), nil
			}
		case int:
			if tp > 0 {
				return tp, nil
			}
		case float64:
			if tp > 0 {
				return int(tp), nil
			}
		case string:
			if tp == "" {
				return svcPortNum, nil
			}
			if n, err := strconv.Atoi(tp); err == nil && n > 0 {
				return n, nil
			}
			return resolveNamedPodContainerPort(pod, tp)
		}
		return svcPortNum, nil
	}
	return 0, fmt.Errorf("service %q has no port matching %v", svc.GetName(), firstNonEmptyPortDesc(reqPortNum, reqPortName))
}

func firstNonEmptyPortDesc(num int, name string) string {
	if name != "" && num <= 0 {
		return name
	}
	if num > 0 {
		return fmt.Sprintf("%d", num)
	}
	return ""
}

func (c *K8sClient) resolvePortForwardTarget(ctx context.Context, ns, rawName, explicitKind string, portVal starlark.Value) (string, int, error) {
	reqPortNum, reqPortName, err := parsePortSpec(portVal)
	if err != nil {
		return "", 0, err
	}

	targetKind, targetName, err := parseTargetKindName(rawName, explicitKind)
	if err != nil {
		return "", 0, err
	}
	if targetName == "" {
		return "", 0, fmt.Errorf("name must be non-empty")
	}

	if targetKind == "pod" {
		if reqPortNum > 0 {
			return targetName, reqPortNum, nil
		}
		podGVR, _, _ := c.resolver.Resolve("pod")
		podObj, pErr := c.getTargetUnstructured(ctx, ns, podGVR, "pod", targetName)
		if pErr != nil {
			return "", 0, pErr
		}
		tp, tpErr := resolveNamedPodContainerPort(podObj, reqPortName)
		if tpErr != nil {
			return "", 0, tpErr
		}
		return targetName, tp, nil
	}

	pods, targetObj, err := c.resolveTargetPods(ctx, ns, targetKind, targetName)
	if err != nil {
		return "", 0, err
	}
	if len(pods) == 0 {
		return "", 0, fmt.Errorf("no pods found for %s %q", targetKind, targetName)
	}

	var readyPod *unstructured.Unstructured
	for i := range pods {
		if isPodReady(&pods[i]) {
			readyPod = &pods[i]
			break
		}
	}
	if readyPod == nil {
		return "", 0, fmt.Errorf("no ready pods found for %s %q (%d pods not ready)", targetKind, targetName, len(pods))
	}

	if targetKind == "service" {
		tp, tpErr := resolveServiceTargetPort(targetObj, readyPod, reqPortNum, reqPortName)
		if tpErr != nil {
			return "", 0, tpErr
		}
		return readyPod.GetName(), tp, nil
	}

	if reqPortNum > 0 {
		return readyPod.GetName(), reqPortNum, nil
	}
	tp, tpErr := resolveNamedPodContainerPort(readyPod, reqPortName)
	if tpErr != nil {
		return "", 0, tpErr
	}
	return readyPod.GetName(), tp, nil
}

// portForward establishes a port-forward to a pod, service, deployment, or statefulset.
// Signature: k8s.port_forward(name, port, local_port=0, namespace="", kind="")
// No timeout — long-lived by nature, uses stop() to terminate.
// Returns: PortForwardHandle with local_port and stop()
func (c *K8sClient) portForward(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "port_forward", c.permResource()); err != nil {
		return nil, err
	}

	var portVal starlark.Value
	filteredKwargs := filterKwargValue(kwargs, "port", &portVal)
	remaining := args
	if portVal == nil && len(args) > 1 {
		portVal = args[1]
		remaining = args[:1]
	}

	var p struct {
		Name      string `name:"name" position:"0" required:"true"`
		LocalPort int    `name:"local_port"`
		Namespace string `name:"namespace"`
		Kind      string `name:"kind"`
	}
	if err := startype.Args(remaining, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}

	ns := c.effectiveNamespace(p.Namespace)

	threadCtx := libkite.ThreadContext(thread)
	resolveCtx, resolveCancel := context.WithTimeout(threadCtx, 30*time.Second)
	podName, targetPort, err := c.resolvePortForwardTarget(resolveCtx, ns, p.Name, p.Kind, portVal)
	resolveCancel()
	if err != nil {
		return nil, fmt.Errorf("k8s.port_forward: %w", err)
	}

	localPort := p.LocalPort

	clientset, err := c.getClientset()
	if err != nil {
		return nil, fmt.Errorf("k8s.port_forward: %w", err)
	}

	reqURL := clientset.CoreV1().RESTClient().Post().
		Resource("pods").
		Namespace(ns).
		Name(podName).
		SubResource("portforward").
		URL()

	dialer, err := c.newPortForwardDialer(reqURL)
	if err != nil {
		return nil, fmt.Errorf("k8s.port_forward: %w", err)
	}

	stopCh := make(chan struct{})
	readyCh := make(chan struct{})

	ports := []string{fmt.Sprintf("%d:%d", localPort, targetPort)}

	fw, err := portforward.New(dialer, ports, stopCh, readyCh, io.Discard, io.Discard)
	if err != nil {
		return nil, fmt.Errorf("k8s.port_forward: %w", err)
	}

	// Start port forwarding in background
	errCh := make(chan error, 1)
	go func() {
		errCh <- fw.ForwardPorts()
	}()

	handle := &PortForwardHandle{
		stopCh: stopCh,
	}

	select {
	case <-readyCh:
		actualPorts, err := fw.GetPorts()
		if err == nil && len(actualPorts) > 0 {
			localPort = int(actualPorts[0].Local)
		}
	case err := <-errCh:
		handle.Stop()
		return nil, fmt.Errorf("k8s.port_forward: %w", err)
	case <-threadCtx.Done():
		handle.Stop()
		return nil, fmt.Errorf("k8s.port_forward: canceled: %w", threadCtx.Err())
	}

	handle.localPort = localPort
	go func() {
		if err := <-errCh; err != nil && !handle.stopped.Load() {
			fmt.Fprintf(os.Stderr, "k8s.port_forward: stopped unexpectedly: %v\n", err)
			handle.Stop()
		}
	}()
	libkite.RegisterCleanup(thread, handle.Stop)
	return handle, nil
}

// debugPod attaches or executes commands in a pod using an ephemeral container (zero-shell diagnostics).
// Signature: k8s.debug_pod(name, image="nicolaka/netshoot", target_container="", command=None, namespace="", timeout="3m")
// Returns: struct(stdout=str, stderr=str, code=int, container=str, pod=str, copied_from=str, cleaned_up=bool)
func (c *K8sClient) debugPod(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "exec", "exec", c.permResource()); err != nil {
		return nil, err
	}

	var command starlark.Value
	filteredKwargs := filterKwargValue(kwargs, "command", &command)
	remaining := args
	if command == nil && len(args) > 1 {
		command = args[1]
		remaining = args[:1]
	}

	var p struct {
		Name            string `name:"name" position:"0" required:"true"`
		Image           string `name:"image"`
		TargetContainer string `name:"target_container"`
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

	ns := c.effectiveNamespace(p.Namespace)

	var cmd []string
	if command != nil && command != starlark.None {
		switch v := command.(type) {
		case starlark.String:
			cmd = []string{"/bin/sh", "-c", string(v)}
		case *starlark.List:
			for i := range v.Len() {
				s, ok := starlark.AsString(v.Index(i))
				if !ok {
					return nil, fmt.Errorf("k8s.debug_pod: command list elements must be strings")
				}
				cmd = append(cmd, s)
			}
		default:
			return nil, fmt.Errorf("k8s.debug_pod: command must be string or list, got %s", command.Type())
		}
	}

	clientset, err := c.getClientset()
	if err != nil {
		return nil, fmt.Errorf("k8s.debug_pod: %w", err)
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.debug_pod: %w", err)
	}
	defer cancel()

	pod, err := clientset.CoreV1().Pods(ns).Get(ctx, p.Name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("k8s.debug_pod: get pod %q: %w", p.Name, err)
	}

	debugContainerName := fmt.Sprintf("debugger-%d", time.Now().UnixNano()%1000000)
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

	// Wait for the ephemeral container to reach running or terminated state
	var exitCode int
	var stdout string
	waitTicker := time.NewTicker(400 * time.Millisecond)
	defer waitTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("k8s.debug_pod: timeout waiting for container %q: %w", debugContainerName, ctx.Err())
		case <-waitTicker.C:
		}

		currentPod, getErr := clientset.CoreV1().Pods(ns).Get(ctx, p.Name, metav1.GetOptions{})
		if getErr != nil {
			if ctx.Err() != nil {
				return nil, fmt.Errorf("k8s.debug_pod: canceled waiting for container %q: %w", debugContainerName, ctx.Err())
			}
			if apierrors.IsNotFound(getErr) || apierrors.IsForbidden(getErr) || apierrors.IsUnauthorized(getErr) {
				return nil, fmt.Errorf("k8s.debug_pod: get pod %q: %w", p.Name, getErr)
			}
			continue
		}

		var foundStatus bool
		for _, cs := range currentPod.Status.EphemeralContainerStatuses {
			if cs.Name != debugContainerName {
				continue
			}
			foundStatus = true

			if cs.State.Waiting != nil {
				switch cs.State.Waiting.Reason {
				case "ErrImagePull", "ImagePullBackOff", "CreateContainerConfigError", "InvalidImageName", "RunContainerError":
					if cs.State.Waiting.Message != "" {
						return nil, fmt.Errorf("k8s.debug_pod: container %q %s: %s", debugContainerName, cs.State.Waiting.Reason, cs.State.Waiting.Message)
					}
					return nil, fmt.Errorf("k8s.debug_pod: container %q %s", debugContainerName, cs.State.Waiting.Reason)
				}
			}

			// If terminated, get exit code and logs
			if cs.State.Terminated != nil {
				exitCode = int(cs.State.Terminated.ExitCode)
				logReq := clientset.CoreV1().Pods(ns).GetLogs(p.Name, &corev1.PodLogOptions{
					Container: debugContainerName,
				})
				if stream, sErr := logReq.Stream(ctx); sErr == nil {
					var buf bytes.Buffer
					_, _ = io.Copy(&buf, stream)
					stream.Close()
					stdout = buf.String()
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

			// If running and no command was specified, it's ready
			if cs.State.Running != nil && len(cmd) == 0 {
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
		}

		if !foundStatus {
			continue
		}
	}
}
