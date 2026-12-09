package k8s

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	certificatesv1 "k8s.io/api/certificates/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	fakediscovery "k8s.io/client-go/discovery/fake"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/openapi"
	"k8s.io/client-go/rest"
	clienttesting "k8s.io/client-go/testing"

	"github.com/project-starkite/starkite/libkite"
)

type fakeOpenAPIClient struct {
	paths map[string]openapi.GroupVersion
	err   error
}

func (f *fakeOpenAPIClient) Paths() (map[string]openapi.GroupVersion, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.paths, nil
}

type fakeOpenAPIGV struct {
	raw []byte
	url string
}

func (g *fakeOpenAPIGV) Schema(contentType string) ([]byte, error) {
	return g.raw, nil
}

func (g *fakeOpenAPIGV) ServerRelativeURL() string {
	return g.url
}

type fakeOpenAPIDiscovery struct {
	*fakediscovery.FakeDiscovery
	oa3 openapi.Client
}

func (d *fakeOpenAPIDiscovery) OpenAPIV3() openapi.Client {
	return d.oa3
}

func newTestPermThread(t *testing.T, name string, cfg *libkite.PermissionConfig) *starlark.Thread {
	t.Helper()
	checker, err := libkite.NewPermissionChecker(cfg)
	if err != nil {
		t.Fatalf("NewPermissionChecker: %v", err)
	}
	th := &starlark.Thread{Name: name}
	libkite.SetPermissions(th, checker)
	return th
}

func structAttr(t *testing.T, s *starlarkstruct.Struct, name string) starlark.Value {
	t.Helper()
	val, err := s.Attr(name)
	if err != nil {
		t.Fatalf("struct.Attr(%q) error: %v", name, err)
	}
	return val
}

func TestK8sCanI_SelfAndImpersonated(t *testing.T) {
	cs := k8sfake.NewSimpleClientset()

	var sawSSAR *authorizationv1.SelfSubjectAccessReview
	var sawSAR *authorizationv1.SubjectAccessReview

	cs.PrependReactor("create", "selfsubjectaccessreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		req := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview).DeepCopy()
		sawSSAR = req
		req.Status = authorizationv1.SubjectAccessReviewStatus{
			Allowed: true,
			Reason:  "RBAC: allowed by RoleBinding",
		}
		return true, req, nil
	})
	cs.PrependReactor("create", "subjectaccessreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		req := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview).DeepCopy()
		sawSAR = req
		req.Status = authorizationv1.SubjectAccessReviewStatus{
			Allowed:         false,
			Denied:          true,
			Reason:          "denied by policy",
			EvaluationError: "webhook timeout fallback",
		}
		return true, req, nil
	})

	kc := &K8sClient{
		clientset: cs,
		resolver:  NewResolver(nil),
		namespace: "prod",
		restCfg:   &rest.Config{Host: "https://cluster.example.com:6443"},
	}
	th := newTestPermThread(t, "test-can-i", libkite.SandboxNetPermissions())

	// 1. SelfSubjectAccessReview with alias resolution ("deploy" -> apps/deployments)
	resVal, err := kc.canI(th, nil, starlark.Tuple{starlark.String("create"), starlark.String("deploy")}, []starlark.Tuple{
		{starlark.String("subresource"), starlark.String("scale")},
	})
	if err != nil {
		t.Fatalf("can_i self failed: %v", err)
	}
	st := resVal.(*starlarkstruct.Struct)
	if structAttr(t, st, "allowed") != starlark.True || structAttr(t, st, "denied") != starlark.False {
		t.Fatalf("unexpected can_i result: %v", st)
	}
	if structAttr(t, st, "reason") != starlark.String("RBAC: allowed by RoleBinding") {
		t.Fatalf("unexpected reason: %v", st)
	}
	if sawSSAR == nil || sawSSAR.Spec.ResourceAttributes.Group != "apps" || sawSSAR.Spec.ResourceAttributes.Resource != "deployments" {
		t.Fatalf("expected resolved ResourceAttributes apps/deployments, got %+v", sawSSAR)
	}
	if sawSSAR.Spec.ResourceAttributes.Namespace != "prod" || sawSSAR.Spec.ResourceAttributes.Subresource != "scale" {
		t.Fatalf("expected namespace=prod subresource=scale, got %+v", sawSSAR.Spec.ResourceAttributes)
	}

	// 2. Cluster-scoped resource clears default namespace
	_, err = kc.canI(th, nil, starlark.Tuple{starlark.String("list"), starlark.String("nodes")}, nil)
	if err != nil {
		t.Fatalf("can_i cluster-scoped failed: %v", err)
	}
	if sawSSAR.Spec.ResourceAttributes.Namespace != "" {
		t.Fatalf("expected empty namespace for cluster-scoped nodes, got %q", sawSSAR.Spec.ResourceAttributes.Namespace)
	}

	// 3. Impersonated SubjectAccessReview
	groupsList := starlark.NewList([]starlark.Value{starlark.String("devs"), starlark.String("ops")})
	resVal2, err := kc.canI(th, nil, starlark.Tuple{starlark.String("delete"), starlark.String("pods")}, []starlark.Tuple{
		{starlark.String("user"), starlark.String("alice")},
		{starlark.String("groups"), groupsList},
		{starlark.String("namespace"), starlark.String("kube-system")},
	})
	if err != nil {
		t.Fatalf("can_i SAR failed: %v", err)
	}
	st2 := resVal2.(*starlarkstruct.Struct)
	if structAttr(t, st2, "allowed") != starlark.False || structAttr(t, st2, "denied") != starlark.True {
		t.Fatalf("expected denied=True, got %v", st2)
	}
	if structAttr(t, st2, "evaluation_error") != starlark.String("webhook timeout fallback") {
		t.Fatalf("unexpected evaluation_error: %v", st2)
	}
	if sawSAR == nil || sawSAR.Spec.User != "alice" || len(sawSAR.Spec.Groups) != 2 || sawSAR.Spec.ResourceAttributes.Namespace != "kube-system" {
		t.Fatalf("unexpected SAR spec: %+v", sawSAR)
	}
}

