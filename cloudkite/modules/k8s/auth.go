package k8s

import (
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	certificatesv1 "k8s.io/api/certificates/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/project-starkite/starkite/libkite"
)

// canI evaluates RBAC permissions via SelfSubjectAccessReview or SubjectAccessReview.
// Signature: k8s.can_i(verb, resource, name="", namespace="", subresource="", group="", user="", groups=None, timeout="")
// Returns: struct(allowed=bool, denied=bool, reason=str, evaluation_error=str)
func (c *K8sClient) canI(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "can_i", c.permResource()); err != nil {
		return nil, err
	}

	var groupsVal starlark.Value
	filteredKwargs := filterKwargValue(kwargs, "groups", &groupsVal)

	var p struct {
		Verb        string `name:"verb" position:"0" required:"true"`
		Resource    string `name:"resource" position:"1" required:"true"`
		Name        string `name:"name"`
		Namespace   string `name:"namespace"`
		Subresource string `name:"subresource"`
		Group       string `name:"group"`
		User        string `name:"user"`
		Timeout     string `name:"timeout"`
	}
	if err := startype.Args(args, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}

	userGroups, err := asStringSlice(groupsVal, "k8s.can_i", "groups")
	if err != nil {
		return nil, err
	}

	resGroup := p.Group
	resName := p.Resource
	ns := c.effectiveNamespace(p.Namespace)
	if resGroup == "" && c.resolver != nil {
		if gvr, namespaced, rErr := c.resolver.Resolve(p.Resource); rErr == nil {
			resGroup = gvr.Group
			resName = gvr.Resource
			if !namespaced {
				ns = ""
			}
		}
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.can_i: %w", err)
	}
	defer cancel()

	clientset, err := c.getClientset()
	if err != nil {
		return nil, fmt.Errorf("k8s.can_i: %w", err)
	}

	attrs := &authorizationv1.ResourceAttributes{
		Namespace:   ns,
		Verb:        p.Verb,
		Group:       resGroup,
		Resource:    resName,
		Subresource: p.Subresource,
		Name:        p.Name,
	}

	var status authorizationv1.SubjectAccessReviewStatus
	if p.User != "" || len(userGroups) > 0 {
		sar, createErr := clientset.AuthorizationV1().SubjectAccessReviews().Create(ctx, &authorizationv1.SubjectAccessReview{
			Spec: authorizationv1.SubjectAccessReviewSpec{
				User:               p.User,
				Groups:             userGroups,
				ResourceAttributes: attrs,
			},
		}, metav1.CreateOptions{})
		if createErr != nil {
			return nil, fmt.Errorf("k8s.can_i: %w", createErr)
		}
		status = sar.Status
	} else {
		ssar, createErr := clientset.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authorizationv1.SelfSubjectAccessReview{
			Spec: authorizationv1.SelfSubjectAccessReviewSpec{
				ResourceAttributes: attrs,
			},
		}, metav1.CreateOptions{})
		if createErr != nil {
			return nil, fmt.Errorf("k8s.can_i: %w", createErr)
		}
		status = ssar.Status
	}

	return newK8sStruct(starlark.StringDict{
		"allowed":          starlark.Bool(status.Allowed),
		"denied":           starlark.Bool(status.Denied),
		"reason":           starlark.String(status.Reason),
		"evaluation_error": starlark.String(status.EvaluationError),
	}), nil
}

// whoami returns the authenticated Kubernetes user identity via SelfSubjectReview.
// Signature: k8s.whoami(timeout="")
// Returns: struct(username=str, uid=str, groups=list[str], extra=dict)
func (c *K8sClient) whoami(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "whoami", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Timeout string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.whoami: %w", err)
	}
	defer cancel()

	clientset, err := c.getClientset()
	if err != nil {
		return nil, fmt.Errorf("k8s.whoami: %w", err)
	}

	res, err := clientset.AuthenticationV1().SelfSubjectReviews().Create(ctx, &authenticationv1.SelfSubjectReview{}, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("k8s.whoami: %w", err)
	}

	info := res.Status.UserInfo
	extraKeys := make([]string, 0, len(info.Extra))
	for k := range info.Extra {
		extraKeys = append(extraKeys, k)
	}
	slices.Sort(extraKeys)

	extraDict := starlark.NewDict(len(extraKeys))
	for _, k := range extraKeys {
		_ = extraDict.SetKey(starlark.String(k), stringListValue([]string(info.Extra[k])))
	}

	return newK8sStruct(starlark.StringDict{
		"username": starlark.String(info.Username),
		"uid":      starlark.String(info.UID),
		"groups":   stringListValue(info.Groups),
		"extra":    extraDict,
	}), nil
}

