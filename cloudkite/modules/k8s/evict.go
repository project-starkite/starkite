package k8s

import (
	"context"
	"fmt"

	"github.com/project-starkite/starkite/libkite"
	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// evict evicts a Pod by calling the /eviction subresource, honoring PodDisruptionBudgets.
// Signature: k8s.evict(name, namespace="", grace_period=-1, dry_run=False, timeout="")
func (c *K8sClient) evict(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "write", "write", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Name        string `name:"name" position:"0" required:"true"`
		Namespace   string `name:"namespace"`
		GracePeriod int    `name:"grace_period"`
		DryRun      bool   `name:"dry_run"`
		Timeout     string `name:"timeout"`
	}
	p.GracePeriod = -1
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	if p.Name == "" {
		return nil, fmt.Errorf("k8s.evict: name is required")
	}

	ns := c.effectiveNamespace(p.Namespace)
	if ns == "" {
		ns = "default"
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.evict: %w", err)
	}
	defer cancel()

	effectiveDryRun := c.isDryRun(p.DryRun)
	if err := c.evictPod(ctx, ns, p.Name, int64(p.GracePeriod), effectiveDryRun); err != nil {
		return nil, fmt.Errorf("k8s.evict %s/%s: %w", ns, p.Name, err)
	}

	return newK8sStruct(starlark.StringDict{
		"evicted":   starlark.True,
		"name":      starlark.String(p.Name),
		"namespace": starlark.String(ns),
		"dry_run":   starlark.Bool(effectiveDryRun),
	}), nil
}

// evictPod issues a policy/v1 Eviction against a Pod's /eviction subresource.
func (c *K8sClient) evictPod(ctx context.Context, ns, name string, gracePeriod int64, dryRun bool) error {
	podGVR, _, err := c.resolver.Resolve("pod")
	if err != nil {
		return fmt.Errorf("resolve pod: %w", err)
	}

	evictionObj := map[string]any{
		"apiVersion": "policy/v1",
		"kind":       "Eviction",
		"metadata": map[string]any{
			"name":      name,
			"namespace": ns,
		},
	}
	if gracePeriod >= 0 {
		evictionObj["deleteOptions"] = map[string]any{
			"gracePeriodSeconds": gracePeriod,
		}
	}

	eviction := &unstructured.Unstructured{Object: evictionObj}
	opts := metav1.CreateOptions{}
	if dryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}

	_, err = c.dynClient.Resource(podGVR).Namespace(ns).Create(ctx, eviction, opts, "eviction")
	return err
}