func TestK8sWhoami(t *testing.T) {
	cs := k8sfake.NewSimpleClientset()
	cs.PrependReactor("create", "selfsubjectreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		req := action.(clienttesting.CreateAction).GetObject().(*authenticationv1.SelfSubjectReview).DeepCopy()
		req.Status.UserInfo = authenticationv1.UserInfo{
			Username: "system:admin",
			UID:      "uid-admin-1",
			Groups:   []string{"system:masters", "system:authenticated"},
			Extra: map[string]authenticationv1.ExtraValue{
				"scopes": {"cluster", "admin"},
			},
		}
		return true, req, nil
	})

	kc := &K8sClient{clientset: cs, resolver: NewResolver(nil), restCfg: &rest.Config{Host: "https://127.0.0.1:6443"}}
	th := newTestPermThread(t, "test-whoami", libkite.SandboxNetPermissions())

	val, err := kc.whoami(th, nil, nil, nil)
	if err != nil {
		t.Fatalf("whoami failed: %v", err)
	}
	st := val.(*starlarkstruct.Struct)
	if structAttr(t, st, "username") != starlark.String("system:admin") || structAttr(t, st, "uid") != starlark.String("uid-admin-1") {
		t.Fatalf("unexpected user identity: %v", st)
	}
	groups := structAttr(t, st, "groups").(*starlark.List)
	if groups.Len() != 2 || groups.Index(0) != starlark.String("system:masters") {
		t.Fatalf("unexpected groups: %v", groups)
	}
	extra := structAttr(t, st, "extra").(*starlark.Dict)
	scopesVal, ok, _ := extra.Get(starlark.String("scopes"))
	if !ok || scopesVal.(*starlark.List).Len() != 2 {
		t.Fatalf("unexpected extra map: %v", extra)
	}
}