// createToken mints a bound ServiceAccount token via the TokenRequest subresource.
// Signature: k8s.create_token(service_account, namespace="", duration="1h", audiences=None, bound_pod="", bound_pod_uid="", timeout="")
// Returns: struct(token=str, expiration_timestamp=str, service_account=str, namespace=str)
func (c *K8sClient) createToken(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "admin", "create_token", c.permResource()); err != nil {
		return nil, err
	}

	var audiencesVal starlark.Value
	filteredKwargs := filterKwargValue(kwargs, "audiences", &audiencesVal)

	var p struct {
		ServiceAccount string `name:"service_account" position:"0" required:"true"`
		Namespace      string `name:"namespace"`
		Duration       string `name:"duration"`
		BoundPod       string `name:"bound_pod"`
		BoundPodUID    string `name:"bound_pod_uid"`
		Timeout        string `name:"timeout"`
	}
	p.Duration = "1h"
	if err := startype.Args(args, filteredKwargs).Go(&p); err != nil {
		return nil, err
	}
	if p.ServiceAccount == "" {
		return nil, fmt.Errorf("k8s.create_token: service_account must be non-empty")
	}
	if p.Duration == "" {
		p.Duration = "1h"
	}

	dur, err := time.ParseDuration(p.Duration)
	if err != nil {
		return nil, fmt.Errorf("k8s.create_token: invalid duration %q: %w", p.Duration, err)
	}
	if dur <= 0 {
		return nil, fmt.Errorf("k8s.create_token: duration must be positive, got %q", p.Duration)
	}
	expSec := max(int64(dur.Seconds()), 1)

	audiences, err := asStringSlice(audiencesVal, "k8s.create_token", "audiences")
	if err != nil {
		return nil, err
	}

	ns := c.effectiveNamespace(p.Namespace)
	if c.isDryRun(false) {
		return newK8sStruct(starlark.StringDict{
			"token":                starlark.String(""),
			"expiration_timestamp": starlark.String(time.Now().UTC().Add(dur).Format(time.RFC3339)),
			"service_account":      starlark.String(p.ServiceAccount),
			"namespace":            starlark.String(ns),
		}), nil
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.create_token: %w", err)
	}
	defer cancel()

	clientset, err := c.getClientset()
	if err != nil {
		return nil, fmt.Errorf("k8s.create_token: %w", err)
	}

	req := &authenticationv1.TokenRequest{
		Spec: authenticationv1.TokenRequestSpec{
			Audiences:         audiences,
			ExpirationSeconds: &expSec,
		},
	}
	if p.BoundPod != "" {
		req.Spec.BoundObjectRef = &authenticationv1.BoundObjectReference{
			Kind:       "Pod",
			APIVersion: "v1",
			Name:       p.BoundPod,
			UID:        types.UID(p.BoundPodUID),
		}
	}

	res, err := clientset.CoreV1().ServiceAccounts(ns).CreateToken(ctx, p.ServiceAccount, req, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("k8s.create_token: %w", err)
	}

	expTS := ""
	if !res.Status.ExpirationTimestamp.IsZero() {
		expTS = res.Status.ExpirationTimestamp.UTC().Format(time.RFC3339)
	}

	return newK8sStruct(starlark.StringDict{
		"token":                starlark.String(res.Status.Token),
		"expiration_timestamp": starlark.String(expTS),
		"service_account":      starlark.String(p.ServiceAccount),
		"namespace":            starlark.String(ns),
	}), nil
}

// certificateApprove approves a Kubernetes CertificateSigningRequest via the /approval subresource.
// Signature: k8s.certificate_approve(name, message="", reason="", timeout="")
// Returns: struct(name=str, status=str, approved=bool, denied=bool, reason=str, message=str)
func (c *K8sClient) certificateApprove(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return c.updateCSRApproval(thread, args, kwargs, certificatesv1.CertificateApproved)
}

// certificateDeny denies a Kubernetes CertificateSigningRequest via the /approval subresource.
// Signature: k8s.certificate_deny(name, message="", reason="", timeout="")
// Returns: struct(name=str, status=str, approved=bool, denied=bool, reason=str, message=str)
func (c *K8sClient) certificateDeny(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return c.updateCSRApproval(thread, args, kwargs, certificatesv1.CertificateDenied)
}

