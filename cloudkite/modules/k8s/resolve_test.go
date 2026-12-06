package k8s

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
)

type mockDiscovery struct {
	discovery.DiscoveryInterface
	resources []*metav1.APIResourceList
	calls     atomic.Int32
}

func (m *mockDiscovery) ServerPreferredResources() ([]*metav1.APIResourceList, error) {
	m.calls.Add(1)
	return m.resources, nil
}

func TestResolveBuiltinKinds(t *testing.T) {
	resolver := NewResolver(nil) // nil discovery — only builtins

	tests := []struct {
		kind      string
		wantGroup string
		wantRes   string
		wantNS    bool
	}{
		{"pod", "", "pods", true},
		{"pods", "", "pods", true},
		{"service", "", "services", true},
		{"svc", "", "services", true},
		{"deployment", "apps", "deployments", true},
		{"deploy", "apps", "deployments", true},
		{"statefulset", "apps", "statefulsets", true},
		{"sts", "apps", "statefulsets", true},
		{"daemonset", "apps", "daemonsets", true},
		{"ds", "apps", "daemonsets", true},
		{"configmap", "", "configmaps", true},
		{"cm", "", "configmaps", true},
		{"secret", "", "secrets", true},
		{"namespace", "", "namespaces", false},
		{"ns", "", "namespaces", false},
		{"node", "", "nodes", false},
		{"nodes", "", "nodes", false},
		{"job", "batch", "jobs", true},
		{"cronjob", "batch", "cronjobs", true},
		{"ingress", "networking.k8s.io", "ingresses", true},
		{"hpa", "autoscaling", "horizontalpodautoscalers", true},
		{"role", "rbac.authorization.k8s.io", "roles", true},
		{"clusterrole", "rbac.authorization.k8s.io", "clusterroles", false},
		{"pvc", "", "persistentvolumeclaims", true},
		{"sa", "", "serviceaccounts", true},
		{"pv", "", "persistentvolumes", false},
		{"persistentvolume", "", "persistentvolumes", false},
		{"persistentvolumes", "", "persistentvolumes", false},
		{"sc", "storage.k8s.io", "storageclasses", false},
		{"storageclass", "storage.k8s.io", "storageclasses", false},
		{"storageclasses", "storage.k8s.io", "storageclasses", false},
		{"volumeattachment", "storage.k8s.io", "volumeattachments", false},
		{"volumeattachments", "storage.k8s.io", "volumeattachments", false},
		{"csidriver", "storage.k8s.io", "csidrivers", false},
		{"csidrivers", "storage.k8s.io", "csidrivers", false},
		{"csinode", "storage.k8s.io", "csinodes", false},
		{"csinodes", "storage.k8s.io", "csinodes", false},
		{"deviceclass", "resource.k8s.io", "deviceclasses", false},
		{"deviceclasses", "resource.k8s.io", "deviceclasses", false},
		{"resourceclaim", "resource.k8s.io", "resourceclaims", true},
		{"resourceclaims", "resource.k8s.io", "resourceclaims", true},
		{"resourceclaimtemplate", "resource.k8s.io", "resourceclaimtemplates", true},
		{"resourceclaimtemplates", "resource.k8s.io", "resourceclaimtemplates", true},
		{"resourceslice", "resource.k8s.io", "resourceslices", false},
		{"resourceslices", "resource.k8s.io", "resourceslices", false},
		{"poddisruptionbudget", "policy", "poddisruptionbudgets", true},
		{"poddisruptionbudgets", "policy", "poddisruptionbudgets", true},
		{"pdb", "policy", "poddisruptionbudgets", true},
		{"gateway", "gateway.networking.k8s.io", "gateways", true},
		{"httproute", "gateway.networking.k8s.io", "httproutes", true},
		{"quota", "", "resourcequotas", true},
		{"limits", "", "limitranges", true},
		{"priorityclass", "scheduling.k8s.io", "priorityclasses", false},
		{"pc", "scheduling.k8s.io", "priorityclasses", false},
		{"validatingwebhookconfiguration", "admissionregistration.k8s.io", "validatingwebhookconfigurations", false},
		{"mutatingwebhookconfiguration", "admissionregistration.k8s.io", "mutatingwebhookconfigurations", false},
		{"vap", "admissionregistration.k8s.io", "validatingadmissionpolicies", false},
		{"crd", "apiextensions.k8s.io", "customresourcedefinitions", false},
		{"ing", "networking.k8s.io", "ingresses", true},
		{"netpol", "networking.k8s.io", "networkpolicies", true},
		{"cj", "batch", "cronjobs", true},
		{"workload", "scheduling.k8s.io", "workloads", true},
		{"podgroup", "scheduling.k8s.io", "podgroups", true},
		{"compositepodgroup", "scheduling.k8s.io", "compositepodgroups", true},
		{"volumeattributesclass", "storage.k8s.io", "volumeattributesclasses", false},
		{"vac", "storage.k8s.io", "volumeattributesclasses", false},
		{"csistoragecapacity", "storage.k8s.io", "csistoragecapacities", true},
		{"endpointslice", "discovery.k8s.io", "endpointslices", true},
		{"ingressclass", "networking.k8s.io", "ingressclasses", false},
		{"servicecidr", "networking.k8s.io", "servicecidrs", false},
		{"ipaddress", "networking.k8s.io", "ipaddresses", false},
		{"runtimeclass", "node.k8s.io", "runtimeclasses", false},
		{"lease", "coordination.k8s.io", "leases", true},
		{"leasecandidate", "coordination.k8s.io", "leasecandidates", true},
		{"csr", "certificates.k8s.io", "certificatesigningrequests", false},
		{"clustertrustbundle", "certificates.k8s.io", "clustertrustbundles", false},
		{"podcertificaterequest", "certificates.k8s.io", "podcertificaterequests", true},
		{"flowschema", "flowcontrol.apiserver.k8s.io", "flowschemas", false},
		{"prioritylevelconfiguration", "flowcontrol.apiserver.k8s.io", "prioritylevelconfigurations", false},
		{"devicetaintrule", "resource.k8s.io", "devicetaintrules", false},
	}

	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			gvr, ns, err := resolver.Resolve(tt.kind)
			if err != nil {
				t.Fatalf("Resolve(%q) error: %v", tt.kind, err)
			}
			if gvr.Group != tt.wantGroup {
				t.Errorf("Group = %q, want %q", gvr.Group, tt.wantGroup)
			}
			if gvr.Resource != tt.wantRes {
				t.Errorf("Resource = %q, want %q", gvr.Resource, tt.wantRes)
			}
			if ns != tt.wantNS {
				t.Errorf("Namespaced = %v, want %v", ns, tt.wantNS)
			}
		})
	}
}