func TestK8sCreateToken_AndAdminGate(t *testing.T) {
	cs := k8sfake.NewSimpleClientset(&corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Name: "builder", Namespace: "ci"},
	})
	expTime := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)

	var sawTokenReq *authenticationv1.TokenRequest
	cs.PrependReactor("create", "serviceaccounts/token", func(action clienttesting.Action) (bool, runtime.Object, error) {
		req := action.(clienttesting.CreateAction).GetObject().(*authenticationv1.TokenRequest).DeepCopy()
		sawTokenReq = req
		req.Status = authenticationv1.TokenRequestStatus{
			Token:               "eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9.fake",
			ExpirationTimestamp: metav1.NewTime(expTime),
		}
		return true, req, nil
	})

	kc := &K8sClient{
		clientset: cs,
		resolver:  NewResolver(nil),
		namespace: "ci",
		restCfg:   &rest.Config{Host: "https://cluster.example.com:6443"},
	}

	// 1. SandboxNetPermissions MUST deny create_token with k8s.admin hint (no --sandbox-net-allow).
	netThread := newTestPermThread(t, "net-only", libkite.SandboxNetPermissions())
	_, err := kc.createToken(netThread, nil, starlark.Tuple{starlark.String("builder")}, nil)
	if err == nil || !libkite.IsPermissionError(err) {
		t.Fatalf("expected PermissionError under SandboxNetPermissions, got %v", err)
	}
	if !strings.Contains(err.Error(), "--sandbox-call-allow=k8s.admin") || strings.Contains(err.Error(), "--sandbox-net-allow") {
		t.Fatalf("unexpected permission hint for create_token: %v", err)
	}

	// 2. Explicit k8s.admin grant allows minting bound token.
	adminCfg := &libkite.PermissionConfig{
		Allow:   append(libkite.SandboxNetPermissions().Allow, "k8s.admin"),
		Default: libkite.DefaultDeny,
	}
	adminThread := newTestPermThread(t, "admin", adminCfg)
	auds := starlark.NewList([]starlark.Value{starlark.String("api"), starlark.String("vault")})
	resVal, err := kc.createToken(adminThread, nil, starlark.Tuple{starlark.String("builder")}, []starlark.Tuple{
		{starlark.String("duration"), starlark.String("30m")},
		{starlark.String("audiences"), auds},
		{starlark.String("bound_pod"), starlark.String("runner-0")},
		{starlark.String("bound_pod_uid"), starlark.String("uid-runner-0")},
	})
	if err != nil {
		t.Fatalf("create_token with k8s.admin failed: %v", err)
	}
	st := resVal.(*starlarkstruct.Struct)
	if structAttr(t, st, "token") != starlark.String("eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9.fake") {
		t.Fatalf("unexpected token: %v", st)
	}
	if structAttr(t, st, "expiration_timestamp") != starlark.String("2026-12-09T18:00:00Z") {
		t.Fatalf("unexpected expiration_timestamp: %v", st)
	}
	if sawTokenReq == nil || sawTokenReq.Spec.ExpirationSeconds == nil || *sawTokenReq.Spec.ExpirationSeconds != 1800 {
		t.Fatalf("expected ExpirationSeconds=1800, got %+v", sawTokenReq)
	}
	if sawTokenReq.Spec.BoundObjectRef == nil || sawTokenReq.Spec.BoundObjectRef.Name != "runner-0" || string(sawTokenReq.Spec.BoundObjectRef.UID) != "uid-runner-0" {
		t.Fatalf("unexpected BoundObjectRef: %+v", sawTokenReq.Spec.BoundObjectRef)
	}

	// 3. Dry-run returns preview without invoking cluster.
	sawTokenReq = nil
	kc.config = &libkite.ModuleConfig{DryRun: true}
	dryVal, err := kc.createToken(adminThread, nil, starlark.Tuple{starlark.String("builder")}, nil)
	if err != nil {
		t.Fatalf("dry-run create_token failed: %v", err)
	}
	if sawTokenReq != nil {
		t.Fatal("dry-run create_token must not call API server")
	}
	if structAttr(t, dryVal.(*starlarkstruct.Struct), "service_account") != starlark.String("builder") {
		t.Fatalf("unexpected dry-run preview: %v", dryVal)
	}
}

