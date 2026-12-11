package k8s

import (
	"maps"

	"go.starlark.net/starlark"
)

// --- Metadata fields shared by all top-level resources ---
var metadataFields = map[string]*FieldSpec{
	"name":        {JSONKey: "name", Typ: FieldString, Required: true},
	"namespace":   {JSONKey: "namespace", Typ: FieldString},
	"labels":      {JSONKey: "labels", Typ: FieldDict},
	"annotations": {JSONKey: "annotations", Typ: FieldDict},
}

// mergeFields creates a new field map from metadata + spec fields.
func mergeFields(specFields map[string]*FieldSpec) map[string]*FieldSpec {
	result := make(map[string]*FieldSpec, len(metadataFields)+len(specFields))
	maps.Copy(result, metadataFields)
	maps.Copy(result, specFields)
	return result
}

// --- Top-level resource schemas ---

var podSchema = &ResourceSchema{
	Kind:       "Pod",
	APIVersion: "v1",
	Fields: mergeFields(clonePodSpecFields(podSpecFieldOpts{
		specKey:           true,
		requireContainers: true,
		defaultRestart:    "Always",
	})),
}

var deploymentSchema = &ResourceSchema{
	Kind:       "Deployment",
	APIVersion: "apps/v1",
	Fields: mergeWithPodFields(map[string]*FieldSpec{
		"replicas":          {JSONKey: "replicas", Typ: FieldInt, SpecKey: true, DefaultVal: 1},
		"selector":          {JSONKey: "selector", Typ: FieldDict, SpecKey: true},
		"template":          {JSONKey: "template", Typ: FieldKubeObject, SpecKey: true},
		"strategy":          {JSONKey: "strategy", Typ: FieldDict, SpecKey: true},
		"min_ready_seconds": {JSONKey: "minReadySeconds", Typ: FieldInt, SpecKey: true},
		"revision_history":  {JSONKey: "revisionHistoryLimit", Typ: FieldInt, SpecKey: true},
	}),
}

var statefulSetSchema = &ResourceSchema{
	Kind:       "StatefulSet",
	APIVersion: "apps/v1",
	Fields: mergeWithPodFields(map[string]*FieldSpec{
		"replicas":               {JSONKey: "replicas", Typ: FieldInt, SpecKey: true, DefaultVal: 1},
		"selector":               {JSONKey: "selector", Typ: FieldDict, SpecKey: true},
		"template":               {JSONKey: "template", Typ: FieldKubeObject, SpecKey: true},
		"service_name":           {JSONKey: "serviceName", Typ: FieldString, SpecKey: true},
		"volume_claim_templates": {JSONKey: "volumeClaimTemplates", Typ: FieldList, SpecKey: true},
		"pod_management_policy":  {JSONKey: "podManagementPolicy", Typ: FieldString, SpecKey: true},
		"persistent_volume_claim_retention_policy": {JSONKey: "persistentVolumeClaimRetentionPolicy", Typ: FieldDict, SpecKey: true},
		"pvc_retention_policy":                     {JSONKey: "persistentVolumeClaimRetentionPolicy", Typ: FieldDict, SpecKey: true},
		"ordinals":                                 {JSONKey: "ordinals", Typ: FieldDict, SpecKey: true},
	}),
}

var daemonSetSchema = &ResourceSchema{
	Kind:       "DaemonSet",
	APIVersion: "apps/v1",
	Fields: mergeWithPodFields(map[string]*FieldSpec{
		"selector":          {JSONKey: "selector", Typ: FieldDict, SpecKey: true},
		"template":          {JSONKey: "template", Typ: FieldKubeObject, SpecKey: true},
		"update_strategy":   {JSONKey: "updateStrategy", Typ: FieldDict, SpecKey: true},
		"min_ready_seconds": {JSONKey: "minReadySeconds", Typ: FieldInt, SpecKey: true},
	}),
}

var jobSchema = &ResourceSchema{
	Kind:       "Job",
	APIVersion: "batch/v1",
	Fields: mergeWithPodFields(map[string]*FieldSpec{
		"template":                {JSONKey: "template", Typ: FieldKubeObject, SpecKey: true},
		"completions":             {JSONKey: "completions", Typ: FieldInt, SpecKey: true},
		"parallelism":             {JSONKey: "parallelism", Typ: FieldInt, SpecKey: true},
		"backoff_limit":           {JSONKey: "backoffLimit", Typ: FieldInt, SpecKey: true, DefaultVal: 6},
		"active_deadline":         {JSONKey: "activeDeadlineSeconds", Typ: FieldInt, SpecKey: true},
		"ttl_after_finished":      {JSONKey: "ttlSecondsAfterFinished", Typ: FieldInt, SpecKey: true},
		"completion_mode":         {JSONKey: "completionMode", Typ: FieldString, SpecKey: true},
		"pod_failure_policy":      {JSONKey: "podFailurePolicy", Typ: FieldDict, SpecKey: true},
		"success_policy":          {JSONKey: "successPolicy", Typ: FieldDict, SpecKey: true},
		"backoff_limit_per_index": {JSONKey: "backoffLimitPerIndex", Typ: FieldInt, SpecKey: true},
		"max_failed_indexes":      {JSONKey: "maxFailedIndexes", Typ: FieldInt, SpecKey: true},
		"managed_by":              {JSONKey: "managedBy", Typ: FieldString, SpecKey: true},
		"suspend":                 {JSONKey: "suspend", Typ: FieldBool, SpecKey: true},
		"pod_replacement_policy":  {JSONKey: "podReplacementPolicy", Typ: FieldString, SpecKey: true},
		"scheduling":              {JSONKey: "scheduling", Typ: FieldDict, SpecKey: true},
	}),
}

var cronJobSchema = &ResourceSchema{
	Kind:       "CronJob",
	APIVersion: "batch/v1",
	Fields: mergeWithPodFields(map[string]*FieldSpec{
		"schedule":                  {JSONKey: "schedule", Typ: FieldString, SpecKey: true, Required: true},
		"job_template":              {JSONKey: "jobTemplate", Typ: FieldKubeObject, SpecKey: true},
		"concurrency_policy":        {JSONKey: "concurrencyPolicy", Typ: FieldString, SpecKey: true, DefaultVal: "Allow"},
		"suspend":                   {JSONKey: "suspend", Typ: FieldBool, SpecKey: true},
		"history_limit":             {JSONKey: "successfulJobsHistoryLimit", Typ: FieldInt, SpecKey: true},
		"failed_history":            {JSONKey: "failedJobsHistoryLimit", Typ: FieldInt, SpecKey: true},
		"time_zone":                 {JSONKey: "timeZone", Typ: FieldString, SpecKey: true},
		"starting_deadline_seconds": {JSONKey: "startingDeadlineSeconds", Typ: FieldInt, SpecKey: true},
	}),
}

var serviceSchema = &ResourceSchema{
	Kind:       "Service",
	APIVersion: "v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"ports":                   {JSONKey: "ports", Typ: FieldList, SpecKey: true},
		"selector":                {JSONKey: "selector", Typ: FieldDict, SpecKey: true},
		"type":                    {JSONKey: "type", Typ: FieldString, SpecKey: true, DefaultVal: "ClusterIP"},
		"cluster_ip":              {JSONKey: "clusterIP", Typ: FieldString, SpecKey: true},
		"external_ips":            {JSONKey: "externalIPs", Typ: FieldList, SpecKey: true},
		"session_affinity":        {JSONKey: "sessionAffinity", Typ: FieldString, SpecKey: true},
		"traffic_distribution":    {JSONKey: "trafficDistribution", Typ: FieldString, SpecKey: true},
		"ip_families":             {JSONKey: "ipFamilies", Typ: FieldList, SpecKey: true},
		"ip_family_policy":        {JSONKey: "ipFamilyPolicy", Typ: FieldString, SpecKey: true},
		"internal_traffic_policy": {JSONKey: "internalTrafficPolicy", Typ: FieldString, SpecKey: true},
		"external_traffic_policy": {JSONKey: "externalTrafficPolicy", Typ: FieldString, SpecKey: true},
		"load_balancer_class":     {JSONKey: "loadBalancerClass", Typ: FieldString, SpecKey: true},
	}),
}

