package k8s

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"

	"github.com/project-starkite/starkite/libkite"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// deployHighLevel creates a Deployment and optional Service in one call.
// Signature: k8s.deploy(name, image, replicas=1, port=0, namespace="", labels=None, env=None, timeout="")
func (c *K8sClient) deployHighLevel(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	// labels and env are *starlark.Dict — extract from kwargs before startype
	var labelsDict, envDict *starlark.Dict
	filteredKwargs := filterKwarg(kwargs, "labels", &labelsDict)
	filteredKwargs = filterKwarg(filteredKwargs, "env", &envDict)

	var p struct {
		Name      string `name:"name" position:"0" required:"true"`
		Image     string `name:"image" position:"1" required:"true"`
		Replicas  int    `name:"replicas"`
		Port      int    `name:"port"`
		Namespace string `name:"namespace"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(args, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}

	if p.Replicas == 0 {
		p.Replicas = 1
	}
	ns := c.effectiveNamespace(p.Namespace)

	labels := map[string]any{"app": p.Name}
	if labelsDict != nil {
		for _, item := range labelsDict.Items() {
			k, _ := starlark.AsString(item[0])
			v, _ := starlark.AsString(item[1])
			labels[k] = v
		}
	}

	// Build container spec
	container := map[string]any{
		"name":  p.Name,
		"image": p.Image,
	}
	if p.Port > 0 {
		container["ports"] = []any{
			map[string]any{"containerPort": int64(p.Port)},
		}
	}
	if envDict != nil {
		var envVars []any
		for _, item := range envDict.Items() {
			k, _ := starlark.AsString(item[0])
			v, _ := starlark.AsString(item[1])
			envVars = append(envVars, map[string]any{"name": k, "value": v})
		}
		container["env"] = envVars
	}

	// Build Deployment manifest
	deploy := map[string]any{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
		"metadata": map[string]any{
			"name":      p.Name,
			"namespace": ns,
			"labels":    labels,
		},
		"spec": map[string]any{
			"replicas": int64(p.Replicas),
			"selector": map[string]any{
				"matchLabels": labels,
			},
			"template": map[string]any{
				"metadata": map[string]any{
					"labels": labels,
				},
				"spec": map[string]any{
					"containers": []any{container},
				},
			},
		},
	}

	deployData, err := json.Marshal(deploy)
	if err != nil {
		return nil, fmt.Errorf("k8s.deploy: marshal deployment: %w", err)
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.deploy: %w", err)
	}
	defer cancel()

	force := true
	applyOpts := metav1.PatchOptions{
		FieldManager: "starkite",
		Force:        &force,
	}
	if c.isDryRun(false) {
		applyOpts.DryRun = []string{metav1.DryRunAll}
	}

	gvr, _, _ := c.resolver.Resolve("deployment")
	_, err = c.dynClient.Resource(gvr).Namespace(ns).Patch(ctx, p.Name, types.ApplyPatchType, deployData, applyOpts)
	if err != nil {
		return nil, fmt.Errorf("k8s.deploy: apply deployment: %w", err)
	}

	result := NewAttrDict(map[string]any{
		"deployment": p.Name,
	})

	// Create Service if port specified
	if p.Port > 0 {
		svc := map[string]any{
			"apiVersion": "v1",
			"kind":       "Service",
			"metadata": map[string]any{
				"name":      p.Name,
				"namespace": ns,
			},
			"spec": map[string]any{
				"selector": labels,
				"ports": []any{
					map[string]any{
						"port":       int64(p.Port),
						"targetPort": int64(p.Port),
						"protocol":   "TCP",
					},
				},
			},
		}

		svcData, err := json.Marshal(svc)
		if err != nil {
			return nil, fmt.Errorf("k8s.deploy: marshal service: %w", err)
		}

		svcGVR, _, _ := c.resolver.Resolve("service")
		_, err = c.dynClient.Resource(svcGVR).Namespace(ns).Patch(ctx, p.Name, types.ApplyPatchType, svcData, applyOpts)
		if err != nil {
			return nil, fmt.Errorf("k8s.deploy: apply service: %w", err)
		}
		_ = result.Set("service", p.Name)
	}

	return result, nil
}

// run creates and runs a Pod, optionally waiting for completion and returning logs.
// Signature: k8s.run(name, image, command=None, namespace="", restart="Never", rm=False, timeout="3m")
func (c *K8sClient) run(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	// command is starlark.Value at position 2 — extract before startype
	var command starlark.Value
	filteredKwargs := filterKwargValue(kwargs, "command", &command)
	remaining := args
	if command == nil && len(args) > 2 {
		command = args[2]
		remaining = args[:2]
	}

	var p struct {
		Name      string `name:"name" position:"0" required:"true"`
		Image     string `name:"image" position:"1" required:"true"`
		Namespace string `name:"namespace"`
		Restart   string `name:"restart"`
		Rm        bool   `name:"rm"`
		Timeout   string `name:"timeout"`
	}
	p.Timeout = "3m" // default
	if err := startype.Args(remaining, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}

	ns := c.effectiveNamespace(p.Namespace)
	restart := p.Restart
	if restart == "" {
		restart = "Never"
	}

	containerSpec := map[string]any{
		"name":  p.Name,
		"image": p.Image,
	}

	if command != nil {
		switch v := command.(type) {
		case starlark.String:
			containerSpec["command"] = []any{"/bin/sh", "-c", string(v)}
		case *starlark.List:
			var cmd []any
			for i := range v.Len() {
				s, _ := starlark.AsString(v.Index(i))
				cmd = append(cmd, s)
			}
			containerSpec["command"] = cmd
		}
	}

	pod := &unstructuredObj{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]any{
			"name":      p.Name,
			"namespace": ns,
		},
		"spec": map[string]any{
			"containers":    []any{containerSpec},
			"restartPolicy": restart,
		},
	}}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.run: %w", err)
	}
	defer cancel()

	podGVR, _, _ := c.resolver.Resolve("pod")

	effectiveDryRun := c.isDryRun(false)
	createOpts := metav1.CreateOptions{}
	if effectiveDryRun {
		createOpts.DryRun = []string{metav1.DryRunAll}
	}

	created, err := c.dynClient.Resource(podGVR).Namespace(ns).Create(ctx, pod, createOpts)
	if err != nil {
		return nil, fmt.Errorf("k8s.run: create pod: %w", err)
	}

	// Wait for completion if restart=Never
	if restart == "Never" && !effectiveDryRun {
	waitLoop:
		for {
			if ctx.Err() != nil {
				break
			}
			obj, err := c.dynClient.Resource(podGVR).Namespace(ns).Get(ctx, p.Name, metav1.GetOptions{})
			if err != nil {
				break
			}
			phase, _, _ := unstructuredNestedString(obj.Object, "status", "phase")
			if phase == "Succeeded" || phase == "Failed" {
				break
			}
			timer := time.NewTimer(2 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				break waitLoop
			case <-timer.C:
			}
		}
	}

	result := NewAttrDict(map[string]any{
		"name": created.GetName(),
	})

	if !effectiveDryRun {
		// Get logs
		logVal, err := c.logs(thread, fn, starlark.Tuple{starlark.String(p.Name)}, []starlark.Tuple{
			{starlark.String("namespace"), starlark.String(ns)},
		})
		if err == nil {
			var goLog any
			if startype.Starlark(logVal).Go(&goLog) == nil {
				_ = result.Set("logs", goLog)
			} else {
				_ = result.Set("logs", logVal.String())
			}
		}

		// Cleanup if rm=True
		if p.Rm {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			_ = c.dynClient.Resource(podGVR).Namespace(ns).Delete(cleanupCtx, p.Name, metav1.DeleteOptions{})
			cleanupCancel()
		}
	}

	return result, nil
}

// expose creates a Service to expose a resource.
// Signature: k8s.expose(kind, name, port, target_port=0, type="ClusterIP", namespace="", timeout="")
func (c *K8sClient) expose(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Kind       string `name:"kind" position:"0" required:"true"`
		Name       string `name:"name" position:"1" required:"true"`
		Port       int    `name:"port" position:"2" required:"true"`
		TargetPort int    `name:"target_port"`
		Type       string `name:"type"`
		Namespace  string `name:"namespace"`
		Timeout    string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	ns := c.effectiveNamespace(p.Namespace)
	svcType := p.Type
	if svcType == "" {
		svcType = "ClusterIP"
	}
	targetPort := p.TargetPort
	if targetPort == 0 {
		targetPort = p.Port
	}

	svc := &unstructuredObj{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Service",
		"metadata": map[string]any{
			"name":      p.Name,
			"namespace": ns,
		},
		"spec": map[string]any{
			"type":     svcType,
			"selector": map[string]any{"app": p.Name},
			"ports": []any{
				map[string]any{
					"port":       int64(p.Port),
					"targetPort": int64(targetPort),
					"protocol":   "TCP",
				},
			},
		},
	}}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.expose: %w", err)
	}
	defer cancel()

	svcGVR, _, _ := c.resolver.Resolve("service")

	createOpts := metav1.CreateOptions{}
	if c.isDryRun(false) {
		createOpts.DryRun = []string{metav1.DryRunAll}
	}

	created, err := c.dynClient.Resource(svcGVR).Namespace(ns).Create(ctx, svc, createOpts)
	if err != nil {
		return nil, fmt.Errorf("k8s.expose: %w", err)
	}

	return unstructuredToDict(created)
}

// scale changes the replica count for a scalable resource.
// Signature: k8s.scale(kind, name, replicas, namespace="", timeout="")
func (c *K8sClient) scale(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Kind      string `name:"kind" position:"0" required:"true"`
		Name      string `name:"name" position:"1" required:"true"`
		Replicas  int    `name:"replicas" position:"2" required:"true"`
		Namespace string `name:"namespace"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	gvr, namespaced, err := c.resolver.Resolve(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.scale: %w", err)
	}

	ns := c.effectiveNamespace(p.Namespace)

	patchObj := map[string]any{
		"spec": map[string]any{
			"replicas": int64(p.Replicas),
		},
	}
	patchBytes, err := json.Marshal(patchObj)
	if err != nil {
		return nil, fmt.Errorf("k8s.scale: marshal: %w", err)
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.scale: %w", err)
	}
	defer cancel()

	patchOpts := metav1.PatchOptions{}
	if c.isDryRun(false) {
		patchOpts.DryRun = []string{metav1.DryRunAll}
	}

	patched, err := c.resourceClient(gvr, namespaced, ns).Patch(ctx, p.Name, types.MergePatchType, patchBytes, patchOpts)
	if err != nil {
		return nil, fmt.Errorf("k8s.scale: %w", err)
	}

	return unstructuredToDict(patched)
}

// autoscale creates a HorizontalPodAutoscaler.
// Signature: k8s.autoscale(kind, name, min=1, max=10, cpu_percent=80, namespace="", timeout="")
func (c *K8sClient) autoscale(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Kind       string `name:"kind" position:"0" required:"true"`
		Name       string `name:"name" position:"1" required:"true"`
		Min        int    `name:"min"`
		Max        int    `name:"max"`
		CpuPercent int    `name:"cpu_percent"`
		Namespace  string `name:"namespace"`
		Timeout    string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if p.Min == 0 {
		p.Min = 1
	}
	if p.Max == 0 {
		p.Max = 10
	}
	if p.CpuPercent == 0 {
		p.CpuPercent = 80
	}
	ns := c.effectiveNamespace(p.Namespace)

	// Resolve the target kind to get the API group
	gvr, _, err := c.resolver.Resolve(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.autoscale: %w", err)
	}

	apiVersion := gvr.Group + "/" + gvr.Version
	if gvr.Group == "" {
		apiVersion = gvr.Version
	}

	hpa := &unstructuredObj{Object: map[string]any{
		"apiVersion": "autoscaling/v2",
		"kind":       "HorizontalPodAutoscaler",
		"metadata": map[string]any{
			"name":      p.Name + "-hpa",
			"namespace": ns,
		},
		"spec": map[string]any{
			"scaleTargetRef": map[string]any{
				"apiVersion": apiVersion,
				"kind":       gvr.Resource,
				"name":       p.Name,
			},
			"minReplicas": int64(p.Min),
			"maxReplicas": int64(p.Max),
			"metrics": []any{
				map[string]any{
					"type": "Resource",
					"resource": map[string]any{
						"name": "cpu",
						"target": map[string]any{
							"type":               "Utilization",
							"averageUtilization": int64(p.CpuPercent),
						},
					},
				},
			},
		},
	}}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.autoscale: %w", err)
	}
	defer cancel()

	hpaGVR, _, _ := c.resolver.Resolve("hpa")

	createOpts := metav1.CreateOptions{}
	if c.isDryRun(false) {
		createOpts.DryRun = []string{metav1.DryRunAll}
	}

	created, err := c.dynClient.Resource(hpaGVR).Namespace(ns).Create(ctx, hpa, createOpts)
	if err != nil {
		return nil, fmt.Errorf("k8s.autoscale: %w", err)
	}

	return unstructuredToDict(created)
}