func TestResolveCaseInsensitive(t *testing.T) {
	resolver := NewResolver(nil)

	gvr, _, err := resolver.Resolve("POD")
	if err != nil {
		t.Fatalf("Resolve(POD) error: %v", err)
	}
	if gvr.Resource != "pods" {
		t.Errorf("Resource = %q, want %q", gvr.Resource, "pods")
	}
}

func TestResolveQualified(t *testing.T) {
	resolver := NewResolver(nil)

	gvr, ns, err := resolver.Resolve("apps/deployments")
	if err != nil {
		t.Fatalf("Resolve(apps/deployments) error: %v", err)
	}
	if gvr.Group != "apps" {
		t.Errorf("Group = %q, want %q", gvr.Group, "apps")
	}
	if gvr.Resource != "deployments" {
		t.Errorf("Resource = %q, want %q", gvr.Resource, "deployments")
	}
	if !ns {
		t.Error("Namespaced = false, want true")
	}
}

func TestResolveUnknownKind(t *testing.T) {
	resolver := NewResolver(nil) // nil discovery

	_, _, err := resolver.Resolve("nonexistent")
	if err == nil {
		t.Error("expected error for unknown kind with no discovery")
	}
}

func TestResolveWhitespace(t *testing.T) {
	resolver := NewResolver(nil)

	gvr, _, err := resolver.Resolve("  pod  ")
	if err != nil {
		t.Fatalf("Resolve error: %v", err)
	}
	if gvr.Resource != "pods" {
		t.Errorf("Resource = %q, want %q", gvr.Resource, "pods")
	}
}

func TestResolveQualifiedDiscoveryCaching(t *testing.T) {
	disc := &mockDiscovery{
		resources: []*metav1.APIResourceList{
			{
				GroupVersion: "custom.example.com/v1alpha1",
				APIResources: []metav1.APIResource{
					{
						Name:         "widgets",
						SingularName: "widget",
						Kind:         "Widget",
						Namespaced:   true,
					},
				},
			},
		},
	}
	resolver := NewResolver(disc)

	// First qualified lookup triggers discovery
	gvr, ns, err := resolver.Resolve("custom.example.com/widgets")
	if err != nil {
		t.Fatalf("Resolve(custom.example.com/widgets) error: %v", err)
	}
	if gvr.Group != "custom.example.com" || gvr.Version != "v1alpha1" || gvr.Resource != "widgets" || !ns {
		t.Fatalf("unexpected resolved GVR: %+v (ns=%v)", gvr, ns)
	}
	if got := disc.calls.Load(); got != 1 {
		t.Fatalf("discovery calls = %d, want 1", got)
	}

	// Second qualified lookup hits cache without invoking discovery
	gvr2, ns2, err := resolver.Resolve("custom.example.com/widgets")
	if err != nil {
		t.Fatalf("second Resolve(custom.example.com/widgets) error: %v", err)
	}
	if gvr2 != gvr || ns2 != ns {
		t.Fatalf("cached result mismatch: %+v vs %+v", gvr2, gvr)
	}
	if got := disc.calls.Load(); got != 1 {
		t.Fatalf("discovery calls after cached lookup = %d, want 1", got)
	}
}