var ingressSchema = &ResourceSchema{
	Kind:       "Ingress",
	APIVersion: "networking.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"rules":              {JSONKey: "rules", Typ: FieldList, SpecKey: true},
		"tls":                {JSONKey: "tls", Typ: FieldList, SpecKey: true},
		"default_backend":    {JSONKey: "defaultBackend", Typ: FieldDict, SpecKey: true},
		"ingress_class_name": {JSONKey: "ingressClassName", Typ: FieldString, SpecKey: true},
	}),
}

var configMapSchema = &ResourceSchema{
	Kind:       "ConfigMap",
	APIVersion: "v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"data":        {JSONKey: "data", Typ: FieldDict},
		"binary_data": {JSONKey: "binaryData", Typ: FieldDict},
		"immutable":   {JSONKey: "immutable", Typ: FieldBool},
	}),
}

var secretSchema = &ResourceSchema{
	Kind:       "Secret",
	APIVersion: "v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"data":        {JSONKey: "data", Typ: FieldDict},
		"string_data": {JSONKey: "stringData", Typ: FieldDict},
		"type":        {JSONKey: "type", Typ: FieldString, DefaultVal: "Opaque"},
		"immutable":   {JSONKey: "immutable", Typ: FieldBool},
	}),
}

var namespaceSchema = &ResourceSchema{
	Kind:       "Namespace",
	APIVersion: "v1",
	Fields: map[string]*FieldSpec{
		"name":        {JSONKey: "name", Typ: FieldString, Required: true},
		"labels":      {JSONKey: "labels", Typ: FieldDict},
		"annotations": {JSONKey: "annotations", Typ: FieldDict},
	},
}

var pvcSchema = &ResourceSchema{
	Kind:       "PersistentVolumeClaim",
	APIVersion: "v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"access_modes":                 {JSONKey: "accessModes", Typ: FieldList, SpecKey: true},
		"resources":                    {JSONKey: "resources", Typ: FieldDict, SpecKey: true},
		"storage":                      {JSONKey: "storage", Typ: FieldString}, // convenience, expanded to spec.resources.requests.storage
		"storage_class":                {JSONKey: "storageClassName", Typ: FieldString, SpecKey: true},
		"storage_class_name":           {JSONKey: "storageClassName", Typ: FieldString, SpecKey: true},
		"volume_attributes_class":      {JSONKey: "volumeAttributesClassName", Typ: FieldString, SpecKey: true},
		"volume_attributes_class_name": {JSONKey: "volumeAttributesClassName", Typ: FieldString, SpecKey: true},
		"volume_mode":                  {JSONKey: "volumeMode", Typ: FieldString, SpecKey: true},
		"volume_name":                  {JSONKey: "volumeName", Typ: FieldString, SpecKey: true},
		"selector":                     {JSONKey: "selector", Typ: FieldDict, SpecKey: true},
		"data_source":                  {JSONKey: "dataSource", Typ: FieldDict, SpecKey: true},
		"data_source_ref":              {JSONKey: "dataSourceRef", Typ: FieldDict, SpecKey: true},
	}),
}

var persistentVolumeSchema = &ResourceSchema{
	Kind:       "PersistentVolume",
	APIVersion: "v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"capacity":                         {JSONKey: "capacity", Typ: FieldDict, SpecKey: true},
		"storage":                          {JSONKey: "storage", Typ: FieldString}, // convenience, expanded to spec.capacity.storage
		"access_modes":                     {JSONKey: "accessModes", Typ: FieldList, SpecKey: true},
		"reclaim_policy":                   {JSONKey: "persistentVolumeReclaimPolicy", Typ: FieldString, SpecKey: true, DefaultVal: "Retain"},
		"persistent_volume_reclaim_policy": {JSONKey: "persistentVolumeReclaimPolicy", Typ: FieldString, SpecKey: true},
		"storage_class":                    {JSONKey: "storageClassName", Typ: FieldString, SpecKey: true},
		"storage_class_name":               {JSONKey: "storageClassName", Typ: FieldString, SpecKey: true},
		"volume_attributes_class":          {JSONKey: "volumeAttributesClassName", Typ: FieldString, SpecKey: true},
		"volume_attributes_class_name":     {JSONKey: "volumeAttributesClassName", Typ: FieldString, SpecKey: true},
		"volume_mode":                      {JSONKey: "volumeMode", Typ: FieldString, SpecKey: true},
		"claim_ref":                        {JSONKey: "claimRef", Typ: FieldDict, SpecKey: true},
		"mount_options":                    {JSONKey: "mountOptions", Typ: FieldList, SpecKey: true},
		"node_affinity":                    {JSONKey: "nodeAffinity", Typ: FieldDict, SpecKey: true},
		"csi":                              {JSONKey: "csi", Typ: FieldDict, SpecKey: true},
		"host_path":                        {JSONKey: "hostPath", Typ: FieldDict, SpecKey: true},
		"nfs":                              {JSONKey: "nfs", Typ: FieldDict, SpecKey: true},
		"local":                            {JSONKey: "local", Typ: FieldDict, SpecKey: true},
	}),
}

var storageClassSchema = &ResourceSchema{
	Kind:       "StorageClass",
	APIVersion: "storage.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"provisioner":            {JSONKey: "provisioner", Typ: FieldString, Required: true},
		"parameters":             {JSONKey: "parameters", Typ: FieldDict},
		"reclaim_policy":         {JSONKey: "reclaimPolicy", Typ: FieldString, DefaultVal: "Delete"},
		"volume_binding_mode":    {JSONKey: "volumeBindingMode", Typ: FieldString},
		"allow_volume_expansion": {JSONKey: "allowVolumeExpansion", Typ: FieldBool},
		"mount_options":          {JSONKey: "mountOptions", Typ: FieldList},
		"allowed_topologies":     {JSONKey: "allowedTopologies", Typ: FieldList},
	}),
}

var resourceQuotaSchema = &ResourceSchema{
	Kind:       "ResourceQuota",
	APIVersion: "v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"hard":           {JSONKey: "hard", Typ: FieldDict, SpecKey: true},
		"scopes":         {JSONKey: "scopes", Typ: FieldList, SpecKey: true},
		"scope_selector": {JSONKey: "scopeSelector", Typ: FieldDict, SpecKey: true},
	}),
}

var limitRangeSchema = &ResourceSchema{
	Kind:       "LimitRange",
	APIVersion: "v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"limits": {JSONKey: "limits", Typ: FieldList, SpecKey: true, Required: true},
	}),
}

var serviceAccountSchema = &ResourceSchema{
	Kind:       "ServiceAccount",
	APIVersion: "v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"secrets":                         {JSONKey: "secrets", Typ: FieldList},
		"image_pull_secrets":              {JSONKey: "imagePullSecrets", Typ: FieldList},
		"automount_service_account_token": {JSONKey: "automountServiceAccountToken", Typ: FieldBool},
	}),
}