func TestK8sCertificates_ApproveDenyAndAdminGate(t *testing.T) {
	csr1 := &certificatesv1.CertificateSigningRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "csr-node-1"},
	}
	csr2 := &certificatesv1.CertificateSigningRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "csr-node-2"},
	}
	cs := k8sfake.NewSimpleClientset(csr1, csr2)

	cs.PrependReactor("update", "certificatesigningrequests/approval", func(action clienttesting.Action) (bool, runtime.Object, error) {
		upd := action.(clienttesting.UpdateAction).GetObject().(*certificatesv1.CertificateSigningRequest).DeepCopy()
		return true, upd, nil
	})

	kc := &K8sClient{
		clientset: cs,
		resolver:  NewResolver(nil),
		restCfg:   &rest.Config{Host: "https://cluster.example.com:6443"},
	}

	// SandboxNetPermissions denies both certificate_approve and certificate_deny.
	netThread := newTestPermThread(t, "net-only", libkite.SandboxNetPermissions())
	for _, fn := range []func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error){
		kc.certificateApprove,
		kc.certificateDeny,
	} {
		_, err := fn(netThread, nil, starlark.Tuple{starlark.String("csr-node-1")}, nil)
		if err == nil || !libkite.IsPermissionError(err) || !strings.Contains(err.Error(), "k8s.admin") {
			t.Fatalf("expected k8s.admin PermissionError, got %v", err)
		}
	}

	adminCfg := &libkite.PermissionConfig{
		Allow:   append(libkite.SandboxNetPermissions().Allow, "k8s.admin"),
		Default: libkite.DefaultDeny,
	}
	adminThread := newTestPermThread(t, "admin", adminCfg)

	appVal, err := kc.certificateApprove(adminThread, nil, starlark.Tuple{starlark.String("csr-node-1")}, []starlark.Tuple{
		{starlark.String("reason"), starlark.String("VerifiedHost")},
		{starlark.String("message"), starlark.String("Identity verified")},
	})
	if err != nil {
		t.Fatalf("certificate_approve failed: %v", err)
	}
	appSt := appVal.(*starlarkstruct.Struct)
	if structAttr(t, appSt, "approved") != starlark.True || structAttr(t, appSt, "denied") != starlark.False ||
		structAttr(t, appSt, "status") != starlark.String("Approved") || structAttr(t, appSt, "reason") != starlark.String("VerifiedHost") {
		t.Fatalf("unexpected approve struct: %v", appSt)
	}

	denyVal, err := kc.certificateDeny(adminThread, nil, starlark.Tuple{starlark.String("csr-node-2")}, nil)
	if err != nil {
		t.Fatalf("certificate_deny failed: %v", err)
	}
	denySt := denyVal.(*starlarkstruct.Struct)
	if structAttr(t, denySt, "denied") != starlark.True || structAttr(t, denySt, "approved") != starlark.False ||
		structAttr(t, denySt, "status") != starlark.String("Denied") || structAttr(t, denySt, "reason") != starlark.String("StarkiteDeny") {
		t.Fatalf("unexpected deny struct: %v", denySt)
	}
}

