package k8s

import (
	"context"
	"fmt"
	"strings"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/project-starkite/starkite/libkite"
)

type triageReport struct {
	isHealthy     bool
	primaryReason string
	exitCode      int64
	restartCount  int64
	failedProbe   string
	failedCont    string
	usePrevious   bool
	schedMsg      string
	mountMsg      string
	pullMsg       string
	configErrMsg  string
}

// triage diagnoses workload or pod scheduling, OOM, crash, image pull, mount, and probe failures.
// Signature: k8s.triage(kind, name="", namespace="", timeout="")
// Returns: struct(is_healthy=bool, kind=str, name=str, namespace=str, primary_reason=str, exit_code=int, restart_count=int, failed_probe=str, previous_logs=str, events=list[struct], guidance=str)
func (c *K8sClient) triage(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "triage", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Kind      string `name:"kind" position:"0" required:"true"`
		Name      string `name:"name" position:"1"`
		Namespace string `name:"namespace"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	rawName := p.Name
	explicitKind := p.Kind
	if rawName == "" && strings.Contains(p.Kind, "/") {
		rawName = p.Kind
		explicitKind = ""
	}
	if rawName == "" {
		return nil, fmt.Errorf("k8s.triage: name must be non-empty")
	}

	targetKind, targetName, err := parseTargetKindName(rawName, explicitKind)
	if err != nil {
		return nil, fmt.Errorf("k8s.triage: %w", err)
	}

	ns := c.effectiveNamespace(p.Namespace)

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.triage: %w", err)
	}
	defer cancel()

	pods, _, err := c.resolveTargetPods(ctx, ns, targetKind, targetName)
	if err != nil {
		return nil, fmt.Errorf("k8s.triage: %w", err)
	}
	if len(pods) == 0 {
		return newK8sStruct(starlark.StringDict{
			"is_healthy":     starlark.False,
			"kind":           starlark.String(targetKind),
			"name":           starlark.String(targetName),
			"namespace":      starlark.String(ns),
			"primary_reason": starlark.String("NoPodsFound"),
			"exit_code":      starlark.MakeInt(0),
			"restart_count":  starlark.MakeInt(0),
			"failed_probe":   starlark.String(""),
			"previous_logs":  starlark.String(""),
			"events":         starlark.NewList(nil),
			"guidance":       starlark.String(fmt.Sprintf("No pods found for %s %q in namespace %q; inspect controller events or ReplicaSet status.", targetKind, targetName, ns)),
		}), nil
	}

	selected := selectPrimaryTriagePod(pods)
	var eventStructs []*starlarkstruct.Struct
	if evs, evErr := c.queryEvents(ctx, eventQueryOpts{
		namespace: ns,
		targetUID: string(selected.GetUID()),
		kind:      "Pod",
		name:      selected.GetName(),
		limit:     20,
	}); evErr == nil {
		eventStructs = evs
	}

	rep := analyzePodTriage(selected, eventStructs)

	prevLogs := ""
	if rep.failedCont != "" && (rep.usePrevious || rep.exitCode != 0) {
		prevLogs = c.fetchTriageLogs(ctx, ns, selected.GetName(), rep.failedCont, rep.usePrevious)
	}

	evVals := make([]starlark.Value, len(eventStructs))
	for i, es := range eventStructs {
		evVals[i] = es
	}

	return newK8sStruct(starlark.StringDict{
		"is_healthy":     starlark.Bool(rep.isHealthy),
		"kind":           starlark.String(selected.GetKind()),
		"name":           starlark.String(selected.GetName()),
		"namespace":      starlark.String(selected.GetNamespace()),
		"primary_reason": starlark.String(rep.primaryReason),
		"exit_code":      starlark.MakeInt64(rep.exitCode),
		"restart_count":  starlark.MakeInt64(rep.restartCount),
		"failed_probe":   starlark.String(rep.failedProbe),
		"previous_logs":  starlark.String(prevLogs),
		"events":         starlark.NewList(evVals),
		"guidance":       starlark.String(buildTriageGuidance(rep, selected)),
	}), nil
}

func scorePodUnhealthiness(pod *unstructured.Unstructured) int {
	if pod == nil {
		return 0
	}
	score := 0
	phase, _, _ := unstructuredNestedString(pod.Object, "status", "phase")
	switch phase {
	case "Failed":
		score += 50
	case "Pending":
		score += 40
	}
	if !isPodReady(pod) && phase != "Succeeded" {
		score += 20
	}
	for _, field := range []string{"initContainerStatuses", "containerStatuses"} {
		statuses, ok, _ := unstructuredNestedSlice(pod.Object, "status", field)
		if !ok {
			continue
		}
		for _, item := range statuses {
			cm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			score += int(rolloutToInt64(cm["restartCount"])) * 5
			if waiting, ok := cm["state"].(map[string]any)["waiting"].(map[string]any); ok {
				if reason, _ := waiting["reason"].(string); reason != "" {
					score += 30
				}
			}
			if term, ok := cm["state"].(map[string]any)["terminated"].(map[string]any); ok {
				if rolloutToInt64(term["exitCode"]) != 0 {
					score += 40
				}
			}
		}
	}
	return score
}

func selectPrimaryTriagePod(pods []unstructured.Unstructured) *unstructured.Unstructured {
	best := &pods[0]
	bestScore := scorePodUnhealthiness(best)
	for i := 1; i < len(pods); i++ {
		s := scorePodUnhealthiness(&pods[i])
		if s > bestScore || (s == bestScore && pods[i].GetName() < best.GetName()) {
			best = &pods[i]
			bestScore = s
		}
	}
	return best
}

func analyzePodTriage(pod *unstructured.Unstructured, events []*starlarkstruct.Struct) triageReport {
	var rep triageReport
	phase, _, _ := unstructuredNestedString(pod.Object, "status", "phase")

	// 1. Scheduling conditions
	if conds, ok, _ := unstructuredNestedSlice(pod.Object, "status", "conditions"); ok {
		for _, c := range conds {
			cm, ok := c.(map[string]any)
			if !ok {
				continue
			}
			cType, _ := cm["type"].(string)
			cStatus, _ := cm["status"].(string)
			cReason, _ := cm["reason"].(string)
			cMsg, _ := cm["message"].(string)
			if strings.EqualFold(cType, "PodScheduled") && strings.EqualFold(cStatus, "False") {
				if cReason != "" {
					rep.primaryReason = cReason
				} else {
					rep.primaryReason = "Unschedulable"
				}
				rep.schedMsg = cMsg
			}
		}
	}

	// 2. Container statuses & last terminated states
	var sawOOM, sawCrashLoop, sawImagePull, sawConfigErr, sawTermFail bool
	var waitingReason string
	for _, field := range []string{"initContainerStatuses", "containerStatuses"} {
		statuses, ok, _ := unstructuredNestedSlice(pod.Object, "status", field)
		if !ok {
			continue
		}
		for _, item := range statuses {
			cm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			cName, _ := cm["name"].(string)
			rc := rolloutToInt64(cm["restartCount"])
			rep.restartCount += rc

			stateMap, _ := cm["state"].(map[string]any)
			lastStateMap, _ := cm["lastState"].(map[string]any)

			inspectTerminated := func(term map[string]any, fromLast bool) {
				if term == nil {
					return
				}
				code := rolloutToInt64(term["exitCode"])
				reason, _ := term["reason"].(string)
				if code != 0 {
					rep.exitCode = code
					sawTermFail = true
					if rep.failedCont == "" {
						rep.failedCont = cName
						rep.usePrevious = fromLast
					}
				}
				if reason == "OOMKilled" || code == 137 {
					sawOOM = true
					rep.exitCode = 137
					rep.failedCont = cName
					rep.usePrevious = fromLast
				}
			}

			if lastTerm, ok := lastStateMap["terminated"].(map[string]any); ok {
				inspectTerminated(lastTerm, true)
			}
			if curTerm, ok := stateMap["terminated"].(map[string]any); ok {
				inspectTerminated(curTerm, false)
			}

			if waitMap, ok := stateMap["waiting"].(map[string]any); ok {
				reason, _ := waitMap["reason"].(string)
				msg, _ := waitMap["message"].(string)
				switch reason {
				case "CrashLoopBackOff":
					sawCrashLoop = true
					if rep.failedCont == "" {
						rep.failedCont = cName
						rep.usePrevious = rc > 0
					}
				case "ImagePullBackOff", "ErrImagePull":
					sawImagePull = true
					waitingReason = reason
					rep.pullMsg = msg
				case "CreateContainerConfigError":
					sawConfigErr = true
					rep.configErrMsg = msg
				default:
					if reason != "" && waitingReason == "" && reason != "ContainerCreating" {
						waitingReason = reason
					}
				}
			}
		}
	}

	// 3. Warning events for FailedMount / FailedScheduling / probe failures
	var sawFailedMount bool
	for _, ev := range events {
		reasonVal, _ := ev.Attr("reason")
		msgVal, _ := ev.Attr("message")
		reason, _ := starlark.AsString(reasonVal)
		msg, _ := starlark.AsString(msgVal)

		switch reason {
		case "FailedMount", "FailedAttachVolume":
			sawFailedMount = true
			if rep.mountMsg == "" {
				rep.mountMsg = msg
			}
		case "FailedScheduling":
			if rep.schedMsg == "" {
				rep.schedMsg = msg
			}
		case "Unhealthy":
			lowerMsg := strings.ToLower(msg)
			switch {
			case strings.Contains(lowerMsg, "liveness"):
				rep.failedProbe = "liveness"
			case strings.Contains(lowerMsg, "readiness"):
				rep.failedProbe = "readiness"
			case strings.Contains(lowerMsg, "startup"):
				rep.failedProbe = "startup"
			default:
				if rep.failedProbe == "" {
					rep.failedProbe = "probe"
				}
			}
		}
	}

	// 4. Prioritize primary failure reason & health classification
	switch {
	case sawOOM:
		rep.primaryReason = "OOMKilled"
	case sawImagePull:
		if waitingReason != "" {
			rep.primaryReason = waitingReason
		} else {
			rep.primaryReason = "ImagePullBackOff"
		}
	case sawConfigErr:
		rep.primaryReason = "CreateContainerConfigError"
	case sawCrashLoop:
		rep.primaryReason = "CrashLoopBackOff"
	case sawFailedMount:
		rep.primaryReason = "FailedMount"
	case rep.schedMsg != "" && (phase == "Pending" || !isPodReady(pod)):
		if rep.primaryReason == "" {
			rep.primaryReason = "Unschedulable"
		}
	case sawTermFail:
		rep.primaryReason = "ContainerFailed"
	case rep.failedProbe != "" && !isPodReady(pod):
		rep.primaryReason = "ProbeFailed"
	case waitingReason != "":
		rep.primaryReason = waitingReason
	case phase == "Failed":
		rep.primaryReason = "PodFailed"
	case !isPodReady(pod) && phase != "Succeeded":
		rep.primaryReason = "PodNotReady"
	default:
		rep.isHealthy = true
		rep.primaryReason = "Healthy"
	}

	return rep
}

func buildTriageGuidance(rep triageReport, pod *unstructured.Unstructured) string {
	switch rep.primaryReason {
	case "Healthy":
		return fmt.Sprintf("Pod %q is healthy and ready.", pod.GetName())
	case "OOMKilled":
		return fmt.Sprintf("Container %q was terminated by the kernel OOM killer (exit code 137); increase spec.containers[].resources.limits.memory or reduce heap usage.", rep.failedCont)
	case "CrashLoopBackOff", "ContainerFailed":
		return fmt.Sprintf("Container %q exited with code %d (%d restarts); inspect previous_logs for startup or runtime errors.", rep.failedCont, rep.exitCode, rep.restartCount)
	case "ImagePullBackOff", "ErrImagePull":
		if rep.pullMsg != "" {
			return fmt.Sprintf("Container image pull failed: %s; verify image tag, registry reachability, and imagePullSecrets.", rep.pullMsg)
		}
		return "Container image pull failed; verify image repository, tag, and imagePullSecrets."
	case "CreateContainerConfigError":
		return fmt.Sprintf("Container configuration failed (%s); verify referenced ConfigMap/Secret names and keys.", rep.configErrMsg)
	case "FailedMount":
		return fmt.Sprintf("Volume mount failed (%s); verify PVC binding, StorageClass provisioner, and ConfigMap/Secret volume sources.", rep.mountMsg)
	case "Unschedulable":
		return fmt.Sprintf("Pod could not be scheduled (%s); inspect node allocatable CPU/memory via k8s.top_nodes() and check node taints/tolerations.", rep.schedMsg)
	case "ProbeFailed":
		return fmt.Sprintf("Pod %s probe failed; check container port/path, startup latency, and initialDelaySeconds.", rep.failedProbe)
	default:
		return fmt.Sprintf("Pod %q is in %s state; inspect events and container conditions.", pod.GetName(), rep.primaryReason)
	}
}

func (c *K8sClient) fetchTriageLogs(ctx context.Context, ns, podName, containerName string, usePrevious bool) string {
	clientset, err := c.getClientset()
	if err != nil {
		return ""
	}
	tail := int64(50)
	if usePrevious {
		if txt, lErr := fetchPodContainerLog(ctx, clientset, ns, podName, containerName, &corev1.PodLogOptions{
			Previous:  true,
			TailLines: &tail,
		}, defaultLogLimitBytes); lErr == nil && txt != "" {
			return txt
		}
	}
	txt, _ := fetchPodContainerLog(ctx, clientset, ns, podName, containerName, &corev1.PodLogOptions{
		TailLines: &tail,
	}, defaultLogLimitBytes)
	return txt
}