var hpaSchema = &ResourceSchema{
	Kind:       "HorizontalPodAutoscaler",
	APIVersion: "autoscaling/v2",
	Fields: mergeFields(map[string]*FieldSpec{
		"scale_target_ref": {JSONKey: "scaleTargetRef", Typ: FieldDict, SpecKey: true, Required: true},
		"min_replicas":     {JSONKey: "minReplicas", Typ: FieldInt, SpecKey: true, DefaultVal: 1},
		"max_replicas":     {JSONKey: "maxReplicas", Typ: FieldInt, SpecKey: true, Required: true},
		"metrics":          {JSONKey: "metrics", Typ: FieldList, SpecKey: true},
		"behavior":         {JSONKey: "behavior", Typ: FieldDict, SpecKey: true},
	}),
}

var roleSchema = &ResourceSchema{
	Kind:       "Role",
	APIVersion: "rbac.authorization.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"rules": {JSONKey: "rules", Typ: FieldList},
	}),
}

var clusterRoleSchema = &ResourceSchema{
	Kind:       "ClusterRole",
	APIVersion: "rbac.authorization.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"rules":            {JSONKey: "rules", Typ: FieldList},
		"aggregation_rule": {JSONKey: "aggregationRule", Typ: FieldDict},
	}),
}

var roleBindingSchema = &ResourceSchema{
	Kind:       "RoleBinding",
	APIVersion: "rbac.authorization.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"role_ref": {JSONKey: "roleRef", Typ: FieldKubeObject, Required: true},
		"subjects": {JSONKey: "subjects", Typ: FieldList},
	}),
}

var clusterRoleBindingSchema = &ResourceSchema{
	Kind:       "ClusterRoleBinding",
	APIVersion: "rbac.authorization.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"role_ref": {JSONKey: "roleRef", Typ: FieldKubeObject, Required: true},
		"subjects": {JSONKey: "subjects", Typ: FieldList},
	}),
}

var networkPolicySchema = &ResourceSchema{
	Kind:       "NetworkPolicy",
	APIVersion: "networking.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"pod_selector": {JSONKey: "podSelector", Typ: FieldDict, SpecKey: true},
		"ingress":      {JSONKey: "ingress", Typ: FieldList, SpecKey: true},
		"egress":       {JSONKey: "egress", Typ: FieldList, SpecKey: true},
		"policy_types": {JSONKey: "policyTypes", Typ: FieldList, SpecKey: true},
	}),
}

// --- resource.k8s.io/v1 schemas (Dynamic Resource Allocation) ---

var deviceClassSchema = &ResourceSchema{
	Kind:       "DeviceClass",
	APIVersion: "resource.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"selectors":              {JSONKey: "selectors", Typ: FieldList, SpecKey: true},
		"config":                 {JSONKey: "config", Typ: FieldList, SpecKey: true},
		"extended_resource_name": {JSONKey: "extendedResourceName", Typ: FieldString, SpecKey: true},
	}),
}

var deviceTaintRuleSchema = &ResourceSchema{
	Kind:       "DeviceTaintRule",
	APIVersion: "resource.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"device_selector": {JSONKey: "deviceSelector", Typ: FieldDict, SpecKey: true},
		"taint":           {JSONKey: "taint", Typ: FieldDict, SpecKey: true, Required: true},
	}),
}

var resourceClaimSchema = &ResourceSchema{
	Kind:       "ResourceClaim",
	APIVersion: "resource.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"devices":            {JSONKey: "devices", Typ: FieldDict, SpecKey: true},
		"device_class":       {JSONKey: "deviceClassName", Typ: FieldString},
		"count":              {JSONKey: "count", Typ: FieldInt},
		"allocation_mode":    {JSONKey: "allocationMode", Typ: FieldString},
		"request_name":       {JSONKey: "requestName", Typ: FieldString},
		"selectors":          {JSONKey: "selectors", Typ: FieldList},
		"device_tolerations": {JSONKey: "deviceTolerations", Typ: FieldList},
	}),
}

var resourceClaimTemplateSchema = &ResourceSchema{
	Kind:       "ResourceClaimTemplate",
	APIVersion: "resource.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"spec":           {JSONKey: "spec", Typ: FieldKubeObject, SpecKey: true},
		"claim_metadata": {JSONKey: "metadata", Typ: FieldDict},
	}),
}

var resourceSliceSchema = &ResourceSchema{
	Kind:       "ResourceSlice",
	APIVersion: "resource.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"node_name":                 {JSONKey: "nodeName", Typ: FieldString, SpecKey: true},
		"node_selector":             {JSONKey: "nodeSelector", Typ: FieldDict, SpecKey: true},
		"all_nodes":                 {JSONKey: "allNodes", Typ: FieldBool, SpecKey: true},
		"per_device_node_selection": {JSONKey: "perDeviceNodeSelection", Typ: FieldBool, SpecKey: true},
		"driver":                    {JSONKey: "driver", Typ: FieldString, SpecKey: true},
		"pool":                      {JSONKey: "pool", Typ: FieldDict, SpecKey: true},
		"devices":                   {JSONKey: "devices", Typ: FieldList, SpecKey: true},
		"shared_counters":           {JSONKey: "sharedCounters", Typ: FieldList, SpecKey: true},
	}),
}

// --- gateway.networking.k8s.io/v1 schemas (Gateway API) ---

var gatewayClassSchema = &ResourceSchema{
	Kind:       "GatewayClass",
	APIVersion: "gateway.networking.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"controller_name": {JSONKey: "controllerName", Typ: FieldString, SpecKey: true, Required: true},
		"description":     {JSONKey: "description", Typ: FieldString, SpecKey: true},
		"parameters_ref":  {JSONKey: "parametersRef", Typ: FieldDict, SpecKey: true},
	}),
}

var gatewaySchema = &ResourceSchema{
	Kind:       "Gateway",
	APIVersion: "gateway.networking.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"gateway_class":      {JSONKey: "gatewayClassName", Typ: FieldString, SpecKey: true},
		"gateway_class_name": {JSONKey: "gatewayClassName", Typ: FieldString, SpecKey: true},
		"listeners":          {JSONKey: "listeners", Typ: FieldList, SpecKey: true, Required: true},
		"addresses":          {JSONKey: "addresses", Typ: FieldList, SpecKey: true},
		"infrastructure":     {JSONKey: "infrastructure", Typ: FieldDict, SpecKey: true},
	}),
}

var httpRouteSchema = &ResourceSchema{
	Kind:       "HTTPRoute",
	APIVersion: "gateway.networking.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"parent_refs": {JSONKey: "parentRefs", Typ: FieldList, SpecKey: true},
		"hostnames":   {JSONKey: "hostnames", Typ: FieldList, SpecKey: true},
		"rules":       {JSONKey: "rules", Typ: FieldList, SpecKey: true},
	}),
}

var grpcRouteSchema = &ResourceSchema{
	Kind:       "GRPCRoute",
	APIVersion: "gateway.networking.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"parent_refs": {JSONKey: "parentRefs", Typ: FieldList, SpecKey: true},
		"hostnames":   {JSONKey: "hostnames", Typ: FieldList, SpecKey: true},
		"rules":       {JSONKey: "rules", Typ: FieldList, SpecKey: true},
	}),
}

var referenceGrantSchema = &ResourceSchema{
	Kind:       "ReferenceGrant",
	APIVersion: "gateway.networking.k8s.io/v1beta1",
	Fields: mergeFields(map[string]*FieldSpec{
		"from":      {JSONKey: "from", Typ: FieldList, SpecKey: true},
		"from_refs": {JSONKey: "from", Typ: FieldList, SpecKey: true},
		"to":        {JSONKey: "to", Typ: FieldList, SpecKey: true},
		"to_refs":   {JSONKey: "to", Typ: FieldList, SpecKey: true},
	}),
}