func TestResolve_ThreePartGVRBulkSubresourceTTLMissCooldownAndInvalidate(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	disc := &mockDiscovery{
		resources: []*metav1.APIResourceList{
			{
				GroupVersion: "custom.example.com/v1alpha1",
				APIResources: []metav1.APIResource{
					{
						Name:         "widgets/status",
						Kind:         "Widget",
						SingularName: "widget",
						Namespaced:   true,
					},
					{
						Name:         "widgets",
						SingularName: "widget",
						Kind:         "Widget",
						ShortNames:   []string{"wd"},
						Namespaced:   true,
					},
					{
						Name:         "gadgets",
						SingularName: "gadget",
						Kind:         "Gadget",
						ShortNames:   []string{"gd"},
						Namespaced:   false,
					},
				},
			},
		},
	}
	resolver := NewResolver(disc)
	resolver.now = func() time.Time { return now }

	// Builtin 3-part GVR including "core" group alias.
	gvr, ns, err := resolver.Resolve("core/v1/pods")
	if err != nil || gvr.Group != "" || gvr.Version != "v1" || gvr.Resource != "pods" || !ns {
		t.Fatalf("Resolve(core/v1/pods) = (%+v, %v, %v)", gvr, ns, err)
	}
	gvr, ns, err = resolver.Resolve("apps/v1/deployments")
	if err != nil || gvr.Group != "apps" || gvr.Version != "v1" || gvr.Resource != "deployments" || !ns {
		t.Fatalf("Resolve(apps/v1/deployments) = (%+v, %v, %v)", gvr, ns, err)
	}

	// Bulk index populates widgets, singular, kind, short name, and 3-part GVR in ONE discovery call,
	// while skipping widgets/status subresource.
	gvr, ns, err = resolver.Resolve("widget")
	if err != nil || gvr.Resource != "widgets" || !ns {
		t.Fatalf("Resolve(widget) = (%+v, %v, %v)", gvr, ns, err)
	}
	if _, _, err := resolver.Resolve("widgets/status"); err == nil {
		t.Fatal("expected subresource widgets/status not to be indexed")
	}
	if _, nsGadget, err := resolver.Resolve("gd"); err != nil || nsGadget {
		t.Fatalf("Resolve(gd) expected cluster-scoped gadget, got ns=%v err=%v", nsGadget, err)
	}
	if _, _, err := resolver.Resolve("custom.example.com/v1alpha1/widgets"); err != nil {
		t.Fatalf("Resolve 3-part discovered GVR failed: %v", err)
	}
	if got := disc.calls.Load(); got != 1 {
		t.Fatalf("expected 1 bulk discovery call, got %d", got)
	}

	// Miss within cooldown does NOT trigger discovery even after new CRD appears.
	now = now.Add(10 * time.Second)
	disc.resources[0].APIResources = append(disc.resources[0].APIResources, metav1.APIResource{
		Name: "newcrds", Kind: "NewCRD", Namespaced: true,
	})
	if _, _, err := resolver.Resolve("newcrds"); err == nil {
		t.Fatal("expected miss within cooldown")
	}
	if got := disc.calls.Load(); got != 1 {
		t.Fatalf("expected cooldown to skip discovery, got calls=%d", got)
	}

	// Miss after cooldown triggers fresh discovery and finds new CRD.
	now = now.Add(25 * time.Second)
	gvr, ns, err = resolver.Resolve("newcrds")
	if err != nil || gvr.Resource != "newcrds" || !ns {
		t.Fatalf("Resolve(newcrds) after cooldown failed: (%+v, %v, %v)", gvr, ns, err)
	}
	if got := disc.calls.Load(); got != 2 {
		t.Fatalf("expected calls=2 after cooldown, got %d", got)
	}

	// Invalidate forces immediate refresh even inside cooldown.
	now = now.Add(5 * time.Second)
	resolver.Invalidate()
	if _, _, err := resolver.Resolve("widgets"); err != nil {
		t.Fatalf("Resolve(widgets) after Invalidate failed: %v", err)
	}
	if got := disc.calls.Load(); got != 3 {
		t.Fatalf("expected calls=3 after Invalidate, got %d", got)
	}

	// Advancing past TTL triggers refresh on cached hit.
	now = now.Add(defaultResolverTTL + time.Second)
	if _, _, err := resolver.Resolve("widgets"); err != nil || disc.calls.Load() != 4 {
		t.Fatalf("expected calls=4 after TTL expiry, got %d (err=%v)", disc.calls.Load(), err)
	}
	if _, _, err := (*Resolver)(nil).Resolve("pods"); err == nil || !strings.Contains(err.Error(), "nil") {
		t.Fatalf("expected nil receiver error, got %v", err)
	}
}