func TestK8sExplain_NestedArrayAndCycleGuard(t *testing.T) {
	openAPIV3JSON := `{
		"components": {
			"schemas": {
				"io.k8s.api.core.v1.Pod": {
					"type": "object",
					"description": "Pod is a collection of containers that can run on a host.",
					"required": ["spec"],
					"x-kubernetes-group-version-kind": [{"group": "", "version": "v1", "kind": "Pod"}],
					"properties": {
						"metadata": {
							"description": "Standard object metadata.",
							"$ref": "#/components/schemas/io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta"
						},
						"spec": {
							"description": "Specification of the desired behavior of the pod.",
							"allOf": [{"$ref": "#/components/schemas/io.k8s.api.core.v1.PodSpec"}]
						}
					}
				},
				"io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta": {
					"type": "object",
					"description": "Metadata attached to persisted resources.",
					"properties": {
						"name": {"type": "string", "description": "Name must be unique within a namespace."}
					}
				},
				"io.k8s.api.core.v1.PodSpec": {
					"type": "object",
					"description": "PodSpec is a description of a pod.",
					"required": ["containers"],
					"properties": {
						"containers": {
							"type": "array",
							"description": "List of containers belonging to the pod.",
							"items": {"$ref": "#/components/schemas/io.k8s.api.core.v1.Container"}
						},
						"nodeName": {"type": "string", "description": "NodeName injects directly onto node."}
					}
				},
				"io.k8s.api.core.v1.Container": {
					"type": "object",
					"description": "A single application container.",
					"required": ["name"],
					"properties": {
						"name": {"type": "string", "description": "Name of the container."},
						"image": {"type": "string", "description": "Container image name."},
						"recursiveSelf": {"$ref": "#/components/schemas/io.k8s.api.core.v1.Container"}
					}
				}
			}
		}
	}`

	cs := k8sfake.NewSimpleClientset()
	fakeDisc := cs.Discovery().(*fakediscovery.FakeDiscovery)
	oaDisc := &fakeOpenAPIDiscovery{
		FakeDiscovery: fakeDisc,
		oa3: &fakeOpenAPIClient{
			paths: map[string]openapi.GroupVersion{
				"api/v1": &fakeOpenAPIGV{raw: []byte(openAPIV3JSON), url: "/openapi/v3/api/v1"},
			},
		},
	}

	kc := &K8sClient{
		clientset: cs,
		disc:      oaDisc,
		resolver:  NewResolver(oaDisc),
		restCfg:   &rest.Config{Host: "https://127.0.0.1:6443"},
	}
	th := newTestPermThread(t, "test-explain", libkite.SandboxNetPermissions())

	// 1. Root Pod explain
	rootVal, err := kc.explain(th, nil, starlark.Tuple{starlark.String("pod")}, nil)
	if err != nil {
		t.Fatalf("explain(pod) failed: %v", err)
	}
	rootSt := rootVal.(*starlarkstruct.Struct)
	if structAttr(t, rootSt, "kind") != starlark.String("Pod") || structAttr(t, rootSt, "version") != starlark.String("v1") {
		t.Fatalf("unexpected kind/version: %v", rootSt)
	}
	rootFields := structAttr(t, rootSt, "fields").(*starlark.Dict)
	specVal, ok, _ := rootFields.Get(starlark.String("spec"))
	if !ok {
		t.Fatalf("expected 'spec' in root fields: %v", rootFields)
	}
	if structAttr(t, specVal.(*starlarkstruct.Struct), "required") != starlark.True {
		t.Fatalf("expected 'spec' to be required: %v", specVal)
	}

	// 2. Array element traversal: spec.containers.image
	imgVal, err := kc.explain(th, nil, starlark.Tuple{starlark.String("Pod")}, []starlark.Tuple{
		{starlark.String("field"), starlark.String("spec.containers.image")},
	})
	if err != nil {
		t.Fatalf("explain spec.containers.image failed: %v", err)
	}
	imgSt := imgVal.(*starlarkstruct.Struct)
	if structAttr(t, imgSt, "type") != starlark.String("string") || structAttr(t, imgSt, "description") != starlark.String("Container image name.") {
		t.Fatalf("unexpected field explain: %v", imgSt)
	}

	// 3. Array field + recursive=True with self-referential cycle stops cleanly
	recVal, err := kc.explain(th, nil, starlark.Tuple{starlark.String("Pod")}, []starlark.Tuple{
		{starlark.String("field"), starlark.String("spec.containers")},
		{starlark.String("recursive"), starlark.True},
	})
	if err != nil {
		t.Fatalf("explain recursive failed: %v", err)
	}
	recSt := recVal.(*starlarkstruct.Struct)
	if structAttr(t, recSt, "type") != starlark.String("array") {
		t.Fatalf("expected type='array' for spec.containers, got %v", recSt)
	}
	cFields := structAttr(t, recSt, "fields").(*starlark.Dict)
	if _, ok, _ := cFields.Get(starlark.String("recursiveSelf")); !ok {
		t.Fatalf("expected recursiveSelf key in container fields")
	}

	// 4. Unknown field fails cleanly
	_, err = kc.explain(th, nil, starlark.Tuple{starlark.String("Pod")}, []starlark.Tuple{
		{starlark.String("field"), starlark.String("spec.nonexistent")},
	})
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected not found error, got %v", err)
	}
}