// --- admissionregistration.k8s.io schemas (In-Tree Admission Governance) ---

var validatingAdmissionPolicySchema = &ResourceSchema{
	Kind:       "ValidatingAdmissionPolicy",
	APIVersion: "admissionregistration.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"validations":       {JSONKey: "validations", Typ: FieldList, SpecKey: true},
		"match_constraints": {JSONKey: "matchConstraints", Typ: FieldDict, SpecKey: true},
		"match_conditions":  {JSONKey: "matchConditions", Typ: FieldList, SpecKey: true},
		"failure_policy":    {JSONKey: "failurePolicy", Typ: FieldString, SpecKey: true},
		"param_kind":        {JSONKey: "paramKind", Typ: FieldDict, SpecKey: true},
		"audit_annotations": {JSONKey: "auditAnnotations", Typ: FieldList, SpecKey: true},
		"variables":         {JSONKey: "variables", Typ: FieldList, SpecKey: true},
	}),
}

var validatingAdmissionPolicyBindingSchema = &ResourceSchema{
	Kind:       "ValidatingAdmissionPolicyBinding",
	APIVersion: "admissionregistration.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"policy_name":        {JSONKey: "policyName", Typ: FieldString, SpecKey: true, Required: true},
		"validation_actions": {JSONKey: "validationActions", Typ: FieldList, SpecKey: true},
		"match_resources":    {JSONKey: "matchResources", Typ: FieldDict, SpecKey: true},
		"param_ref":          {JSONKey: "paramRef", Typ: FieldDict, SpecKey: true},
	}),
}

var mutatingAdmissionPolicySchema = &ResourceSchema{
	Kind:       "MutatingAdmissionPolicy",
	APIVersion: "admissionregistration.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"mutations":           {JSONKey: "mutations", Typ: FieldList, SpecKey: true},
		"match_constraints":   {JSONKey: "matchConstraints", Typ: FieldDict, SpecKey: true},
		"match_conditions":    {JSONKey: "matchConditions", Typ: FieldList, SpecKey: true},
		"failure_policy":      {JSONKey: "failurePolicy", Typ: FieldString, SpecKey: true},
		"param_kind":          {JSONKey: "paramKind", Typ: FieldDict, SpecKey: true},
		"reinvocation_policy": {JSONKey: "reinvocationPolicy", Typ: FieldString, SpecKey: true},
		"variables":           {JSONKey: "variables", Typ: FieldList, SpecKey: true},
	}),
}

var mutatingAdmissionPolicyBindingSchema = &ResourceSchema{
	Kind:       "MutatingAdmissionPolicyBinding",
	APIVersion: "admissionregistration.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"policy_name":     {JSONKey: "policyName", Typ: FieldString, SpecKey: true, Required: true},
		"match_resources": {JSONKey: "matchResources", Typ: FieldDict, SpecKey: true},
		"param_ref":       {JSONKey: "paramRef", Typ: FieldDict, SpecKey: true},
	}),
}

var podDisruptionBudgetSchema = &ResourceSchema{
	Kind:       "PodDisruptionBudget",
	APIVersion: "policy/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"min_available":                 {JSONKey: "minAvailable", Typ: FieldAny, SpecKey: true},
		"max_unavailable":               {JSONKey: "maxUnavailable", Typ: FieldAny, SpecKey: true},
		"selector":                      {JSONKey: "selector", Typ: FieldDict, SpecKey: true},
		"unhealthy_pod_eviction_policy": {JSONKey: "unhealthyPodEvictionPolicy", Typ: FieldString, SpecKey: true},
	}),
}

var priorityClassSchema = &ResourceSchema{
	Kind:       "PriorityClass",
	APIVersion: "scheduling.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"value":             {JSONKey: "value", Typ: FieldInt, Required: true},
		"global_default":    {JSONKey: "globalDefault", Typ: FieldBool},
		"description":       {JSONKey: "description", Typ: FieldString},
		"preemption_policy": {JSONKey: "preemptionPolicy", Typ: FieldString},
	}),
}

var validatingWebhookConfigSchema = &ResourceSchema{
	Kind:       "ValidatingWebhookConfiguration",
	APIVersion: "admissionregistration.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"webhooks": {JSONKey: "webhooks", Typ: FieldList},
	}),
}

var mutatingWebhookConfigSchema = &ResourceSchema{
	Kind:       "MutatingWebhookConfiguration",
	APIVersion: "admissionregistration.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"webhooks": {JSONKey: "webhooks", Typ: FieldList},
	}),
}

// --- scheduling.k8s.io/v1beta1 & v1alpha3 schemas (Workload-Aware Scheduling) ---

var workloadSchema = &ResourceSchema{
	Kind:       "Workload",
	APIVersion: "scheduling.k8s.io/v1beta1",
	Fields: mergeFields(map[string]*FieldSpec{
		"controller_ref":                {JSONKey: "controllerRef", Typ: FieldDict, SpecKey: true},
		"pod_group_templates":           {JSONKey: "podGroupTemplates", Typ: FieldList, SpecKey: true, Required: true},
		"composite_pod_group_templates": {JSONKey: "compositePodGroupTemplates", Typ: FieldList, SpecKey: true},
	}),
}

var podGroupSchema = &ResourceSchema{
	Kind:       "PodGroup",
	APIVersion: "scheduling.k8s.io/v1beta1",
	Fields: mergeFields(map[string]*FieldSpec{
		"parent_composite_pod_group_name": {JSONKey: "parentCompositePodGroupName", Typ: FieldString, SpecKey: true},
		"workload_ref":                    {JSONKey: "workloadRef", Typ: FieldDict, SpecKey: true},
		"scheduling_policy":               {JSONKey: "schedulingPolicy", Typ: FieldDict, SpecKey: true, Required: true},
		"scheduling_constraints":          {JSONKey: "schedulingConstraints", Typ: FieldDict, SpecKey: true},
		"resource_claims":                 {JSONKey: "resourceClaims", Typ: FieldList, SpecKey: true},
		"disruption_mode":                 {JSONKey: "disruptionMode", Typ: FieldDict, SpecKey: true},
		"priority_class_name":             {JSONKey: "priorityClassName", Typ: FieldString, SpecKey: true},
		"priority":                        {JSONKey: "priority", Typ: FieldInt, SpecKey: true},
		"preemption_policy":               {JSONKey: "preemptionPolicy", Typ: FieldString, SpecKey: true},
	}),
}

var compositePodGroupSchema = &ResourceSchema{
	Kind:       "CompositePodGroup",
	APIVersion: "scheduling.k8s.io/v1alpha3",
	Fields: mergeFields(map[string]*FieldSpec{
		"parent_composite_pod_group_name": {JSONKey: "parentCompositePodGroupName", Typ: FieldString, SpecKey: true},
		"workload_ref":                    {JSONKey: "workloadRef", Typ: FieldDict, SpecKey: true, Required: true},
		"scheduling_policy":               {JSONKey: "schedulingPolicy", Typ: FieldDict, SpecKey: true, Required: true},
		"scheduling_constraints":          {JSONKey: "schedulingConstraints", Typ: FieldDict, SpecKey: true},
		"disruption_mode":                 {JSONKey: "disruptionMode", Typ: FieldDict, SpecKey: true},
		"priority_class_name":             {JSONKey: "priorityClassName", Typ: FieldString, SpecKey: true},
		"priority":                        {JSONKey: "priority", Typ: FieldInt, SpecKey: true},
		"preemption_policy":               {JSONKey: "preemptionPolicy", Typ: FieldString, SpecKey: true},
	}),
}

// --- storage.k8s.io/v1 schemas ---

