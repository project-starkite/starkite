package k8s

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/client-go/transport/spdy"
	utilexec "k8s.io/client-go/util/exec"
)

const defaultLogLimitBytes int64 = 10 << 20

// logs retrieves logs from a pod.
// Signature: k8s.logs(name, namespace="", container="", tail=0, limit_bytes=10485760, since="", previous=False, timeout="")
func (c *K8sClient) logs(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "read", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Name       string `name:"name" position:"0" required:"true"`
		Namespace  string `name:"namespace"`
		Container  string `name:"container"`
		Tail       int    `name:"tail"`
		LimitBytes int64  `name:"limit_bytes"`
		Since      string `name:"since"`
		Previous   bool   `name:"previous"`
		Timeout    string `name:"timeout"`
	}
	p.LimitBytes = defaultLogLimitBytes
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}
	if p.LimitBytes < 0 {
		return nil, fmt.Errorf("k8s.logs: limit_bytes must be >= 0, got %d", p.LimitBytes)
	}

	ns := c.effectiveNamespace(p.Namespace)

	clientset, err := c.getClientset()
	if err != nil {
		return nil, fmt.Errorf("k8s.logs: %w", err)
	}

	opts := &corev1.PodLogOptions{
		Previous: p.Previous,
	}
	if p.Container != "" {
		opts.Container = p.Container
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

	req := clientset.CoreV1().Pods(ns).GetLogs(p.Name, opts)
	stream, err := req.Stream(ctx)
	if err != nil {
		return nil, fmt.Errorf("k8s.logs: %w", err)
	}
	defer stream.Close()

	var reader io.Reader = stream
	if p.LimitBytes > 0 {
		reader = io.LimitReader(stream, p.LimitBytes)
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, reader); err != nil {
		return nil, fmt.Errorf("k8s.logs: read: %w", err)
	}

	return starlark.String(buf.String()), nil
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
// Signature: k8s.exec(name, command, namespace="", container="", timeout="")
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

	exec, err := remotecommand.NewSPDYExecutor(c.restCfg, "POST", req.URL())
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

// portForward establishes a port-forward to a pod.
// Signature: k8s.port_forward(name, port, local_port=0, namespace="")
// No timeout — long-lived by nature, uses stop() to terminate.
// Returns: PortForwardHandle with local_port and stop()
func (c *K8sClient) portForward(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "port_forward", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Name      string `name:"name" position:"0" required:"true"`
		Port      int    `name:"port" position:"1" required:"true"`
		LocalPort int    `name:"local_port"`
		Namespace string `name:"namespace"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	ns := c.effectiveNamespace(p.Namespace)

	localPort := p.LocalPort

	clientset, err := c.getClientset()
	if err != nil {
		return nil, fmt.Errorf("k8s.port_forward: %w", err)
	}

	transport, upgrader, err := spdy.RoundTripperFor(c.restCfg)
	if err != nil {
		return nil, fmt.Errorf("k8s.port_forward: %w", err)
	}

	reqURL := clientset.CoreV1().RESTClient().Post().
		Resource("pods").
		Namespace(ns).
		Name(p.Name).
		SubResource("portforward").
		URL()

	dialer := spdy.NewDialer(upgrader, &http.Client{Transport: transport}, "POST", reqURL)

	stopCh := make(chan struct{})
	readyCh := make(chan struct{})

	ports := []string{fmt.Sprintf("%d:%d", localPort, p.Port)}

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

	threadCtx := libkite.ThreadContext(thread)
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
