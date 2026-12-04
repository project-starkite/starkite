package k8s

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
)

const (
	defaultResolverTTL          = 5 * time.Minute
	defaultResolverMissCooldown = 30 * time.Second
)

// Resolver maps short kind names (e.g., "pods", "deployments") to their
// full GroupVersionResource using built-in shortcuts and lazy API discovery.
type Resolver struct {
	discovery    discovery.DiscoveryInterface
	cache        map[string]resolvedGVR
	mu           sync.RWMutex
	ttl          time.Duration
	missCooldown time.Duration
	lastSync     time.Time
	now          func() time.Time
}

type resolvedGVR struct {
	gvr        schema.GroupVersionResource
	namespaced bool
}

// builtinKinds maps common kind names/plurals to their GVR and namespaced flag.
var builtinKinds = map[string]resolvedGVR{
	// Core v1
	"pod":                    {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}, namespaced: true},
	"pods":                   {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}, namespaced: true},
	"service":                {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}, namespaced: true},
	"services":               {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}, namespaced: true},
	"svc":                    {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}, namespaced: true},
	"configmap":              {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}, namespaced: true},
	"configmaps":             {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}, namespaced: true},
	"cm":                     {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}, namespaced: true},
	"secret":                 {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "secrets"}, namespaced: true},
	"secrets":                {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "secrets"}, namespaced: true},
	"namespace":              {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "namespaces"}, namespaced: false},
	"namespaces":             {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "namespaces"}, namespaced: false},
	"ns":                     {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "namespaces"}, namespaced: false},
	"node":                   {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "nodes"}, namespaced: false},
	"nodes":                  {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "nodes"}, namespaced: false},
	"persistentvolumeclaim":  {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumeclaims"}, namespaced: true},
	"persistentvolumeclaims": {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumeclaims"}, namespaced: true},
	"pvc":                    {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumeclaims"}, namespaced: true},
	"persistentvolume":       {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumes"}, namespaced: false},
	"persistentvolumes":      {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumes"}, namespaced: false},
	"pv":                     {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumes"}, namespaced: false},
	"serviceaccount":         {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "serviceaccounts"}, namespaced: true},
	"serviceaccounts":        {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "serviceaccounts"}, namespaced: true},
	"sa":                     {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "serviceaccounts"}, namespaced: true},
	"event":                  {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "events"}, namespaced: true},
	"events":                 {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "events"}, namespaced: true},
	"resourcequota":          {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "resourcequotas"}, namespaced: true},
	"resourcequotas":         {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "resourcequotas"}, namespaced: true},
	"quota":                  {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "resourcequotas"}, namespaced: true},
	"limitrange":             {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "limitranges"}, namespaced: true},
	"limitranges":            {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "limitranges"}, namespaced: true},
	"limits":                 {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "limitranges"}, namespaced: true},

	// apps/v1
	"deployment":   {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, namespaced: true},
	"deployments":  {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, namespaced: true},
	"deploy":       {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, namespaced: true},
	"statefulset":  {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}, namespaced: true},
	"statefulsets": {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}, namespaced: true},
	"sts":          {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}, namespaced: true},
	"daemonset":    {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, namespaced: true},
	"daemonsets":   {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, namespaced: true},
	"ds":           {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, namespaced: true},
	"replicaset":   {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}, namespaced: true},
	"replicasets":  {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}, namespaced: true},
	"rs":           {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}, namespaced: true},

	// batch/v1
	"job":      {gvr: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}, namespaced: true},
	"jobs":     {gvr: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}, namespaced: true},
	"cronjob":  {gvr: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "cronjobs"}, namespaced: true},
	"cronjobs": {gvr: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "cronjobs"}, namespaced: true},

	// networking.k8s.io/v1
	"ingress":         {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}, namespaced: true},
	"ingresses":       {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}, namespaced: true},
	"networkpolicy":   {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"}, namespaced: true},
	"networkpolicies": {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"}, namespaced: true},

	// autoscaling/v2
	"horizontalpodautoscaler":  {gvr: schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}, namespaced: true},
	"horizontalpodautoscalers": {gvr: schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}, namespaced: true},
	"hpa":                      {gvr: schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}, namespaced: true},

	// rbac.authorization.k8s.io/v1
	"role":                {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "roles"}, namespaced: true},
	"roles":               {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "roles"}, namespaced: true},
	"clusterrole":         {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"}, namespaced: false},
	"clusterroles":        {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"}, namespaced: false},
	"rolebinding":         {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"}, namespaced: true},
	"rolebindings":        {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"}, namespaced: true},
	"clusterrolebinding":  {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"}, namespaced: false},
	"clusterrolebindings": {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"}, namespaced: false},

	// resource.k8s.io/v1 (Dynamic Resource Allocation)
	"deviceclass":            {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "deviceclasses"}, namespaced: false},
	"deviceclasses":          {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "deviceclasses"}, namespaced: false},
	"resourceclaim":          {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "resourceclaims"}, namespaced: true},
	"resourceclaims":         {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "resourceclaims"}, namespaced: true},
	"resourceclaimtemplate":  {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "resourceclaimtemplates"}, namespaced: true},
	"resourceclaimtemplates": {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "resourceclaimtemplates"}, namespaced: true},
	"resourceslice":          {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "resourceslices"}, namespaced: false},
	"resourceslices":         {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "resourceslices"}, namespaced: false},

	// storage.k8s.io/v1
	"storageclass":      {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"}, namespaced: false},
	"storageclasses":    {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"}, namespaced: false},
	"sc":                {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"}, namespaced: false},
	"volumeattachment":  {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "volumeattachments"}, namespaced: false},
	"volumeattachments": {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "volumeattachments"}, namespaced: false},
	"csidriver":         {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "csidrivers"}, namespaced: false},
	"csidrivers":        {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "csidrivers"}, namespaced: false},
	"csinode":           {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "csinodes"}, namespaced: false},
	"csinodes":          {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "csinodes"}, namespaced: false},

	// policy/v1
	"poddisruptionbudget":  {gvr: schema.GroupVersionResource{Group: "policy", Version: "v1", Resource: "poddisruptionbudgets"}, namespaced: true},
	"poddisruptionbudgets": {gvr: schema.GroupVersionResource{Group: "policy", Version: "v1", Resource: "poddisruptionbudgets"}, namespaced: true},
	"pdb":                  {gvr: schema.GroupVersionResource{Group: "policy", Version: "v1", Resource: "poddisruptionbudgets"}, namespaced: true},

	// gateway.networking.k8s.io/v1
	"gatewayclass":    {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gatewayclasses"}, namespaced: false},
	"gatewayclasses":  {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gatewayclasses"}, namespaced: false},
	"gateway":         {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gateways"}, namespaced: true},
	"gateways":        {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gateways"}, namespaced: true},
	"httproute":       {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "httproutes"}, namespaced: true},
	"httproutes":      {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "httproutes"}, namespaced: true},
	"grpcroute":       {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "grpcroutes"}, namespaced: true},
	"grpcroutes":      {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "grpcroutes"}, namespaced: true},
	"referencegrant":  {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "referencegrants"}, namespaced: true},
	"referencegrants": {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "referencegrants"}, namespaced: true},

	// scheduling.k8s.io/v1
	"priorityclass":   {gvr: schema.GroupVersionResource{Group: "scheduling.k8s.io", Version: "v1", Resource: "priorityclasses"}, namespaced: false},
	"priorityclasses": {gvr: schema.GroupVersionResource{Group: "scheduling.k8s.io", Version: "v1", Resource: "priorityclasses"}, namespaced: false},
	"pc":              {gvr: schema.GroupVersionResource{Group: "scheduling.k8s.io", Version: "v1", Resource: "priorityclasses"}, namespaced: false},

	// admissionregistration.k8s.io/v1
	"validatingwebhookconfiguration":    {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingwebhookconfigurations"}, namespaced: false},
	"validatingwebhookconfigurations":   {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingwebhookconfigurations"}, namespaced: false},
	"mutatingwebhookconfiguration":      {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingwebhookconfigurations"}, namespaced: false},
	"mutatingwebhookconfigurations":     {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingwebhookconfigurations"}, namespaced: false},
	"validatingadmissionpolicy":         {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicies"}, namespaced: false},
	"validatingadmissionpolicies":       {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicies"}, namespaced: false},
	"vap":                               {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicies"}, namespaced: false},
	"validatingadmissionpolicybinding":  {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicybindings"}, namespaced: false},
	"validatingadmissionpolicybindings": {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicybindings"}, namespaced: false},

	// apiextensions.k8s.io/v1
	"customresourcedefinition":  {gvr: schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}, namespaced: false},
	"customresourcedefinitions": {gvr: schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}, namespaced: false},
	"crd":                       {gvr: schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}, namespaced: false},
	"crds":                      {gvr: schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}, namespaced: false},
}

// builtinQualifiedKinds indexes builtinKinds by "group/resource" for O(1) qualified lookups.
var builtinQualifiedKinds = func() map[string]resolvedGVR {
	m := make(map[string]resolvedGVR, len(builtinKinds))
	for _, r := range builtinKinds {
		key := r.gvr.Group + "/" + r.gvr.Resource
		m[key] = r
	}
	return m
}()

// builtinGVRKinds indexes builtinKinds by "group/version/resource" for O(1) GVR lookups.
var builtinGVRKinds = func() map[string]resolvedGVR {
	m := make(map[string]resolvedGVR, len(builtinKinds))
	for _, r := range builtinKinds {
		key := r.gvr.Group + "/" + r.gvr.Version + "/" + r.gvr.Resource
		m[key] = r
	}
	return m
}()

// NewResolver creates a new Resolver with the given discovery client.
func NewResolver(disc discovery.DiscoveryInterface) *Resolver {
	return &Resolver{
		discovery:    disc,
		cache:        make(map[string]resolvedGVR),
		ttl:          defaultResolverTTL,
		missCooldown: defaultResolverMissCooldown,
		now:          time.Now,
	}
}

func (r *Resolver) currentTime() time.Time {
	if r != nil && r.now != nil {
		return r.now()
	}
	return time.Now()
}

func (r *Resolver) isExpiredLocked(now time.Time) bool {
	if r.lastSync.IsZero() {
		return true
	}
	return r.ttl > 0 && now.Sub(r.lastSync) >= r.ttl
}

// Invalidate clears the discovery cache so the next non-builtin lookup refreshes from API discovery.
func (r *Resolver) Invalidate() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.cache = make(map[string]resolvedGVR)
	r.lastSync = time.Time{}
	r.mu.Unlock()
}

// Resolve maps a kind string to its GroupVersionResource and namespaced flag.
// It checks built-in shortcuts first, then falls back to API discovery.
// Supports qualified forms like "apps/deployments" and "apps/v1/deployments"
// (normalizing the "core" group alias to "").
func (r *Resolver) Resolve(kind string) (schema.GroupVersionResource, bool, error) {
	if r == nil {
		return schema.GroupVersionResource{}, false, fmt.Errorf("resolver is nil")
	}
	kind = strings.ToLower(strings.TrimSpace(kind))

	var lookupKey string
	switch strings.Count(kind, "/") {
	case 0:
		if resolved, ok := builtinKinds[kind]; ok {
			return resolved.gvr, resolved.namespaced, nil
		}
		lookupKey = kind
	case 1:
		parts := strings.SplitN(kind, "/", 2)
		group := parts[0]
		if group == "core" {
			group = ""
		}
		lookupKey = group + "/" + parts[1]
		if resolved, ok := builtinQualifiedKinds[lookupKey]; ok {
			return resolved.gvr, resolved.namespaced, nil
		}
	case 2:
		parts := strings.SplitN(kind, "/", 3)
		group := parts[0]
		if group == "core" {
			group = ""
		}
		lookupKey = group + "/" + parts[1] + "/" + parts[2]
		if resolved, ok := builtinGVRKinds[lookupKey]; ok {
			return resolved.gvr, resolved.namespaced, nil
		}
	default:
		lookupKey = kind
	}

	now := r.currentTime()
	r.mu.RLock()
	expired := r.isExpiredLocked(now)
	if !expired && r.cache != nil {
		if resolved, ok := r.cache[lookupKey]; ok {
			r.mu.RUnlock()
			return resolved.gvr, resolved.namespaced, nil
		}
		// Avoid re-scanning cluster discovery on repeated misses within cooldown.
		if !r.lastSync.IsZero() && r.missCooldown > 0 && now.Sub(r.lastSync) < r.missCooldown {
			r.mu.RUnlock()
			return schema.GroupVersionResource{}, false, fmt.Errorf("unknown kind %q", kind)
		}
	}
	r.mu.RUnlock()

	if r.discovery == nil {
		return schema.GroupVersionResource{}, false, fmt.Errorf("unknown kind %q and no discovery client available", kind)
	}

	return r.refreshAndLookup(kind, lookupKey)
}

func (r *Resolver) refreshAndLookup(rawKind, lookupKey string) (schema.GroupVersionResource, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.currentTime()
	expired := r.isExpiredLocked(now)
	if !expired && r.cache != nil {
		if resolved, ok := r.cache[lookupKey]; ok {
			return resolved.gvr, resolved.namespaced, nil
		}
		if !r.lastSync.IsZero() && r.missCooldown > 0 && now.Sub(r.lastSync) < r.missCooldown {
			return schema.GroupVersionResource{}, false, fmt.Errorf("unknown kind %q", rawKind)
		}
	}

	lists, err := r.discovery.ServerPreferredResources()
	if err != nil && lists == nil {
		return schema.GroupVersionResource{}, false, fmt.Errorf("failed to discover API resources: %w", err)
	}

	newCache := make(map[string]resolvedGVR, len(lists)*8)
	setIfAbsent := func(k string, v resolvedGVR) {
		if k == "" {
			return
		}
		if _, exists := newCache[k]; !exists {
			newCache[k] = v
		}
	}

	for _, list := range lists {
		if list == nil {
			continue
		}
		gv, gvErr := schema.ParseGroupVersion(list.GroupVersion)
		if gvErr != nil {
			continue
		}
		for _, res := range list.APIResources {
			// Skip subresources (e.g. pods/status, deployments/scale) so they never shadow primary resources.
			if strings.Contains(res.Name, "/") {
				continue
			}
			resLower := strings.ToLower(res.Name)
			resolved := resolvedGVR{
				gvr:        schema.GroupVersionResource{Group: gv.Group, Version: gv.Version, Resource: res.Name},
				namespaced: res.Namespaced,
			}

			// Exact 3-part GVR key
			setIfAbsent(gv.Group+"/"+gv.Version+"/"+resLower, resolved)
			// 2-part group-qualified keys
			setIfAbsent(gv.Group+"/"+resLower, resolved)
			if res.SingularName != "" {
				setIfAbsent(gv.Group+"/"+strings.ToLower(res.SingularName), resolved)
			}
			if res.Kind != "" {
				setIfAbsent(gv.Group+"/"+strings.ToLower(res.Kind), resolved)
			}
			// 1-part unqualified keys
			setIfAbsent(resLower, resolved)
			if res.SingularName != "" {
				setIfAbsent(strings.ToLower(res.SingularName), resolved)
			}
			if res.Kind != "" {
				setIfAbsent(strings.ToLower(res.Kind), resolved)
			}
			for _, sn := range res.ShortNames {
				setIfAbsent(strings.ToLower(sn), resolved)
			}
		}
	}

	r.cache = newCache
	r.lastSync = r.currentTime()

	if resolved, ok := r.cache[lookupKey]; ok {
		return resolved.gvr, resolved.namespaced, nil
	}
	return schema.GroupVersionResource{}, false, fmt.Errorf("unknown kind %q", rawKind)
}