var volumeAttributesClassSchema = &ResourceSchema{
	Kind:       "VolumeAttributesClass",
	APIVersion: "storage.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"driver_name": {JSONKey: "driverName", Typ: FieldString, Required: true},
		"parameters":  {JSONKey: "parameters", Typ: FieldDict},
	}),
}

var csiDriverSchema = &ResourceSchema{
	Kind:       "CSIDriver",
	APIVersion: "storage.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"attach_required":                        {JSONKey: "attachRequired", Typ: FieldBool, SpecKey: true},
		"pod_info_on_mount":                      {JSONKey: "podInfoOnMount", Typ: FieldBool, SpecKey: true},
		"volume_lifecycle_modes":                 {JSONKey: "volumeLifecycleModes", Typ: FieldList, SpecKey: true},
		"storage_capacity":                       {JSONKey: "storageCapacity", Typ: FieldBool, SpecKey: true},
		"fs_group_policy":                        {JSONKey: "fsGroupPolicy", Typ: FieldString, SpecKey: true},
		"token_requests":                         {JSONKey: "tokenRequests", Typ: FieldList, SpecKey: true},
		"requires_republish":                     {JSONKey: "requiresRepublish", Typ: FieldBool, SpecKey: true},
		"se_linux_mount":                         {JSONKey: "seLinuxMount", Typ: FieldBool, SpecKey: true},
		"node_allocatable_update_period_seconds": {JSONKey: "nodeAllocatableUpdatePeriodSeconds", Typ: FieldInt, SpecKey: true},
		"service_account_token_in_secrets":       {JSONKey: "serviceAccountTokenInSecrets", Typ: FieldBool, SpecKey: true},
		"prevent_pod_scheduling_if_missing":      {JSONKey: "preventPodSchedulingIfMissing", Typ: FieldBool, SpecKey: true},
	}),
}

var csiStorageCapacitySchema = &ResourceSchema{
	Kind:       "CSIStorageCapacity",
	APIVersion: "storage.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"node_topology":       {JSONKey: "nodeTopology", Typ: FieldDict},
		"storage_class_name":  {JSONKey: "storageClassName", Typ: FieldString, Required: true},
		"capacity":            {JSONKey: "capacity", Typ: FieldString},
		"maximum_volume_size": {JSONKey: "maximumVolumeSize", Typ: FieldString},
	}),
}

// --- discovery.k8s.io/v1, networking.k8s.io/v1, node.k8s.io/v1 schemas ---

var endpointSliceSchema = &ResourceSchema{
	Kind:       "EndpointSlice",
	APIVersion: "discovery.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"address_type": {JSONKey: "addressType", Typ: FieldString, Required: true},
		"endpoints":    {JSONKey: "endpoints", Typ: FieldList},
		"ports":        {JSONKey: "ports", Typ: FieldList},
	}),
}

var ingressClassSchema = &ResourceSchema{
	Kind:       "IngressClass",
	APIVersion: "networking.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"controller": {JSONKey: "controller", Typ: FieldString, SpecKey: true},
		"parameters": {JSONKey: "parameters", Typ: FieldDict, SpecKey: true},
	}),
}

var serviceCIDRSchema = &ResourceSchema{
	Kind:       "ServiceCIDR",
	APIVersion: "networking.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"cidrs": {JSONKey: "cidrs", Typ: FieldList, SpecKey: true},
	}),
}

var ipAddressSchema = &ResourceSchema{
	Kind:       "IPAddress",
	APIVersion: "networking.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"parent_ref": {JSONKey: "parentRef", Typ: FieldDict, SpecKey: true, Required: true},
	}),
}

var runtimeClassSchema = &ResourceSchema{
	Kind:       "RuntimeClass",
	APIVersion: "node.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"handler":    {JSONKey: "handler", Typ: FieldString, Required: true},
		"overhead":   {JSONKey: "overhead", Typ: FieldDict},
		"scheduling": {JSONKey: "scheduling", Typ: FieldDict},
	}),
}

// --- coordination.k8s.io & certificates.k8s.io schemas ---

var leaseSchema = &ResourceSchema{
	Kind:       "Lease",
	APIVersion: "coordination.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"holder_identity":        {JSONKey: "holderIdentity", Typ: FieldString, SpecKey: true},
		"lease_duration_seconds": {JSONKey: "leaseDurationSeconds", Typ: FieldInt, SpecKey: true},
		"acquire_time":           {JSONKey: "acquireTime", Typ: FieldString, SpecKey: true},
		"renew_time":             {JSONKey: "renewTime", Typ: FieldString, SpecKey: true},
		"lease_transitions":      {JSONKey: "leaseTransitions", Typ: FieldInt, SpecKey: true},
		"strategy":               {JSONKey: "strategy", Typ: FieldString, SpecKey: true},
		"preferred_holder":       {JSONKey: "preferredHolder", Typ: FieldString, SpecKey: true},
	}),
}

var leaseCandidateSchema = &ResourceSchema{
	Kind:       "LeaseCandidate",
	APIVersion: "coordination.k8s.io/v1beta1",
	Fields: mergeFields(map[string]*FieldSpec{
		"lease_name":        {JSONKey: "leaseName", Typ: FieldString, SpecKey: true, Required: true},
		"ping_time":         {JSONKey: "pingTime", Typ: FieldString, SpecKey: true},
		"renew_time":        {JSONKey: "renewTime", Typ: FieldString, SpecKey: true},
		"binary_version":    {JSONKey: "binaryVersion", Typ: FieldString, SpecKey: true, Required: true},
		"emulation_version": {JSONKey: "emulationVersion", Typ: FieldString, SpecKey: true},
		"strategy":          {JSONKey: "strategy", Typ: FieldString, SpecKey: true, Required: true},
	}),
}

var csrSchema = &ResourceSchema{
	Kind:       "CertificateSigningRequest",
	APIVersion: "certificates.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"request":            {JSONKey: "request", Typ: FieldString, SpecKey: true, Required: true},
		"signer_name":        {JSONKey: "signerName", Typ: FieldString, SpecKey: true, Required: true},
		"expiration_seconds": {JSONKey: "expirationSeconds", Typ: FieldInt, SpecKey: true},
		"usages":             {JSONKey: "usages", Typ: FieldList, SpecKey: true},
	}),
}

var clusterTrustBundleSchema = &ResourceSchema{
	Kind:       "ClusterTrustBundle",
	APIVersion: "certificates.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"signer_name":  {JSONKey: "signerName", Typ: FieldString, SpecKey: true},
		"trust_bundle": {JSONKey: "trustBundle", Typ: FieldString, SpecKey: true, Required: true},
	}),
}

var podCertificateRequestSchema = &ResourceSchema{
	Kind:       "PodCertificateRequest",
	APIVersion: "certificates.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"signer_name":                 {JSONKey: "signerName", Typ: FieldString, SpecKey: true, Required: true},
		"pod_name":                    {JSONKey: "podName", Typ: FieldString, SpecKey: true, Required: true},
		"pod_uid":                     {JSONKey: "podUID", Typ: FieldString, SpecKey: true, Required: true},
		"service_account_name":        {JSONKey: "serviceAccountName", Typ: FieldString, SpecKey: true, Required: true},
		"service_account_uid":         {JSONKey: "serviceAccountUID", Typ: FieldString, SpecKey: true, Required: true},
		"node_name":                   {JSONKey: "nodeName", Typ: FieldString, SpecKey: true, Required: true},
		"node_uid":                    {JSONKey: "nodeUID", Typ: FieldString, SpecKey: true, Required: true},
		"max_expiration_seconds":      {JSONKey: "maxExpirationSeconds", Typ: FieldInt, SpecKey: true},
		"stub_pkcs10_request":         {JSONKey: "stubPKCS10Request", Typ: FieldString, SpecKey: true, Required: true},
		"unverified_user_annotations": {JSONKey: "unverifiedUserAnnotations", Typ: FieldDict, SpecKey: true},
	}),
}