func TestK8sContexts_OfflineAndFSReadGate(t *testing.T) {
	tmpDir := t.TempDir()
	kcPath := filepath.Join(tmpDir, "kubeconfig")
	kubeYAML := `apiVersion: v1
kind: Config
current-context: prod-ctx
clusters:
  - name: dev-cluster
    cluster:
      server: https://127.0.0.1:6443
  - name: prod-cluster
    cluster:
      server: https://prod.example.com:6443
users:
  - name: dev-user
    user:
      token: dev
  - name: prod-user
    user:
      token: prod
contexts:
  - name: dev-ctx
    context:
      cluster: dev-cluster
      user: dev-user
      namespace: dev
  - name: prod-ctx
    context:
      cluster: prod-cluster
      user: prod-user
      namespace: apps
`
	if err := os.WriteFile(kcPath, []byte(kubeYAML), 0600); err != nil {
		t.Fatalf("WriteFile kubeconfig: %v", err)
	}

	// 1. Denied without fs.read permission on kcPath
	denyThread := newTestPermThread(t, "deny-fs", libkite.SandboxPathPermissions())
	_, err := listKubeContexts(denyThread, nil, nil, []starlark.Tuple{
		{starlark.String("kubeconfig"), starlark.String(kcPath)},
	})
	if err == nil || !libkite.IsPermissionError(err) || !strings.Contains(err.Error(), "fs.read") {
		t.Fatalf("expected fs.read PermissionError for k8s.contexts, got %v", err)
	}

	// 2. Allowed with explicit fs.read grant — zero cluster network I/O
	allowCfg := &libkite.PermissionConfig{
		Allow:   []string{fmt.Sprintf("fs.read(%s)", libkite.CanonicalizePath(kcPath))},
		Default: libkite.DefaultDeny,
	}
	allowThread := newTestPermThread(t, "allow-fs", allowCfg)

	m := New()
	loaded, err := m.Load(&libkite.ModuleConfig{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	k8sMod := loaded["k8s"].(starlark.HasAttrs)
	contextsFn, err := k8sMod.Attr("contexts")
	if err != nil || contextsFn == nil {
		t.Fatalf("k8s.contexts attr missing: %v", err)
	}

	val, err := starlark.Call(allowThread, contextsFn, nil, []starlark.Tuple{
		{starlark.String("kubeconfig"), starlark.String(kcPath)},
	})
	if err != nil {
		t.Fatalf("k8s.contexts failed: %v", err)
	}
	st := val.(*starlarkstruct.Struct)
	if structAttr(t, st, "current") != starlark.String("prod-ctx") {
		t.Fatalf("expected current='prod-ctx', got %v", st)
	}
	ctxList := structAttr(t, st, "contexts").(*starlark.List)
	if ctxList.Len() != 2 {
		t.Fatalf("expected 2 contexts, got %d", ctxList.Len())
	}
	// Sorted alphabetically: dev-ctx first, prod-ctx second
	first := ctxList.Index(0).(*starlarkstruct.Struct)
	second := ctxList.Index(1).(*starlarkstruct.Struct)
	if structAttr(t, first, "name") != starlark.String("dev-ctx") || structAttr(t, first, "current") != starlark.False {
		t.Fatalf("unexpected first context: %v", first)
	}
	if structAttr(t, second, "name") != starlark.String("prod-ctx") ||
		structAttr(t, second, "current") != starlark.True ||
		structAttr(t, second, "namespace") != starlark.String("apps") {
		t.Fatalf("unexpected second context: %v", second)
	}

	// 3. Client-level client.contexts() inherits c.kubeconfig and try_contexts works
	kc := &K8sClient{kubeconfig: kcPath}
	tryFn, err := kc.Attr("try_contexts")
	if err != nil || tryFn == nil {
		t.Fatalf("client.try_contexts attr missing: %v", err)
	}
	tryRes, err := starlark.Call(allowThread, tryFn, nil, nil)
	if err != nil {
		t.Fatalf("client.try_contexts failed: %v", err)
	}
	okVal, _ := tryRes.(starlark.HasAttrs).Attr("ok")
	if okVal != starlark.True {
		t.Fatalf("expected try_contexts ok=True, got %v", tryRes)
	}
}