// route creates or updates an HTTPRoute resource binding a Gateway to a Service backend.
// Signature: k8s.route(name, gateway, service, port, prefix="/", host="", namespace="", timeout="")
func (c *K8sClient) route(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Name      string `name:"name" position:"0" required:"true"`
		Gateway   any    `name:"gateway"`
		Service   string `name:"service"`
		Port      int    `name:"port"`
		Prefix    string `name:"prefix"`
		Host      string `name:"host"`
		Namespace string `name:"namespace"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if p.Name == "" {
		return nil, fmt.Errorf("k8s.route: name is required")
	}
	if p.Gateway == nil {
		return nil, fmt.Errorf("k8s.route: gateway is required")
	}
	if p.Service == "" {
		return nil, fmt.Errorf("k8s.route: service is required")
	}
	if p.Port == 0 {
		return nil, fmt.Errorf("k8s.route: port is required")
	}
	if p.Prefix == "" {
		p.Prefix = "/"
	}
	ns := p.Namespace
	if ns == "" {
		ns = c.namespace
	}
	if ns == "" {
		ns = "default"
	}

	gatewayName := ""
	switch g := p.Gateway.(type) {
	case string:
		gatewayName = g
	case *KubeResource:
		if n, ok := g.data["name"].(string); ok {
			gatewayName = n
		}
	case *AttrDict:
		m := g.ToMap()
		if n := m["name"]; n != nil {
			gatewayName = fmt.Sprint(n)
		} else if md, ok := m["metadata"].(map[string]any); ok && md["name"] != nil {
			gatewayName = fmt.Sprint(md["name"])
		}
	default:
		gatewayName = fmt.Sprint(p.Gateway)
	}

	routeManifest := map[string]any{
		"apiVersion": "gateway.networking.k8s.io/v1",
		"kind":       "HTTPRoute",
		"metadata": map[string]any{
			"name":      p.Name,
			"namespace": ns,
		},
		"spec": map[string]any{
			"parentRefs": []any{
				map[string]any{"name": gatewayName},
			},
			"rules": []any{
				map[string]any{
					"matches": []any{
						map[string]any{
							"path": map[string]any{
								"type":  "PathPrefix",
								"value": p.Prefix,
							},
						},
					},
					"backendRefs": []any{
						map[string]any{
							"name": p.Service,
							"port": int64(p.Port),
						},
					},
				},
			},
		},
	}
	if p.Host != "" {
		routeManifest["spec"].(map[string]any)["hostnames"] = []any{p.Host}
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.route: %w", err)
	}
	defer cancel()

	routeData, err := json.Marshal(routeManifest)
	if err != nil {
		return nil, fmt.Errorf("k8s.route: marshal HTTPRoute: %w", err)
	}

	gvr, _, err := c.resolver.Resolve("httproute")
	if err != nil {
		gvr = schema.GroupVersionResource{
			Group:    "gateway.networking.k8s.io",
			Version:  "v1",
			Resource: "httproutes",
		}
	}

	force := true
	applyOpts := metav1.PatchOptions{
		FieldManager: "starkite",
		Force:        &force,
	}
	if c.isDryRun(false) {
		applyOpts.DryRun = []string{metav1.DryRunAll}
	}

	if _, err := c.dynClient.Resource(gvr).Namespace(ns).Patch(ctx, p.Name, types.ApplyPatchType, routeData, applyOpts); err != nil {
		return nil, fmt.Errorf("k8s.route: apply HTTPRoute: %w", err)
	}

	return NewAttrDict(map[string]any{
		"route":     p.Name,
		"gateway":   gatewayName,
		"service":   p.Service,
		"port":      int64(p.Port),
		"prefix":    p.Prefix,
		"namespace": ns,
	}), nil
}