// --- flowcontrol.apiserver.k8s.io/v1 schemas ---

var flowSchemaSchema = &ResourceSchema{
	Kind:       "FlowSchema",
	APIVersion: "flowcontrol.apiserver.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"priority_level_configuration": {JSONKey: "priorityLevelConfiguration", Typ: FieldDict, SpecKey: true, Required: true},
		"matching_precedence":          {JSONKey: "matchingPrecedence", Typ: FieldInt, SpecKey: true},
		"distinguisher_method":         {JSONKey: "distinguisherMethod", Typ: FieldDict, SpecKey: true},
		"rules":                        {JSONKey: "rules", Typ: FieldList, SpecKey: true},
	}),
}

var priorityLevelConfigurationSchema = &ResourceSchema{
	Kind:       "PriorityLevelConfiguration",
	APIVersion: "flowcontrol.apiserver.k8s.io/v1",
	Fields: mergeFields(map[string]*FieldSpec{
		"type":    {JSONKey: "type", Typ: FieldString, SpecKey: true, Required: true},
		"limited": {JSONKey: "limited", Typ: FieldDict, SpecKey: true},
		"exempt":  {JSONKey: "exempt", Typ: FieldDict, SpecKey: true},
	}),
}

// --- Canonical PodSpec field definitions ---

type podSpecFieldOpts struct {
	specKey           bool
	requireContainers bool
	defaultRestart    string
}

var podSpecFieldDefs = []struct {
	name string
	spec FieldSpec
}{
	{"containers", FieldSpec{JSONKey: "containers", Typ: FieldList}},
	{"init_containers", FieldSpec{JSONKey: "initContainers", Typ: FieldList}},
	{"volumes", FieldSpec{JSONKey: "volumes", Typ: FieldList}},
	{"restart_policy", FieldSpec{JSONKey: "restartPolicy", Typ: FieldString}},
	{"node_selector", FieldSpec{JSONKey: "nodeSelector", Typ: FieldDict}},
	{"tolerations", FieldSpec{JSONKey: "tolerations", Typ: FieldList}},
	{"affinity", FieldSpec{JSONKey: "affinity", Typ: FieldKubeObject}},
	{"service_account", FieldSpec{JSONKey: "serviceAccountName", Typ: FieldString}},
	{"host_network", FieldSpec{JSONKey: "hostNetwork", Typ: FieldBool}},
	{"dns_policy", FieldSpec{JSONKey: "dnsPolicy", Typ: FieldString}},
	{"security_context", FieldSpec{JSONKey: "securityContext", Typ: FieldKubeObject}},
	{"resource_claims", FieldSpec{JSONKey: "resourceClaims", Typ: FieldList}},
	{"host_users", FieldSpec{JSONKey: "hostUsers", Typ: FieldBool}},
	{"priority_class_name", FieldSpec{JSONKey: "priorityClassName", Typ: FieldString}},
	{"runtime_class_name", FieldSpec{JSONKey: "runtimeClassName", Typ: FieldString}},
	{"topology_spread_constraints", FieldSpec{JSONKey: "topologySpreadConstraints", Typ: FieldList}},
	{"image_pull_secrets", FieldSpec{JSONKey: "imagePullSecrets", Typ: FieldList}},
	{"termination_grace_period_seconds", FieldSpec{JSONKey: "terminationGracePeriodSeconds", Typ: FieldInt}},
	{"share_process_namespace", FieldSpec{JSONKey: "shareProcessNamespace", Typ: FieldBool}},
	{"scheduling_gates", FieldSpec{JSONKey: "schedulingGates", Typ: FieldList}},
	{"scheduling_group", FieldSpec{JSONKey: "schedulingGroup", Typ: FieldDict}},
	{"readiness_gates", FieldSpec{JSONKey: "readinessGates", Typ: FieldList}},
	{"os", FieldSpec{JSONKey: "os", Typ: FieldDict}},
}

// clonePodSpecFields allocates fresh FieldSpec entries for the shared PodSpec fields
// so each ResourceSchema owns independent FieldSpec pointers.
func clonePodSpecFields(opts podSpecFieldOpts) map[string]*FieldSpec {
	fields := make(map[string]*FieldSpec, len(podSpecFieldDefs)+2)
	for _, def := range podSpecFieldDefs {
		specCopy := def.spec
		if opts.specKey {
			specCopy.SpecKey = true
		}
		if opts.requireContainers && def.name == "containers" {
			specCopy.Required = true
		}
		if opts.defaultRestart != "" && def.name == "restart_policy" {
			specCopy.DefaultVal = opts.defaultRestart
		}
		fields[def.name] = &specCopy
	}
	return fields
}

func newWorkloadPodFields() map[string]*FieldSpec {
	fields := clonePodSpecFields(podSpecFieldOpts{})
	fields["template_labels"] = &FieldSpec{JSONKey: "templateLabels", Typ: FieldDict}
	fields["template_annotations"] = &FieldSpec{JSONKey: "templateAnnotations", Typ: FieldDict}
	return fields
}

// --- Pod fields for workload flattening ---
// These fields are accepted by workload constructors (Deployment, StatefulSet, etc.)
// and consumed by autoTemplate() to build the pod template automatically.
// They are NOT SpecKey — they never serialize directly to spec.

var podTemplateFields = newWorkloadPodFields()

// mergeWithPodFields adds cloned podTemplateFields to a spec field map for workload schemas.
func mergeWithPodFields(specFields map[string]*FieldSpec) map[string]*FieldSpec {
	result := mergeFields(specFields)
	maps.Copy(result, newWorkloadPodFields())
	return result
}

// --- Sub-object schemas ---

var podSpecSchema = &ResourceSchema{
	Kind:        "PodSpec",
	IsSubObject: true,
	Fields: clonePodSpecFields(podSpecFieldOpts{
		requireContainers: true,
		defaultRestart:    "Always",
	}),
}

func newPodTemplateSchemaFields() map[string]*FieldSpec {
	fields := clonePodSpecFields(podSpecFieldOpts{
		requireContainers: true,
	})
	fields["labels"] = &FieldSpec{JSONKey: "labels", Typ: FieldDict, MetaKey: true}
	fields["annotations"] = &FieldSpec{JSONKey: "annotations", Typ: FieldDict, MetaKey: true}
	return fields
}

var podTemplateSchema = &ResourceSchema{
	Kind:        "PodTemplate",
	IsSubObject: true,
	IsTemplate:  true,
	Fields:      newPodTemplateSchemaFields(),
}

var containerSchema = &ResourceSchema{
	Kind:        "Container",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"name":                       {JSONKey: "name", Typ: FieldString, Required: true},
		"image":                      {JSONKey: "image", Typ: FieldString, Required: true},
		"command":                    {JSONKey: "command", Typ: FieldList},
		"args":                       {JSONKey: "args", Typ: FieldList},
		"ports":                      {JSONKey: "ports", Typ: FieldList},
		"env":                        {JSONKey: "env", Typ: FieldList},
		"env_from":                   {JSONKey: "envFrom", Typ: FieldList},
		"volume_mounts":              {JSONKey: "volumeMounts", Typ: FieldList},
		"resources":                  {JSONKey: "resources", Typ: FieldKubeObject},
		"liveness_probe":             {JSONKey: "livenessProbe", Typ: FieldKubeObject},
		"readiness_probe":            {JSONKey: "readinessProbe", Typ: FieldKubeObject},
		"startup_probe":              {JSONKey: "startupProbe", Typ: FieldKubeObject},
		"working_dir":                {JSONKey: "workingDir", Typ: FieldString},
		"image_pull_policy":          {JSONKey: "imagePullPolicy", Typ: FieldString},
		"security_context":           {JSONKey: "securityContext", Typ: FieldKubeObject},
		"claims":                     {JSONKey: "claims", Typ: FieldList},
		"resize_policy":              {JSONKey: "resizePolicy", Typ: FieldList},
		"restart_policy":             {JSONKey: "restartPolicy", Typ: FieldString},
		"lifecycle":                  {JSONKey: "lifecycle", Typ: FieldDict},
		"termination_message_policy": {JSONKey: "terminationMessagePolicy", Typ: FieldString},
	},
}