func TestResolveGVK_VersionPreservationAndGroupIsolation(t *testing.T) {
	disc := &mockDiscovery{
		resources: []*metav1.APIResourceList{
			{
				GroupVersion: "networking.istio.io/v1alpha3",
				APIResources: []metav1.APIResource{
					{
						Name:       "gateways",
						Kind:       "Gateway",
						Namespaced: true,
					},
				},
			},
		},
	}
	resolver := NewResolver(disc)

	// ReferenceGrant preserves both v1beta1 (builtin default) and explicit v1.
	gvrBeta, ns, err := resolver.ResolveGVK(gvk("gateway.networking.k8s.io", "v1beta1", "ReferenceGrant"))
	if err != nil || gvrBeta.Group != "gateway.networking.k8s.io" || gvrBeta.Version != "v1beta1" || gvrBeta.Resource != "referencegrants" || !ns {
		t.Fatalf("ResolveGVK(ReferenceGrant v1beta1) = (%+v, %v, %v)", gvrBeta, ns, err)
	}
	gvrV1, _, err := resolver.ResolveGVK(gvk("gateway.networking.k8s.io", "v1", "ReferenceGrant"))
	if err != nil || gvrV1.Version != "v1" || gvrV1.Resource != "referencegrants" {
		t.Fatalf("ResolveGVK(ReferenceGrant v1) = (%+v, %v)", gvrV1, err)
	}

	// HPA declared as autoscaling/v1 must not be rewritten to autoscaling/v2.
	hpaV1, _, err := resolver.ResolveGVK(gvk("autoscaling", "v1", "HorizontalPodAutoscaler"))
	if err != nil || hpaV1.Group != "autoscaling" || hpaV1.Version != "v1" || hpaV1.Resource != "horizontalpodautoscalers" {
		t.Fatalf("ResolveGVK(HPA v1) = (%+v, %v)", hpaV1, err)
	}

	// MutatingAdmissionPolicy & Binding GA admissionregistration.k8s.io/v1.
	for _, k := range []string{"MutatingAdmissionPolicy", "MutatingAdmissionPolicyBinding"} {
		gvr, isNS, err := resolver.ResolveGVK(gvk("admissionregistration.k8s.io", "v1", k))
		if err != nil || gvr.Group != "admissionregistration.k8s.io" || gvr.Version != "v1" || isNS {
			t.Fatalf("ResolveGVK(%s) = (%+v, %v, %v)", k, gvr, isNS, err)
		}
	}
	for _, shortcut := range []string{"map", "mapb", "vapb"} {
		if _, isNS, err := resolver.Resolve(shortcut); err != nil || isNS {
			t.Fatalf("Resolve(%q) failed: ns=%v err=%v", shortcut, isNS, err)
		}
	}

	// Non-builtin group with colliding Kind ("Gateway") must resolve in its own group via discovery.
	istioGVR, isNS, err := resolver.ResolveGVK(gvk("networking.istio.io", "v1beta1", "Gateway"))
	if err != nil || istioGVR.Group != "networking.istio.io" || istioGVR.Version != "v1beta1" || istioGVR.Resource != "gateways" || !isNS {
		t.Fatalf("ResolveGVK(Istio Gateway) = (%+v, %v, %v)", istioGVR, isNS, err)
	}

	// Without discovery, explicit non-builtin group must NOT fall back to builtin gateway.networking.k8s.io.
	offline := NewResolver(nil)
	if _, _, err := offline.ResolveGVK(gvk("networking.istio.io", "v1beta1", "Gateway")); err == nil {
		t.Fatal("expected offline ResolveGVK for Istio Gateway to fail instead of falling back to gateway.networking.k8s.io")
	}

	// ResolveWithKind returns canonical PascalCase Kind for autoscale/HPA targets.
	gvr, kind, namespaced, err := offline.ResolveWithKind("deploy")
	if err != nil || gvr.Resource != "deployments" || kind != "Deployment" || !namespaced {
		t.Fatalf("ResolveWithKind(deploy) = (%+v, %q, %v, %v)", gvr, kind, namespaced, err)
	}
}

func gvk(group, version, kind string) schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: group, Version: version, Kind: kind}
}