func (c *K8sClient) updateCSRApproval(thread *starlark.Thread, args starlark.Tuple, kwargs []starlark.Tuple, condType certificatesv1.RequestConditionType) (starlark.Value, error) {
	opFn := "certificate_approve"
	defaultReason := "StarkiteApprove"
	defaultMessage := "Approved by Starkite"
	if condType == certificatesv1.CertificateDenied {
		opFn = "certificate_deny"
		defaultReason = "StarkiteDeny"
		defaultMessage = "Denied by Starkite"
	}
	opTitle := "k8s." + opFn

	if err := libkite.Check(thread, "k8s", "admin", opFn, c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Name    string `name:"name" position:"0" required:"true"`
		Message string `name:"message"`
		Reason  string `name:"reason"`
		Timeout string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}
	if p.Name == "" {
		return nil, fmt.Errorf("%s: name must be non-empty", opTitle)
	}
	reason := p.Reason
	if reason == "" {
		reason = defaultReason
	}
	message := p.Message
	if message == "" {
		message = defaultMessage
	}

	ctx, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", opTitle, err)
	}
	defer cancel()

	clientset, err := c.getClientset()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", opTitle, err)
	}

	csr, err := clientset.CertificatesV1().CertificateSigningRequests().Get(ctx, p.Name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", opTitle, err)
	}

	csrCopy := csr.DeepCopy()
	newCond := certificatesv1.CertificateSigningRequestCondition{
		Type:           condType,
		Status:         corev1.ConditionTrue,
		Reason:         reason,
		Message:        message,
		LastUpdateTime: metav1.Now(),
	}
	replaced := false
	for i := range csrCopy.Status.Conditions {
		if csrCopy.Status.Conditions[i].Type == condType {
			csrCopy.Status.Conditions[i] = newCond
			replaced = true
			break
		}
	}
	if !replaced {
		csrCopy.Status.Conditions = append(csrCopy.Status.Conditions, newCond)
	}

	updateOpts := metav1.UpdateOptions{}
	if c.isDryRun(false) {
		updateOpts.DryRun = []string{metav1.DryRunAll}
	}

	updated, err := clientset.CertificatesV1().CertificateSigningRequests().UpdateApproval(ctx, p.Name, csrCopy, updateOpts)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", opTitle, err)
	}

	approved := condType == certificatesv1.CertificateApproved
	denied := condType == certificatesv1.CertificateDenied
	if updated != nil {
		for _, cond := range updated.Status.Conditions {
			if cond.Type == certificatesv1.CertificateApproved && cond.Status == corev1.ConditionTrue {
				approved = true
			}
			if cond.Type == certificatesv1.CertificateDenied && cond.Status == corev1.ConditionTrue {
				denied = true
			}
			if cond.Type == condType {
				if cond.Reason != "" {
					reason = cond.Reason
				}
				if cond.Message != "" {
					message = cond.Message
				}
			}
		}
	}

	statusStr := string(condType)
	return newK8sStruct(starlark.StringDict{
		"name":     starlark.String(p.Name),
		"status":   starlark.String(statusStr),
		"approved": starlark.Bool(approved),
		"denied":   starlark.Bool(denied),
		"reason":   starlark.String(reason),
		"message":  starlark.String(message),
	}), nil
}

// listKubeContexts enumerates kubeconfig contexts offline without making cluster network calls.
// Signature: k8s.contexts(kubeconfig="")
// Returns: struct(current=str, contexts=list[struct(name=str, cluster=str, user=str, namespace=str, current=bool)])
func listKubeContexts(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return evalKubeContexts(thread, "", args, kwargs)
}

func (c *K8sClient) contextsMethod(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return evalKubeContexts(thread, c.kubeconfig, args, kwargs)
}

func evalKubeContexts(thread *starlark.Thread, defaultKubeconfig string, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var p struct {
		Kubeconfig string `name:"kubeconfig" position:"0"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}
	if p.Kubeconfig == "" {
		p.Kubeconfig = defaultKubeconfig
	}

	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if p.Kubeconfig != "" {
		if err := libkite.Check(thread, "fs", "read", "contexts", libkite.CanonicalizePath(p.Kubeconfig)); err != nil {
			return nil, err
		}
		if _, err := os.Stat(p.Kubeconfig); err != nil {
			return nil, fmt.Errorf("k8s.contexts: %w", err)
		}
		rules.ExplicitPath = p.Kubeconfig
	} else if thread != nil {
		for _, path := range rules.GetLoadingPrecedence() {
			if path == "" {
				continue
			}
			if _, statErr := os.Stat(path); statErr == nil {
				if err := libkite.Check(thread, "fs", "read", "contexts", libkite.CanonicalizePath(path)); err != nil {
					return nil, err
				}
			}
		}
	}

	rawCfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{}).RawConfig()
	if err != nil {
		return nil, fmt.Errorf("k8s.contexts: %w", err)
	}

	names := make([]string, 0, len(rawCfg.Contexts))
	for name := range rawCfg.Contexts {
		names = append(names, name)
	}
	slices.Sort(names)

	items := make([]starlark.Value, 0, len(names))
	for _, name := range names {
		ctxEntry := rawCfg.Contexts[name]
		if ctxEntry == nil {
			continue
		}
		items = append(items, newK8sStruct(starlark.StringDict{
			"name":      starlark.String(name),
			"cluster":   starlark.String(ctxEntry.Cluster),
			"user":      starlark.String(ctxEntry.AuthInfo),
			"namespace": starlark.String(ctxEntry.Namespace),
			"current":   starlark.Bool(name == rawCfg.CurrentContext),
		}))
	}

	return newK8sStruct(starlark.StringDict{
		"current":  starlark.String(rawCfg.CurrentContext),
		"contexts": starlark.NewList(items),
	}), nil
}