var containerPortSchema = &ResourceSchema{
	Kind:        "ContainerPort",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"container_port": {JSONKey: "containerPort", Typ: FieldInt, Required: true},
		"name":           {JSONKey: "name", Typ: FieldString},
		"protocol":       {JSONKey: "protocol", Typ: FieldString, DefaultVal: "TCP"},
		"host_port":      {JSONKey: "hostPort", Typ: FieldInt},
	},
}

var volumeSchema = &ResourceSchema{
	Kind:        "Volume",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"name":         {JSONKey: "name", Typ: FieldString, Required: true},
		"empty_dir":    {JSONKey: "emptyDir", Typ: FieldAny},
		"config_map":   {JSONKey: "configMap", Typ: FieldAny},
		"secret":       {JSONKey: "secret", Typ: FieldAny},
		"pvc":          {JSONKey: "persistentVolumeClaim", Typ: FieldAny},
		"claim_name":   {JSONKey: "claimName", Typ: FieldString},
		"host_path":    {JSONKey: "hostPath", Typ: FieldDict},
		"csi":          {JSONKey: "csi", Typ: FieldDict},
		"nfs":          {JSONKey: "nfs", Typ: FieldDict},
		"projected":    {JSONKey: "projected", Typ: FieldDict},
		"downward_api": {JSONKey: "downwardAPI", Typ: FieldDict},
		"ephemeral":    {JSONKey: "ephemeral", Typ: FieldAny},
	},
}

var volumeMountSchema = &ResourceSchema{
	Kind:        "VolumeMount",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"name":                {JSONKey: "name", Typ: FieldString, Required: true},
		"mount_path":          {JSONKey: "mountPath", Typ: FieldString, Required: true},
		"sub_path":            {JSONKey: "subPath", Typ: FieldString},
		"sub_path_expr":       {JSONKey: "subPathExpr", Typ: FieldString},
		"read_only":           {JSONKey: "readOnly", Typ: FieldBool},
		"mount_propagation":   {JSONKey: "mountPropagation", Typ: FieldString},
		"recursive_read_only": {JSONKey: "recursiveReadOnly", Typ: FieldString},
	},
}

var envVarSchema = &ResourceSchema{
	Kind:        "EnvVar",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"name":       {JSONKey: "name", Typ: FieldString, Required: true},
		"value":      {JSONKey: "value", Typ: FieldString},
		"value_from": {JSONKey: "valueFrom", Typ: FieldDict},
	},
}

var envFromSchema = &ResourceSchema{
	Kind:        "EnvFrom",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"config_map_ref": {JSONKey: "configMapRef", Typ: FieldDict},
		"secret_ref":     {JSONKey: "secretRef", Typ: FieldDict},
		"prefix":         {JSONKey: "prefix", Typ: FieldString},
	},
}

var resourceRequirementsSchema = &ResourceSchema{
	Kind:        "ResourceRequirements",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"requests": {JSONKey: "requests", Typ: FieldDict},
		"limits":   {JSONKey: "limits", Typ: FieldDict},
		"claims":   {JSONKey: "claims", Typ: FieldList},
	},
}

var probeSchema = &ResourceSchema{
	Kind:        "Probe",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"http_get":                         {JSONKey: "httpGet", Typ: FieldDict},
		"tcp_socket":                       {JSONKey: "tcpSocket", Typ: FieldDict},
		"exec":                             {JSONKey: "exec", Typ: FieldDict},
		"grpc":                             {JSONKey: "grpc", Typ: FieldDict},
		"initial_delay_seconds":            {JSONKey: "initialDelaySeconds", Typ: FieldInt},
		"period_seconds":                   {JSONKey: "periodSeconds", Typ: FieldInt, DefaultVal: 10},
		"timeout_seconds":                  {JSONKey: "timeoutSeconds", Typ: FieldInt, DefaultVal: 1},
		"success_threshold":                {JSONKey: "successThreshold", Typ: FieldInt, DefaultVal: 1},
		"failure_threshold":                {JSONKey: "failureThreshold", Typ: FieldInt, DefaultVal: 3},
		"termination_grace_period_seconds": {JSONKey: "terminationGracePeriodSeconds", Typ: FieldInt},
	},
}

var servicePortSchema = &ResourceSchema{
	Kind:        "ServicePort",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"port":        {JSONKey: "port", Typ: FieldInt, Required: true},
		"target_port": {JSONKey: "targetPort", Typ: FieldInt},
		"name":        {JSONKey: "name", Typ: FieldString},
		"protocol":    {JSONKey: "protocol", Typ: FieldString, DefaultVal: "TCP"},
		"node_port":   {JSONKey: "nodePort", Typ: FieldInt},
	},
}

var ingressRuleSchema = &ResourceSchema{
	Kind:        "IngressRule",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"host":  {JSONKey: "host", Typ: FieldString},
		"paths": {JSONKey: "http", Typ: FieldDict},
	},
}

var ingressPathSchema = &ResourceSchema{
	Kind:        "IngressPath",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"path":      {JSONKey: "path", Typ: FieldString, Required: true},
		"path_type": {JSONKey: "pathType", Typ: FieldString, DefaultVal: "Prefix"},
		"backend":   {JSONKey: "backend", Typ: FieldDict, Required: true},
	},
}

var tolerationSchema = &ResourceSchema{
	Kind:        "Toleration",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"key":                {JSONKey: "key", Typ: FieldString},
		"operator":           {JSONKey: "operator", Typ: FieldString, DefaultVal: "Equal"},
		"value":              {JSONKey: "value", Typ: FieldString},
		"effect":             {JSONKey: "effect", Typ: FieldString},
		"toleration_seconds": {JSONKey: "tolerationSeconds", Typ: FieldInt},
	},
}

var affinitySchema = &ResourceSchema{
	Kind:        "Affinity",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"node_affinity":     {JSONKey: "nodeAffinity", Typ: FieldDict},
		"pod_affinity":      {JSONKey: "podAffinity", Typ: FieldDict},
		"pod_anti_affinity": {JSONKey: "podAntiAffinity", Typ: FieldDict},
	},
}

var policyRuleSchema = &ResourceSchema{
	Kind:        "PolicyRule",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"api_groups": {JSONKey: "apiGroups", Typ: FieldList, Required: true},
		"resources":  {JSONKey: "resources", Typ: FieldList, Required: true},
		"verbs":      {JSONKey: "verbs", Typ: FieldList, Required: true},
	},
}

var subjectSchema = &ResourceSchema{
	Kind:        "Subject",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"kind":      {JSONKey: "kind", Typ: FieldString, Required: true},
		"name":      {JSONKey: "name", Typ: FieldString, Required: true},
		"namespace": {JSONKey: "namespace", Typ: FieldString},
		"api_group": {JSONKey: "apiGroup", Typ: FieldString},
	},
}

