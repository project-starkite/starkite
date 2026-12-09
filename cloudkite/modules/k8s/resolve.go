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
	kind       string
	namespaced bool
}

// builtinKinds maps common kind names/plurals to their GVR, canonical Kind, and namespaced flag.
var builtinKinds = map[string]resolvedGVR{
	// Core v1
	"pod":                    {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}, kind: "Pod", namespaced: true},
	"pods":                   {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}, kind: "Pod", namespaced: true},
	"service":                {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}, kind: "Service", namespaced: true},
	"services":               {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}, kind: "Service", namespaced: true},
	"svc":                    {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}, kind: "Service", namespaced: true},
	"configmap":              {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}, kind: "ConfigMap", namespaced: true},
	"configmaps":             {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}, kind: "ConfigMap", namespaced: true},
	"cm":                     {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}, kind: "ConfigMap", namespaced: true},
	"secret":                 {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "secrets"}, kind: "Secret", namespaced: true},
	"secrets":                {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "secrets"}, kind: "Secret", namespaced: true},
	"namespace":              {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "namespaces"}, kind: "Namespace", namespaced: false},
	"namespaces":             {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "namespaces"}, kind: "Namespace", namespaced: false},
	"ns":                     {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "namespaces"}, kind: "Namespace", namespaced: false},
	"node":                   {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "nodes"}, kind: "Node", namespaced: false},
	"nodes":                  {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "nodes"}, kind: "Node", namespaced: false},
	"persistentvolumeclaim":  {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumeclaims"}, kind: "PersistentVolumeClaim", namespaced: true},
	"persistentvolumeclaims": {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumeclaims"}, kind: "PersistentVolumeClaim", namespaced: true},
	"pvc":                    {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumeclaims"}, kind: "PersistentVolumeClaim", namespaced: true},
	"persistentvolume":       {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumes"}, kind: "PersistentVolume", namespaced: false},
	"persistentvolumes":      {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumes"}, kind: "PersistentVolume", namespaced: false},
	"pv":                     {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumes"}, kind: "PersistentVolume", namespaced: false},
	"serviceaccount":         {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "serviceaccounts"}, kind: "ServiceAccount", namespaced: true},
	"serviceaccounts":        {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "serviceaccounts"}, kind: "ServiceAccount", namespaced: true},
	"sa":                     {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "serviceaccounts"}, kind: "ServiceAccount", namespaced: true},
	"event":                  {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "events"}, kind: "Event", namespaced: true},
	"events":                 {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "events"}, kind: "Event", namespaced: true},
	"resourcequota":          {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "resourcequotas"}, kind: "ResourceQuota", namespaced: true},
	"resourcequotas":         {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "resourcequotas"}, kind: "ResourceQuota", namespaced: true},
	"quota":                  {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "resourcequotas"}, kind: "ResourceQuota", namespaced: true},
	"limitrange":             {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "limitranges"}, kind: "LimitRange", namespaced: true},
	"limitranges":            {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "limitranges"}, kind: "LimitRange", namespaced: true},
	"limits":                 {gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "limitranges"}, kind: "LimitRange", namespaced: true},

	// apps/v1
	"deployment":          {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, kind: "Deployment", namespaced: true},
	"deployments":         {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, kind: "Deployment", namespaced: true},
	"deploy":              {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, kind: "Deployment", namespaced: true},
	"statefulset":         {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}, kind: "StatefulSet", namespaced: true},
	"statefulsets":        {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}, kind: "StatefulSet", namespaced: true},
	"sts":                 {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}, kind: "StatefulSet", namespaced: true},
	"daemonset":           {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, kind: "DaemonSet", namespaced: true},
	"daemonsets":          {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, kind: "DaemonSet", namespaced: true},
	"ds":                  {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, kind: "DaemonSet", namespaced: true},
	"replicaset":          {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}, kind: "ReplicaSet", namespaced: true},
	"replicasets":         {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}, kind: "ReplicaSet", namespaced: true},
	"rs":                  {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}, kind: "ReplicaSet", namespaced: true},
	"controllerrevision":  {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "controllerrevisions"}, kind: "ControllerRevision", namespaced: true},
	"controllerrevisions": {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "controllerrevisions"}, kind: "ControllerRevision", namespaced: true},

	// batch/v1
	"job":      {gvr: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}, kind: "Job", namespaced: true},
	"jobs":     {gvr: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}, kind: "Job", namespaced: true},
	"cronjob":  {gvr: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "cronjobs"}, kind: "CronJob", namespaced: true},
	"cronjobs": {gvr: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "cronjobs"}, kind: "CronJob", namespaced: true},
	"cj":       {gvr: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "cronjobs"}, kind: "CronJob", namespaced: true},

	// discovery.k8s.io/v1
	"endpointslice":  {gvr: schema.GroupVersionResource{Group: "discovery.k8s.io", Version: "v1", Resource: "endpointslices"}, kind: "EndpointSlice", namespaced: true},
	"endpointslices": {gvr: schema.GroupVersionResource{Group: "discovery.k8s.io", Version: "v1", Resource: "endpointslices"}, kind: "EndpointSlice", namespaced: true},

	// networking.k8s.io/v1
	"ingress":         {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}, kind: "Ingress", namespaced: true},
	"ingresses":       {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}, kind: "Ingress", namespaced: true},
	"ing":             {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}, kind: "Ingress", namespaced: true},
	"networkpolicy":   {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"}, kind: "NetworkPolicy", namespaced: true},
	"networkpolicies": {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"}, kind: "NetworkPolicy", namespaced: true},
	"netpol":          {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"}, kind: "NetworkPolicy", namespaced: true},
	"ingressclass":    {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingressclasses"}, kind: "IngressClass", namespaced: false},
	"ingressclasses":  {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingressclasses"}, kind: "IngressClass", namespaced: false},
	"servicecidr":     {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "servicecidrs"}, kind: "ServiceCIDR", namespaced: false},
	"servicecidrs":    {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "servicecidrs"}, kind: "ServiceCIDR", namespaced: false},
	"ipaddress":       {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ipaddresses"}, kind: "IPAddress", namespaced: false},
	"ipaddresses":     {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ipaddresses"}, kind: "IPAddress", namespaced: false},

	// node.k8s.io/v1
	"runtimeclass":   {gvr: schema.GroupVersionResource{Group: "node.k8s.io", Version: "v1", Resource: "runtimeclasses"}, kind: "RuntimeClass", namespaced: false},
	"runtimeclasses": {gvr: schema.GroupVersionResource{Group: "node.k8s.io", Version: "v1", Resource: "runtimeclasses"}, kind: "RuntimeClass", namespaced: false},

	// autoscaling/v2
	"horizontalpodautoscaler":  {gvr: schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}, kind: "HorizontalPodAutoscaler", namespaced: true},
	"horizontalpodautoscalers": {gvr: schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}, kind: "HorizontalPodAutoscaler", namespaced: true},
	"hpa":                      {gvr: schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}, kind: "HorizontalPodAutoscaler", namespaced: true},

	// rbac.authorization.k8s.io/v1
	"role":                {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "roles"}, kind: "Role", namespaced: true},
	"roles":               {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "roles"}, kind: "Role", namespaced: true},
	"clusterrole":         {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"}, kind: "ClusterRole", namespaced: false},
	"clusterroles":        {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"}, kind: "ClusterRole", namespaced: false},
	"rolebinding":         {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"}, kind: "RoleBinding", namespaced: true},
	"rolebindings":        {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"}, kind: "RoleBinding", namespaced: true},
	"clusterrolebinding":  {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"}, kind: "ClusterRoleBinding", namespaced: false},
	"clusterrolebindings": {gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"}, kind: "ClusterRoleBinding", namespaced: false},

	// resource.k8s.io/v1 (Dynamic Resource Allocation)
	"deviceclass":            {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "deviceclasses"}, kind: "DeviceClass", namespaced: false},
	"deviceclasses":          {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "deviceclasses"}, kind: "DeviceClass", namespaced: false},
	"devicetaintrule":        {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "devicetaintrules"}, kind: "DeviceTaintRule", namespaced: false},
	"devicetaintrules":       {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "devicetaintrules"}, kind: "DeviceTaintRule", namespaced: false},
	"resourceclaim":          {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "resourceclaims"}, kind: "ResourceClaim", namespaced: true},
	"resourceclaims":         {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "resourceclaims"}, kind: "ResourceClaim", namespaced: true},
	"resourceclaimtemplate":  {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "resourceclaimtemplates"}, kind: "ResourceClaimTemplate", namespaced: true},
	"resourceclaimtemplates": {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "resourceclaimtemplates"}, kind: "ResourceClaimTemplate", namespaced: true},
	"resourceslice":          {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "resourceslices"}, kind: "ResourceSlice", namespaced: false},
	"resourceslices":         {gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "resourceslices"}, kind: "ResourceSlice", namespaced: false},

	// storage.k8s.io/v1
	"storageclass":            {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"}, kind: "StorageClass", namespaced: false},
	"storageclasses":          {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"}, kind: "StorageClass", namespaced: false},
	"sc":                      {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"}, kind: "StorageClass", namespaced: false},
	"volumeattachment":        {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "volumeattachments"}, kind: "VolumeAttachment", namespaced: false},
	"volumeattachments":       {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "volumeattachments"}, kind: "VolumeAttachment", namespaced: false},
	"volumeattributesclass":   {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "volumeattributesclasses"}, kind: "VolumeAttributesClass", namespaced: false},
	"volumeattributesclasses": {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "volumeattributesclasses"}, kind: "VolumeAttributesClass", namespaced: false},
	"vac":                     {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "volumeattributesclasses"}, kind: "VolumeAttributesClass", namespaced: false},
	"csidriver":               {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "csidrivers"}, kind: "CSIDriver", namespaced: false},
	"csidrivers":              {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "csidrivers"}, kind: "CSIDriver", namespaced: false},
	"csinode":                 {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "csinodes"}, kind: "CSINode", namespaced: false},
	"csinodes":                {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "csinodes"}, kind: "CSINode", namespaced: false},
	"csistoragecapacity":      {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "csistoragecapacities"}, kind: "CSIStorageCapacity", namespaced: true},
	"csistoragecapacities":    {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "csistoragecapacities"}, kind: "CSIStorageCapacity", namespaced: true},

	// policy/v1
	"poddisruptionbudget":  {gvr: schema.GroupVersionResource{Group: "policy", Version: "v1", Resource: "poddisruptionbudgets"}, kind: "PodDisruptionBudget", namespaced: true},
	"poddisruptionbudgets": {gvr: schema.GroupVersionResource{Group: "policy", Version: "v1", Resource: "poddisruptionbudgets"}, kind: "PodDisruptionBudget", namespaced: true},
	"pdb":                  {gvr: schema.GroupVersionResource{Group: "policy", Version: "v1", Resource: "poddisruptionbudgets"}, kind: "PodDisruptionBudget", namespaced: true},

	// coordination.k8s.io
	"lease":           {gvr: schema.GroupVersionResource{Group: "coordination.k8s.io", Version: "v1", Resource: "leases"}, kind: "Lease", namespaced: true},
	"leases":          {gvr: schema.GroupVersionResource{Group: "coordination.k8s.io", Version: "v1", Resource: "leases"}, kind: "Lease", namespaced: true},
	"leasecandidate":  {gvr: schema.GroupVersionResource{Group: "coordination.k8s.io", Version: "v1beta1", Resource: "leasecandidates"}, kind: "LeaseCandidate", namespaced: true},
	"leasecandidates": {gvr: schema.GroupVersionResource{Group: "coordination.k8s.io", Version: "v1beta1", Resource: "leasecandidates"}, kind: "LeaseCandidate", namespaced: true},

	// certificates.k8s.io/v1
	"certificatesigningrequest":  {gvr: schema.GroupVersionResource{Group: "certificates.k8s.io", Version: "v1", Resource: "certificatesigningrequests"}, kind: "CertificateSigningRequest", namespaced: false},
	"certificatesigningrequests": {gvr: schema.GroupVersionResource{Group: "certificates.k8s.io", Version: "v1", Resource: "certificatesigningrequests"}, kind: "CertificateSigningRequest", namespaced: false},
	"csr":                        {gvr: schema.GroupVersionResource{Group: "certificates.k8s.io", Version: "v1", Resource: "certificatesigningrequests"}, kind: "CertificateSigningRequest", namespaced: false},
	"clustertrustbundle":         {gvr: schema.GroupVersionResource{Group: "certificates.k8s.io", Version: "v1", Resource: "clustertrustbundles"}, kind: "ClusterTrustBundle", namespaced: false},
	"clustertrustbundles":        {gvr: schema.GroupVersionResource{Group: "certificates.k8s.io", Version: "v1", Resource: "clustertrustbundles"}, kind: "ClusterTrustBundle", namespaced: false},
	"podcertificaterequest":      {gvr: schema.GroupVersionResource{Group: "certificates.k8s.io", Version: "v1", Resource: "podcertificaterequests"}, kind: "PodCertificateRequest", namespaced: true},
	"podcertificaterequests":     {gvr: schema.GroupVersionResource{Group: "certificates.k8s.io", Version: "v1", Resource: "podcertificaterequests"}, kind: "PodCertificateRequest", namespaced: true},

	// gateway.networking.k8s.io
	"gatewayclass":    {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gatewayclasses"}, kind: "GatewayClass", namespaced: false},
	"gatewayclasses":  {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gatewayclasses"}, kind: "GatewayClass", namespaced: false},
	"gateway":         {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gateways"}, kind: "Gateway", namespaced: true},
	"gateways":        {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gateways"}, kind: "Gateway", namespaced: true},
	"httproute":       {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "httproutes"}, kind: "HTTPRoute", namespaced: true},
	"httproutes":      {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "httproutes"}, kind: "HTTPRoute", namespaced: true},
	"grpcroute":       {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "grpcroutes"}, kind: "GRPCRoute", namespaced: true},
	"grpcroutes":      {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "grpcroutes"}, kind: "GRPCRoute", namespaced: true},
	"referencegrant":  {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1beta1", Resource: "referencegrants"}, kind: "ReferenceGrant", namespaced: true},
	"referencegrants": {gvr: schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1beta1", Resource: "referencegrants"}, kind: "ReferenceGrant", namespaced: true},

	// scheduling.k8s.io (PriorityClass v1, Workload/PodGroup v1beta1, CompositePodGroup v1alpha3)
	"priorityclass":      {gvr: schema.GroupVersionResource{Group: "scheduling.k8s.io", Version: "v1", Resource: "priorityclasses"}, kind: "PriorityClass", namespaced: false},
	"priorityclasses":    {gvr: schema.GroupVersionResource{Group: "scheduling.k8s.io", Version: "v1", Resource: "priorityclasses"}, kind: "PriorityClass", namespaced: false},
	"pc":                 {gvr: schema.GroupVersionResource{Group: "scheduling.k8s.io", Version: "v1", Resource: "priorityclasses"}, kind: "PriorityClass", namespaced: false},
	"workload":           {gvr: schema.GroupVersionResource{Group: "scheduling.k8s.io", Version: "v1beta1", Resource: "workloads"}, kind: "Workload", namespaced: true},
	"workloads":          {gvr: schema.GroupVersionResource{Group: "scheduling.k8s.io", Version: "v1beta1", Resource: "workloads"}, kind: "Workload", namespaced: true},
	"podgroup":           {gvr: schema.GroupVersionResource{Group: "scheduling.k8s.io", Version: "v1beta1", Resource: "podgroups"}, kind: "PodGroup", namespaced: true},
	"podgroups":          {gvr: schema.GroupVersionResource{Group: "scheduling.k8s.io", Version: "v1beta1", Resource: "podgroups"}, kind: "PodGroup", namespaced: true},
	"compositepodgroup":  {gvr: schema.GroupVersionResource{Group: "scheduling.k8s.io", Version: "v1alpha3", Resource: "compositepodgroups"}, kind: "CompositePodGroup", namespaced: true},
	"compositepodgroups": {gvr: schema.GroupVersionResource{Group: "scheduling.k8s.io", Version: "v1alpha3", Resource: "compositepodgroups"}, kind: "CompositePodGroup", namespaced: true},

	// flowcontrol.apiserver.k8s.io/v1
	"flowschema":                  {gvr: schema.GroupVersionResource{Group: "flowcontrol.apiserver.k8s.io", Version: "v1", Resource: "flowschemas"}, kind: "FlowSchema", namespaced: false},
	"flowschemas":                 {gvr: schema.GroupVersionResource{Group: "flowcontrol.apiserver.k8s.io", Version: "v1", Resource: "flowschemas"}, kind: "FlowSchema", namespaced: false},
	"prioritylevelconfiguration":  {gvr: schema.GroupVersionResource{Group: "flowcontrol.apiserver.k8s.io", Version: "v1", Resource: "prioritylevelconfigurations"}, kind: "PriorityLevelConfiguration", namespaced: false},
	"prioritylevelconfigurations": {gvr: schema.GroupVersionResource{Group: "flowcontrol.apiserver.k8s.io", Version: "v1", Resource: "prioritylevelconfigurations"}, kind: "PriorityLevelConfiguration", namespaced: false},

	// admissionregistration.k8s.io/v1
	"validatingwebhookconfiguration":    {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingwebhookconfigurations"}, kind: "ValidatingWebhookConfiguration", namespaced: false},
	"validatingwebhookconfigurations":   {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingwebhookconfigurations"}, kind: "ValidatingWebhookConfiguration", namespaced: false},
	"mutatingwebhookconfiguration":      {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingwebhookconfigurations"}, kind: "MutatingWebhookConfiguration", namespaced: false},
	"mutatingwebhookconfigurations":     {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingwebhookconfigurations"}, kind: "MutatingWebhookConfiguration", namespaced: false},
	"validatingadmissionpolicy":         {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicies"}, kind: "ValidatingAdmissionPolicy", namespaced: false},
	"validatingadmissionpolicies":       {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicies"}, kind: "ValidatingAdmissionPolicy", namespaced: false},
	"vap":                               {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicies"}, kind: "ValidatingAdmissionPolicy", namespaced: false},
	"validatingadmissionpolicybinding":  {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicybindings"}, kind: "ValidatingAdmissionPolicyBinding", namespaced: false},
	"validatingadmissionpolicybindings": {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicybindings"}, kind: "ValidatingAdmissionPolicyBinding", namespaced: false},
	"vapb":                              {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicybindings"}, kind: "ValidatingAdmissionPolicyBinding", namespaced: false},
	"mutatingadmissionpolicy":           {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingadmissionpolicies"}, kind: "MutatingAdmissionPolicy", namespaced: false},
	"mutatingadmissionpolicies":         {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingadmissionpolicies"}, kind: "MutatingAdmissionPolicy", namespaced: false},
	"map":                               {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingadmissionpolicies"}, kind: "MutatingAdmissionPolicy", namespaced: false},
	"mutatingadmissionpolicybinding":    {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingadmissionpolicybindings"}, kind: "MutatingAdmissionPolicyBinding", namespaced: false},
	"mutatingadmissionpolicybindings":   {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingadmissionpolicybindings"}, kind: "MutatingAdmissionPolicyBinding", namespaced: false},
	"mapb":                              {gvr: schema.GroupVersionResource{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingadmissionpolicybindings"}, kind: "MutatingAdmissionPolicyBinding", namespaced: false},

	// apiextensions.k8s.io/v1
	"customresourcedefinition":  {gvr: schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}, kind: "CustomResourceDefinition", namespaced: false},
	"customresourcedefinitions": {gvr: schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}, kind: "CustomResourceDefinition", namespaced: false},
	"crd":                       {gvr: schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}, kind: "CustomResourceDefinition", namespaced: false},
	"crds":                      {gvr: schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}, kind: "CustomResourceDefinition", namespaced: false},
}

// builtinQualifiedKinds indexes builtinKinds by "group/resource", "group/kind", and "group/<alias>".
var builtinQualifiedKinds = func() map[string]resolvedGVR {
	m := make(map[string]resolvedGVR, len(builtinKinds)*2)
	for alias, r := range builtinKinds {
		m[r.gvr.Group+"/"+alias] = r
		m[r.gvr.Group+"/"+r.gvr.Resource] = r
		if r.kind != "" {
			m[r.gvr.Group+"/"+strings.ToLower(r.kind)] = r
		}
	}
	return m
}()

// builtinGVRKinds indexes builtinKinds by "group/version/resource", "group/version/kind", and "group/version/<alias>".
var builtinGVRKinds = func() map[string]resolvedGVR {
	m := make(map[string]resolvedGVR, len(builtinKinds)*2)
	for alias, r := range builtinKinds {
		prefix := r.gvr.Group + "/" + r.gvr.Version + "/"
		m[prefix+alias] = r
		m[prefix+r.gvr.Resource] = r
		if r.kind != "" {
			m[prefix+strings.ToLower(r.kind)] = r
		}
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
	resolved, err := r.resolveDetailed(kind)
	if err != nil {
		return schema.GroupVersionResource{}, false, err
	}
	return resolved.gvr, resolved.namespaced, nil
}

// ResolveWithKind maps a kind string to its GroupVersionResource, canonical Kind,
// and namespaced flag.
func (r *Resolver) ResolveWithKind(kind string) (schema.GroupVersionResource, string, bool, error) {
	resolved, err := r.resolveDetailed(kind)
	if err != nil {
		return schema.GroupVersionResource{}, "", false, err
	}
	return resolved.gvr, resolved.kind, resolved.namespaced, nil
}

func (r *Resolver) resolveDetailed(kind string) (resolvedGVR, error) {
	if r == nil {
		return resolvedGVR{}, fmt.Errorf("resolver is nil")
	}
	rawKind := strings.TrimSpace(kind)
	kind = strings.ToLower(rawKind)

	var lookupKey string
	switch strings.Count(kind, "/") {
	case 0:
		if resolved, ok := builtinKinds[kind]; ok {
			return resolved, nil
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
			return resolved, nil
		}
	case 2:
		parts := strings.SplitN(kind, "/", 3)
		group := parts[0]
		if group == "core" {
			group = ""
		}
		lookupKey = group + "/" + parts[1] + "/" + parts[2]
		if resolved, ok := builtinGVRKinds[lookupKey]; ok {
			return resolved, nil
		}
	default:
		lookupKey = kind
	}

	resolved, _, err := r.lookupCacheOrDiscover(kind, lookupKey)
	return resolved, err
}

// ResolveGVK resolves an explicit GroupVersionKind while preserving its declared
// API group and version rather than collapsing to unqualified kind shortcuts.
func (r *Resolver) ResolveGVK(gvk schema.GroupVersionKind) (schema.GroupVersionResource, bool, error) {
	if r == nil {
		return schema.GroupVersionResource{}, false, fmt.Errorf("resolver is nil")
	}
	rawKind := strings.TrimSpace(gvk.Kind)
	if rawKind == "" {
		return schema.GroupVersionResource{}, false, fmt.Errorf("empty kind")
	}
	group := strings.ToLower(strings.TrimSpace(gvk.Group))
	if group == "core" {
		group = ""
	}
	version := strings.TrimSpace(gvk.Version)
	if group == "" && version == "" {
		return r.Resolve(rawKind)
	}

	kindLower := strings.ToLower(rawKind)
	versionLower := strings.ToLower(version)
	qualKey := group + "/" + kindLower
	gvrKey := ""
	if versionLower != "" {
		gvrKey = group + "/" + versionLower + "/" + kindLower
		if resolved, ok := builtinGVRKinds[gvrKey]; ok {
			return resolved.gvr, resolved.namespaced, nil
		}
	}
	if resolved, ok := builtinQualifiedKinds[qualKey]; ok {
		gvr := resolved.gvr
		if version != "" {
			gvr.Version = version
		}
		return gvr, resolved.namespaced, nil
	}

	keys := []string{qualKey}
	hasExactKey := false
	if gvrKey != "" {
		keys = []string{gvrKey, qualKey}
		hasExactKey = true
	}
	resolved, matchIdx, err := r.lookupCacheOrDiscover(gvk.String(), keys...)
	if err != nil {
		return schema.GroupVersionResource{}, false, err
	}
	gvr := resolved.gvr
	if !(hasExactKey && matchIdx == 0) && version != "" {
		gvr.Version = version
	}
	return gvr, resolved.namespaced, nil
}

func lookupCacheKeys(cache map[string]resolvedGVR, keys []string) (resolvedGVR, int, bool) {
	for idx, key := range keys {
		if key == "" {
			continue
		}
		if resolved, ok := cache[key]; ok {
			return resolved, idx, true
		}
	}
	return resolvedGVR{}, -1, false
}

func (r *Resolver) lookupCacheOrDiscover(rawKind string, keys ...string) (resolvedGVR, int, error) {
	now := r.currentTime()
	r.mu.RLock()
	expired := r.isExpiredLocked(now)
	if !expired && r.cache != nil {
		if resolved, idx, ok := lookupCacheKeys(r.cache, keys); ok {
			r.mu.RUnlock()
			return resolved, idx, nil
		}
		// Avoid re-scanning cluster discovery on repeated misses within cooldown.
		if !r.lastSync.IsZero() && r.missCooldown > 0 && now.Sub(r.lastSync) < r.missCooldown {
			r.mu.RUnlock()
			return resolvedGVR{}, -1, fmt.Errorf("unknown kind %q", rawKind)
		}
	}
	r.mu.RUnlock()

	if r.discovery == nil {
		return resolvedGVR{}, -1, fmt.Errorf("unknown kind %q and no discovery client available", rawKind)
	}

	return r.refreshAndLookup(rawKind, keys)
}

func (r *Resolver) refreshAndLookup(rawKind string, keys []string) (resolvedGVR, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.currentTime()
	expired := r.isExpiredLocked(now)
	if !expired && r.cache != nil {
		if resolved, idx, ok := lookupCacheKeys(r.cache, keys); ok {
			return resolved, idx, nil
		}
		if !r.lastSync.IsZero() && r.missCooldown > 0 && now.Sub(r.lastSync) < r.missCooldown {
			return resolvedGVR{}, -1, fmt.Errorf("unknown kind %q", rawKind)
		}
	}

	lists, err := r.discovery.ServerPreferredResources()
	if err != nil && lists == nil {
		return resolvedGVR{}, -1, fmt.Errorf("failed to discover API resources: %w", err)
	}

	newCache := make(map[string]resolvedGVR, len(lists)*10)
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
				kind:       res.Kind,
				namespaced: res.Namespaced,
			}

			// Exact 3-part GVR keys
			gvrPrefix := gv.Group + "/" + gv.Version + "/"
			setIfAbsent(gvrPrefix+resLower, resolved)
			if res.SingularName != "" {
				setIfAbsent(gvrPrefix+strings.ToLower(res.SingularName), resolved)
			}
			if res.Kind != "" {
				setIfAbsent(gvrPrefix+strings.ToLower(res.Kind), resolved)
			}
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

	if resolved, idx, ok := lookupCacheKeys(r.cache, keys); ok {
		return resolved, idx, nil
	}
	return resolvedGVR{}, -1, fmt.Errorf("unknown kind %q", rawKind)
}