var roleRefSchema = &ResourceSchema{
	Kind:        "RoleRef",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"name":      {JSONKey: "name", Typ: FieldString, Required: true},
		"kind":      {JSONKey: "kind", Typ: FieldString, DefaultVal: "Role"},
		"api_group": {JSONKey: "apiGroup", Typ: FieldString, DefaultVal: "rbac.authorization.k8s.io"},
	},
}

var securityContextSchema = &ResourceSchema{
	Kind:        "SecurityContext",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"run_as_user":                {JSONKey: "runAsUser", Typ: FieldInt},
		"run_as_group":               {JSONKey: "runAsGroup", Typ: FieldInt},
		"run_as_non_root":            {JSONKey: "runAsNonRoot", Typ: FieldBool},
		"read_only_root":             {JSONKey: "readOnlyRootFilesystem", Typ: FieldBool},
		"read_only_root_filesystem":  {JSONKey: "readOnlyRootFilesystem", Typ: FieldBool},
		"privileged":                 {JSONKey: "privileged", Typ: FieldBool},
		"allow_privilege_escalation": {JSONKey: "allowPrivilegeEscalation", Typ: FieldBool},
		"capabilities":               {JSONKey: "capabilities", Typ: FieldDict},
		"se_linux_options":           {JSONKey: "seLinuxOptions", Typ: FieldDict},
		"apparmor_profile":           {JSONKey: "appArmorProfile", Typ: FieldDict},
		"seccomp_profile":            {JSONKey: "seccompProfile", Typ: FieldDict},
		"windows_options":            {JSONKey: "windowsOptions", Typ: FieldDict},
		"fs_group":                   {JSONKey: "fsGroup", Typ: FieldInt},
		"fs_group_change_policy":     {JSONKey: "fsGroupChangePolicy", Typ: FieldString},
	},
}

var limitRangeItemSchema = &ResourceSchema{
	Kind:        "LimitRangeItem",
	IsSubObject: true,
	Fields: map[string]*FieldSpec{
		"type":                    {JSONKey: "type", Typ: FieldString, Required: true},
		"max":                     {JSONKey: "max", Typ: FieldDict},
		"min":                     {JSONKey: "min", Typ: FieldDict},
		"default":                 {JSONKey: "default", Typ: FieldDict},
		"default_request":         {JSONKey: "defaultRequest", Typ: FieldDict},
		"max_limit_request_ratio": {JSONKey: "maxLimitRequestRatio", Typ: FieldDict},
	},
}

// --- Schema registry ---

var allSchemas = map[string]*ResourceSchema{
	"pod":                                 podSchema,
	"deployment":                          deploymentSchema,
	"stateful_set":                        statefulSetSchema,
	"daemon_set":                          daemonSetSchema,
	"job":                                 jobSchema,
	"cron_job":                            cronJobSchema,
	"service":                             serviceSchema,
	"ingress":                             ingressSchema,
	"config_map":                          configMapSchema,
	"secret":                              secretSchema,
	"namespace":                           namespaceSchema,
	"persistent_volume_claim":             pvcSchema,
	"service_account":                     serviceAccountSchema,
	"horizontal_pod_autoscaler":           hpaSchema,
	"role":                                roleSchema,
	"cluster_role":                        clusterRoleSchema,
	"role_binding":                        roleBindingSchema,
	"cluster_role_binding":                clusterRoleBindingSchema,
	"network_policy":                      networkPolicySchema,
	"pod_spec":                            podSpecSchema,
	"pod_template":                        podTemplateSchema,
	"container":                           containerSchema,
	"container_port":                      containerPortSchema,
	"volume":                              volumeSchema,
	"volume_mount":                        volumeMountSchema,
	"env_var":                             envVarSchema,
	"env_from":                            envFromSchema,
	"resource_requirements":               resourceRequirementsSchema,
	"probe":                               probeSchema,
	"service_port":                        servicePortSchema,
	"ingress_rule":                        ingressRuleSchema,
	"ingress_path":                        ingressPathSchema,
	"toleration":                          tolerationSchema,
	"affinity":                            affinitySchema,
	"policy_rule":                         policyRuleSchema,
	"subject":                             subjectSchema,
	"role_ref":                            roleRefSchema,
	"security_context":                    securityContextSchema,
	"device_class":                        deviceClassSchema,
	"resource_claim":                      resourceClaimSchema,
	"resource_claim_template":             resourceClaimTemplateSchema,
	"resource_slice":                      resourceSliceSchema,
	"persistent_volume":                   persistentVolumeSchema,
	"storage_class":                       storageClassSchema,
	"resource_quota":                      resourceQuotaSchema,
	"quota":                               resourceQuotaSchema,
	"limit_range":                         limitRangeSchema,
	"limit_range_item":                    limitRangeItemSchema,
	"gateway_class":                       gatewayClassSchema,
	"gateway":                             gatewaySchema,
	"http_route":                          httpRouteSchema,
	"grpc_route":                          grpcRouteSchema,
	"reference_grant":                     referenceGrantSchema,
	"validating_admission_policy":         validatingAdmissionPolicySchema,
	"validating_admission_policy_binding": validatingAdmissionPolicyBindingSchema,
	"mutating_admission_policy":           mutatingAdmissionPolicySchema,
	"mutating_admission_policy_binding":   mutatingAdmissionPolicyBindingSchema,
	"vap":                                 validatingAdmissionPolicySchema,
	"map":                                 mutatingAdmissionPolicySchema,
	"pod_disruption_budget":               podDisruptionBudgetSchema,
	"pdb":                                 podDisruptionBudgetSchema,
	"priority_class":                      priorityClassSchema,
	"pc":                                  priorityClassSchema,
	"validating_webhook_config":           validatingWebhookConfigSchema,
	"mutating_webhook_config":             mutatingWebhookConfigSchema,
	"workload":                            workloadSchema,
	"pod_group":                           podGroupSchema,
	"composite_pod_group":                 compositePodGroupSchema,
	"volume_attributes_class":             volumeAttributesClassSchema,
	"vac":                                 volumeAttributesClassSchema,
	"csi_driver":                          csiDriverSchema,
	"csi_storage_capacity":                csiStorageCapacitySchema,
	"endpoint_slice":                      endpointSliceSchema,
	"ingress_class":                       ingressClassSchema,
	"service_cidr":                        serviceCIDRSchema,
	"ip_address":                          ipAddressSchema,
	"runtime_class":                       runtimeClassSchema,
	"lease":                               leaseSchema,
	"lease_candidate":                     leaseCandidateSchema,
	"certificate_signing_request":         csrSchema,
	"csr":                                 csrSchema,
	"cluster_trust_bundle":                clusterTrustBundleSchema,
	"pod_certificate_request":             podCertificateRequestSchema,
	"device_taint_rule":                   deviceTaintRuleSchema,
	"flow_schema":                         flowSchemaSchema,
	"priority_level_configuration":        priorityLevelConfigurationSchema,
}

// makeObjConstructor creates a Starlark builtin for a k8s.obj constructor.
func makeObjConstructor(name string, schema *ResourceSchema) *starlark.Builtin {
	return starlark.NewBuiltin("k8s.obj."+name, func(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		return newKubeResourceWithThread(thread, schema, args, kwargs)
	})
}

// ObjConstructors returns all k8s.obj constructors as a StringDict.
func ObjConstructors() starlark.StringDict {
	result := make(starlark.StringDict, len(allSchemas)+1)
	for name, schema := range allSchemas {
		result[name] = makeObjConstructor(name, schema)
	}
	result["crd"] = starlark.NewBuiltin("k8s.obj.crd", crdConstructor)
	return result
}
