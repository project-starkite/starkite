package k8s

import (
	"encoding/base64"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/project-starkite/starkite/libkite"
	yamllib "github.com/project-starkite/starkite/libkite/modules/yaml"
	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
)

// FieldType indicates the expected type for an object field.
type FieldType int

const (
	FieldString FieldType = iota
	FieldInt
	FieldBool
	FieldDict
	FieldList
	FieldKubeObject
	FieldAny
)

// FieldSpec describes a single field in a resource schema.
type FieldSpec struct {
	JSONKey    string    // camelCase output key (e.g., "replicas")
	Typ        FieldType // expected type
	Required   bool      // is this field required?
	DefaultVal any       // default value if not provided
	SpecKey    bool      // if true, field goes under "spec" in the output
	MetaKey    bool      // if true, field goes under "metadata" in template output (IsTemplate schemas)
}

// ResourceSchema defines the shape of a k8s.obj constructor.
type ResourceSchema struct {
	Kind        string                // e.g., "Deployment"
	APIVersion  string                // e.g., "apps/v1"
	IsSubObject bool                  // true for sub-objects like container, volume
	IsTemplate  bool                  // true for pod_template (renders as {metadata: {...}, spec: {...}})
	Fields      map[string]*FieldSpec // snake_case field name → spec
}

// KubeResource is a Starlark value representing a Kubernetes object built via k8s.obj.*.
type KubeResource struct {
	schema *ResourceSchema
	data   map[string]any
}

// Ensure KubeResource implements KubeObject and DictConvertible.
var _ KubeObject = (*KubeResource)(nil)
var _ startype.DictConvertible = (*KubeResource)(nil)

func (r *KubeResource) String() string {
	var parts []string
	if name, ok := r.data["name"].(string); ok {
		parts = append(parts, fmt.Sprintf("name=%q", name))
	}
	// Show a few key fields
	keys := make([]string, 0, len(r.data))
	for k := range r.data {
		if k != "name" {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		if len(parts) >= 4 {
			break
		}
		v := r.data[k]
		switch val := v.(type) {
		case string:
			parts = append(parts, fmt.Sprintf("%s=%q", k, val))
		case int, int64, float64, bool:
			parts = append(parts, fmt.Sprintf("%s=%v", k, val))
		}
	}
	return fmt.Sprintf("<%s %s>", strings.ToLower(r.schema.Kind), strings.Join(parts, " "))
}

func (r *KubeResource) Type() string          { return "k8s.obj." + strings.ToLower(r.schema.Kind) }
func (r *KubeResource) Freeze()               {}
func (r *KubeResource) Truth() starlark.Bool  { return starlark.True }
func (r *KubeResource) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: %s", r.Type()) }

func (r *KubeResource) Kind() string { return r.schema.Kind }

// Attr returns a field value or the to_dict method.
func (r *KubeResource) Attr(name string) (starlark.Value, error) {
	if name == "to_dict" {
		return starlark.NewBuiltin(r.Type()+".to_dict", func(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			return r.ToDict(), nil
		}), nil
	}

	if spec, ok := r.schema.Fields[name]; ok {
		val, exists := r.data[name]
		if !exists {
			return starlark.None, nil
		}
		return goToStarlark(val, spec.Typ)
	}

	return nil, nil
}

// AttrNames returns all field names plus to_dict.
func (r *KubeResource) AttrNames() []string {
	names := make([]string, 0, len(r.schema.Fields)+1)
	for name := range r.schema.Fields {
		names = append(names, name)
	}
	names = append(names, "to_dict")
	slices.Sort(names)
	return names
}

// ToDict builds the full Kubernetes resource dict.
func (r *KubeResource) ToDict() *starlark.Dict {
	if r.schema.IsSubObject {
		return r.buildSubObjectDict()
	}
	return r.buildResourceDict()
}

func (r *KubeResource) buildResourceDict() *starlark.Dict {
	result := starlark.NewDict(4)

	result.SetKey(starlark.String("apiVersion"), starlark.String(r.schema.APIVersion))
	result.SetKey(starlark.String("kind"), starlark.String(r.schema.Kind))

	// Build metadata
	metadata := starlark.NewDict(4)
	if name, ok := r.data["name"]; ok {
		sv, _ := startype.Go(name).ToStarlarkValue()
		metadata.SetKey(starlark.String("name"), sv)
	}
	if ns, ok := r.data["namespace"]; ok {
		sv, _ := startype.Go(ns).ToStarlarkValue()
		metadata.SetKey(starlark.String("namespace"), sv)
	}
	if labels, ok := r.data["labels"]; ok {
		sv, _ := goToStarlark(labels, FieldDict)
		metadata.SetKey(starlark.String("labels"), sv)
	}
	if annotations, ok := r.data["annotations"]; ok {
		sv, _ := goToStarlark(annotations, FieldDict)
		metadata.SetKey(starlark.String("annotations"), sv)
	}
	result.SetKey(starlark.String("metadata"), metadata)

	// Build spec (non-metadata fields)
	spec := starlark.NewDict(len(r.schema.Fields))
	for fieldName, fieldSpec := range r.schema.Fields {
		if !fieldSpec.SpecKey {
			continue
		}
		val, ok := r.data[fieldName]
		if !ok {
			continue
		}
		if fieldName == "security_context" {
			if _, isKR := val.(*KubeResource); !isKR {
				val = normalizeSecurityContext(val)
			}
		}
		if fieldName == "gateway_class" || fieldName == "gateway_class_name" || fieldName == "policy_name" {
			if kr, ok := val.(*KubeResource); ok {
				if n, ok := kr.data["name"].(string); ok {
					val = n
				}
			} else if m, ok := val.(map[string]any); ok {
				if n, ok := m["name"].(string); ok {
					val = n
				} else if meta, ok := m["metadata"].(map[string]any); ok {
					if n, ok := meta["name"].(string); ok {
						val = n
					}
				}
			}
		}
		if fieldName == "parent_refs" {
			val = normalizeParentRefs(val)
		}
		switch r.schema.Kind {
		case "Gateway", "GatewayClass", "HTTPRoute", "GRPCRoute", "ReferenceGrant",
			"ValidatingAdmissionPolicy", "ValidatingAdmissionPolicyBinding",
			"MutatingAdmissionPolicy", "MutatingAdmissionPolicyBinding":
			if fieldName != "parent_refs" && fieldName != "gateway_class" && fieldName != "gateway_class_name" && fieldName != "policy_name" {
				val = normalizeSnakeKeys(val)
			}
		case "Workload", "PodGroup", "CompositePodGroup",
			"DeviceTaintRule", "FlowSchema", "PriorityLevelConfiguration",
			"IngressClass", "IPAddress", "CSIDriver":
			val = normalizeSnakeKeys(val)
		case "ResourceSlice":
			if fieldName == "shared_counters" || fieldName == "node_selector" {
				val = normalizeSnakeKeys(val)
			}
		default:
			if shouldNormalizeNestedField(fieldName) {
				val = normalizeSnakeKeys(val)
			}
		}
		sv, err := goToStarlark(val, fieldSpec.Typ)
		if err != nil {
			continue
		}
		spec.SetKey(starlark.String(fieldSpec.JSONKey), sv)
	}
	// PVC convenience: expand "storage" shorthand into spec.resources.requests.storage
	if r.schema.Kind == "PersistentVolumeClaim" {
		if storageVal, ok := r.data["storage"]; ok {
			if _, hasResources := r.data["resources"]; !hasResources {
				requestsDict := starlark.NewDict(1)
				sv, _ := goToStarlark(storageVal, FieldString)
				requestsDict.SetKey(starlark.String("storage"), sv)
				resourcesDict := starlark.NewDict(1)
				resourcesDict.SetKey(starlark.String("requests"), requestsDict)
				spec.SetKey(starlark.String("resources"), resourcesDict)
			}
		}
	}

	// PodDisruptionBudget convenience: expand flat selector into spec.selector.matchLabels if needed
	if r.schema.Kind == "PodDisruptionBudget" {
		if selVal, ok := r.data["selector"]; ok {
			if m, ok := selVal.(map[string]any); ok {
				if _, hasML := m["matchLabels"]; !hasML {
					if _, hasME := m["matchExpressions"]; !hasME {
						matchLabelsDict := starlark.NewDict(len(m))
						for k, v := range m {
							sv, _ := startype.Go(v).ToStarlarkValue()
							_ = matchLabelsDict.SetKey(starlark.String(k), sv)
						}
						selDict := starlark.NewDict(1)
						_ = selDict.SetKey(starlark.String("matchLabels"), matchLabelsDict)
						spec.SetKey(starlark.String("selector"), selDict)
					}
				}
			}
		}
	}

	// PersistentVolume convenience: expand "storage" shorthand into spec.capacity.storage
	if r.schema.Kind == "PersistentVolume" {
		if storageVal, ok := r.data["storage"]; ok {
			if _, hasCapacity := r.data["capacity"]; !hasCapacity {
				capDict := starlark.NewDict(1)
				sv, _ := goToStarlark(storageVal, FieldString)
				capDict.SetKey(starlark.String("storage"), sv)
				spec.SetKey(starlark.String("capacity"), capDict)
			}
		}
	}

	// ResourceClaim convenience: synthesize spec.devices.requests from shortcuts
	if r.schema.Kind == "ResourceClaim" {
		if _, hasDevices := r.data["devices"]; !hasDevices {
			if devClass, ok := r.data["device_class"]; ok {
				req := starlark.NewDict(4)
				reqName := "req-1"
				if rn, ok := r.data["request_name"].(string); ok && rn != "" {
					reqName = rn
				}
				req.SetKey(starlark.String("name"), starlark.String(reqName))
				devClassVal, _ := goToStarlark(devClass, FieldString)
				req.SetKey(starlark.String("deviceClassName"), devClassVal)

				if countVal, ok := r.data["count"]; ok {
					sv, _ := goToStarlark(countVal, FieldInt)
					req.SetKey(starlark.String("count"), sv)
				}
				if allocMode, ok := r.data["allocation_mode"]; ok {
					sv, _ := goToStarlark(allocMode, FieldString)
					req.SetKey(starlark.String("allocationMode"), sv)
				}
				if selectors, ok := r.data["selectors"]; ok {
					sv, _ := goToStarlark(selectors, FieldList)
					req.SetKey(starlark.String("selectors"), sv)
				}
				if tolerations, ok := r.data["device_tolerations"]; ok {
					sv, _ := goToStarlark(tolerations, FieldList)
					req.SetKey(starlark.String("tolerations"), sv)
				}
				requestsList := starlark.NewList([]starlark.Value{req})
				devicesDict := starlark.NewDict(1)
				devicesDict.SetKey(starlark.String("requests"), requestsList)
				spec.SetKey(starlark.String("devices"), devicesDict)
			}
		}
	}

	// ResourceClaimTemplate convenience: unwrap spec.spec
	if r.schema.Kind == "ResourceClaimTemplate" {
		var claimSpec starlark.Value
		if rawSpec, ok := r.data["spec"]; ok {
			switch s := rawSpec.(type) {
			case *KubeResource:
				claimDict := s.ToDict()
				if innerSpec, found, _ := claimDict.Get(starlark.String("spec")); found {
					claimSpec = innerSpec
				} else {
					claimSpec = claimDict
				}
			case *starlark.Dict:
				if innerSpec, found, _ := s.Get(starlark.String("spec")); found {
					claimSpec = innerSpec
				} else {
					claimSpec = s
				}
			case map[string]any:
				if innerSpec, found := s["spec"]; found {
					claimSpec, _ = goToStarlarkDeep(innerSpec)
				} else {
					claimSpec, _ = goToStarlarkDeep(s)
				}
			}
		}
		if claimSpec != nil {
			spec.SetKey(starlark.String("spec"), claimSpec)
		}
		if claimMeta, ok := r.data["claim_metadata"]; ok {
			sv, _ := goToStarlark(claimMeta, FieldDict)
			spec.SetKey(starlark.String("metadata"), sv)
		}
	}

	if spec.Len() > 0 {
		result.SetKey(starlark.String("spec"), spec)
	}

	// Handle data field for ConfigMap/Secret
	if dataVal, ok := r.data["data"]; ok {
		sv, _ := goToStarlark(dataVal, FieldDict)
		result.SetKey(starlark.String("data"), sv)
	}

	// Handle remaining top-level fields (e.g. Secret.stringData, Role.rules)
	for fieldName, fieldSpec := range r.schema.Fields {
		if fieldSpec.SpecKey {
			continue // already in spec
		}
		if _, isMeta := metadataFields[fieldName]; isMeta {
			continue // already in metadata
		}
		switch fieldName {
		case "data", "storage", "device_class", "count", "allocation_mode", "request_name", "device_tolerations", "claim_metadata":
			continue // handled specially
		case "selectors":
			if r.schema.Kind == "ResourceClaim" {
				continue // shortcut for spec.devices.requests[0].selectors
			}
		}
		val, ok := r.data[fieldName]
		if !ok {
			continue
		}
		if (r.schema.Kind == "EndpointSlice" && (fieldName == "endpoints" || fieldName == "ports")) ||
			(r.schema.Kind == "RuntimeClass" && (fieldName == "overhead" || fieldName == "scheduling")) ||
			(r.schema.Kind == "CSIStorageCapacity" && fieldName == "node_topology") {
			val = normalizeSnakeKeys(val)
		}
		sv, err := goToStarlark(val, fieldSpec.Typ)
		if err != nil {
			continue
		}
		result.SetKey(starlark.String(fieldSpec.JSONKey), sv)
	}

	return result
}

func (r *KubeResource) buildSubObjectDict() *starlark.Dict {
	if r.schema.IsTemplate {
		return r.buildTemplateDict()
	}
	result := starlark.NewDict(len(r.schema.Fields))
	for fieldName, fieldSpec := range r.schema.Fields {
		val, ok := r.data[fieldName]
		if !ok {
			continue
		}
		// Special handling: container claims go under resources.claims
		if r.schema.Kind == "Container" && fieldName == "claims" {
			continue
		}
		// Special handling: normalize container resize_policy
		if r.schema.Kind == "Container" && fieldName == "resize_policy" {
			sv, err := goToStarlark(normalizeResizePolicy(val), fieldSpec.Typ)
			if err == nil {
				result.SetKey(starlark.String(fieldSpec.JSONKey), sv)
			}
			continue
		}
		if shouldNormalizeNestedField(fieldName) {
			val = normalizeSnakeKeys(val)
		}
		// Special handling: normalize security_context dicts
		if fieldName == "security_context" {
			if _, isKR := val.(*KubeResource); !isKR {
				val = normalizeSecurityContext(val)
			}
		}
		// Special handling: volume shortcuts handled below
		if r.schema.Kind == "Volume" {
			switch fieldName {
			case "pvc", "claim_name", "config_map", "secret", "empty_dir", "ephemeral":
				continue
			}
		}
		sv, err := goToStarlark(val, fieldSpec.Typ)
		if err != nil {
			continue
		}
		result.SetKey(starlark.String(fieldSpec.JSONKey), sv)
	}

	// Container convenience: nest claims under resources.claims
	if r.schema.Kind == "Container" {
		if claimsVal, ok := r.data["claims"]; ok {
			claimsSV, err := goToStarlark(claimsVal, FieldList)
			if err == nil {
				resVal, found, _ := result.Get(starlark.String("resources"))
				var resDict *starlark.Dict
				if found {
					if d, ok, _ := libkite.ValueToDict(resVal); ok {
						resDict = d
					}
				}
				if resDict == nil {
					resDict = starlark.NewDict(1)
					result.SetKey(starlark.String("resources"), resDict)
				}
				resDict.SetKey(starlark.String("claims"), claimsSV)
			}
		}
	}

	// Volume convenience: expand shortcuts for pvc, claim_name, config_map, secret, empty_dir, ephemeral
	if r.schema.Kind == "Volume" {
		// Handle PVC / claim_name
		var pvcVal any
		if cn, ok := r.data["claim_name"]; ok && cn != nil {
			if s, ok := cn.(string); ok && s != "" {
				pvcVal = map[string]any{"claimName": s}
			}
		}
		if pvcRaw, ok := r.data["pvc"]; ok && pvcRaw != nil {
			switch p := pvcRaw.(type) {
			case string:
				if p != "" {
					pvcVal = map[string]any{"claimName": p}
				}
			case *KubeResource:
				if name, ok := p.data["name"].(string); ok {
					pvcVal = map[string]any{"claimName": name}
				}
			case map[string]any:
				if cn, ok := p["claim_name"]; ok {
					p["claimName"] = cn
					delete(p, "claim_name")
				}
				pvcVal = p
			case *starlark.Dict:
				m, _ := startype.Dict(p).ToMap()
				if cn, ok := m["claim_name"]; ok {
					m["claimName"] = cn
					delete(m, "claim_name")
				}
				pvcVal = m
			}
		}
		if pvcVal != nil {
			sv, _ := goToStarlark(pvcVal, FieldDict)
			result.SetKey(starlark.String("persistentVolumeClaim"), sv)
		}

		// Handle config_map
		if cmRaw, ok := r.data["config_map"]; ok && cmRaw != nil {
			var cmVal any
			switch c := cmRaw.(type) {
			case string:
				if c != "" {
					cmVal = map[string]any{"name": c}
				}
			case *KubeResource:
				if name, ok := c.data["name"].(string); ok {
					cmVal = map[string]any{"name": name}
				}
			case map[string]any:
				cmVal = c
			case *starlark.Dict:
				m, _ := startype.Dict(c).ToMap()
				cmVal = m
			}
			if cmVal != nil {
				sv, _ := goToStarlark(cmVal, FieldDict)
				result.SetKey(starlark.String("configMap"), sv)
			}
		}

		// Handle secret
		if secRaw, ok := r.data["secret"]; ok && secRaw != nil {
			var secVal any
			switch s := secRaw.(type) {
			case string:
				if s != "" {
					secVal = map[string]any{"secretName": s}
				}
			case *KubeResource:
				if name, ok := s.data["name"].(string); ok {
					secVal = map[string]any{"secretName": name}
				}
			case map[string]any:
				if sn, ok := s["name"]; ok && s["secretName"] == nil {
					s["secretName"] = sn
				}
				secVal = s
			case *starlark.Dict:
				m, _ := startype.Dict(s).ToMap()
				if sn, ok := m["name"]; ok && m["secretName"] == nil {
					m["secretName"] = sn
				}
				secVal = m
			}
			if secVal != nil {
				sv, _ := goToStarlark(secVal, FieldDict)
				result.SetKey(starlark.String("secret"), sv)
			}
		}

		// Handle empty_dir
		if edRaw, ok := r.data["empty_dir"]; ok && edRaw != nil {
			var edVal any
			switch e := edRaw.(type) {
			case bool:
				if e {
					edVal = map[string]any{}
				}
			case map[string]any:
				edVal = e
			case *starlark.Dict:
				m, _ := startype.Dict(e).ToMap()
				edVal = m
			}
			if edVal != nil {
				sv, _ := goToStarlark(edVal, FieldDict)
				result.SetKey(starlark.String("emptyDir"), sv)
			}
		}

		// Handle ephemeral (Generic Ephemeral Volume)
		if ephRaw, ok := r.data["ephemeral"]; ok && ephRaw != nil {
			var ephVal any
			switch ep := ephRaw.(type) {
			case *KubeResource:
				pvcDict := ep.ToDict()
				if innerSpec, found, _ := pvcDict.Get(starlark.String("spec")); found {
					ephVal = map[string]any{"volumeClaimTemplate": map[string]any{"spec": innerSpec}}
				} else {
					ephVal = map[string]any{"volumeClaimTemplate": map[string]any{"spec": ep.data}}
				}
			case map[string]any:
				if _, hasVct := ep["volumeClaimTemplate"]; hasVct {
					ephVal = ep
				} else if spec, hasSpec := ep["spec"]; hasSpec {
					ephVal = map[string]any{"volumeClaimTemplate": map[string]any{"spec": spec}}
				} else {
					ephVal = map[string]any{"volumeClaimTemplate": map[string]any{"spec": ep}}
				}
			case *starlark.Dict:
				m, _ := startype.Dict(ep).ToMap()
				if _, hasVct := m["volumeClaimTemplate"]; hasVct {
					ephVal = m
				} else if spec, hasSpec := m["spec"]; hasSpec {
					ephVal = map[string]any{"volumeClaimTemplate": map[string]any{"spec": spec}}
				} else {
					ephVal = map[string]any{"volumeClaimTemplate": map[string]any{"spec": m}}
				}
			}
			if ephVal != nil {
				sv, _ := goToStarlark(ephVal, FieldDict)
				result.SetKey(starlark.String("ephemeral"), sv)
			}
		}
	}

	return result
}

// buildTemplateDict renders an IsTemplate sub-object as {metadata: {...}, spec: {...}}.
func (r *KubeResource) buildTemplateDict() *starlark.Dict {
	result := starlark.NewDict(2)
	metadata := starlark.NewDict(2)
	spec := starlark.NewDict(len(r.schema.Fields))

	for fieldName, fieldSpec := range r.schema.Fields {
		val, ok := r.data[fieldName]
		if !ok {
			continue
		}
		if shouldNormalizeNestedField(fieldName) {
			val = normalizeSnakeKeys(val)
		}
		sv, err := goToStarlark(val, fieldSpec.Typ)
		if err != nil {
			continue
		}
		if fieldSpec.MetaKey {
			metadata.SetKey(starlark.String(fieldSpec.JSONKey), sv)
		} else {
			spec.SetKey(starlark.String(fieldSpec.JSONKey), sv)
		}
	}

	if metadata.Len() > 0 {
		result.SetKey(starlark.String("metadata"), metadata)
	}
	if spec.Len() > 0 {
		result.SetKey(starlark.String("spec"), spec)
	}
	return result
}

var mergeableObjMapFields = map[string]bool{
	"labels":      true,
	"annotations": true,
	"data":        true,
	"string_data": true,
}

func deepCopyKubeValue(v any) any {
	switch val := v.(type) {
	case *KubeResource:
		copied := make(map[string]any, len(val.data))
		for k, item := range val.data {
			copied[k] = deepCopyKubeValue(item)
		}
		return &KubeResource{schema: val.schema, data: copied}
	case map[string]any:
		copied := make(map[string]any, len(val))
		for k, item := range val {
			copied[k] = deepCopyKubeValue(item)
		}
		return copied
	case []any:
		copied := make([]any, len(val))
		for i, item := range val {
			copied[i] = deepCopyKubeValue(item)
		}
		return copied
	default:
		return yamllib.DeepCopy(val)
	}
}

func parseDotEnvContent(raw []byte, filePath string) (map[string]string, error) {
	out := make(map[string]string)
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	for idx, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		before, after, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("env file %q line %d: missing '='", filePath, idx+1)
		}
		key := strings.TrimSpace(before)
		if key == "" {
			return nil, fmt.Errorf("env file %q line %d: empty key", filePath, idx+1)
		}
		val := strings.TrimSpace(after)
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		out[key] = val
	}
	return out, nil
}

func extractObjectFileHelpers(thread *starlark.Thread, schema *ResourceSchema, kwargs []starlark.Tuple) (filtered []starlark.Tuple, fileText map[string]any, fileBinary map[string]any, tlsType string, err error) {
	isCM := schema == configMapSchema
	isSec := schema == secretSchema
	if !isCM && !isSec {
		return kwargs, nil, nil, "", nil
	}

	opKind := strings.ToLower(schema.Kind)
	fnName := "config_map"
	if isSec {
		fnName = "secret"
	}

	var fromFilesVal, fromEnvVal, tlsVal starlark.Value
	filtered = make([]starlark.Tuple, 0, len(kwargs))
	for _, kv := range kwargs {
		k := string(kv[0].(starlark.String))
		switch k {
		case "from_files":
			fromFilesVal = kv[1]
		case "from_env_file":
			fromEnvVal = kv[1]
		case "tls":
			if isSec {
				tlsVal = kv[1]
			} else {
				filtered = append(filtered, kv)
			}
		default:
			filtered = append(filtered, kv)
		}
	}

	readCheckedFile := func(rawPath string) ([]byte, error) {
		canon := libkite.CanonicalizePath(rawPath)
		if checkErr := libkite.Check(thread, "fs", "read", fnName, canon); checkErr != nil {
			return nil, checkErr
		}
		raw, readErr := os.ReadFile(rawPath)
		if readErr != nil {
			return nil, fmt.Errorf("k8s.obj.%s: read %q: %w", opKind, rawPath, readErr)
		}
		return raw, nil
	}

	fileText = make(map[string]any)
	fileBinary = make(map[string]any)

	if fromFilesVal != nil && fromFilesVal != starlark.None {
		d, ok, dErr := libkite.ValueToDict(fromFilesVal)
		if dErr != nil {
			return nil, nil, nil, "", fmt.Errorf("k8s.obj.%s: from_files: %w", opKind, dErr)
		}
		if !ok {
			return nil, nil, nil, "", fmt.Errorf("k8s.obj.%s: from_files must be a dict, got %s", opKind, fromFilesVal.Type())
		}
		keys := make([]string, 0, d.Len())
		keyPaths := make(map[string]string, d.Len())
		for _, item := range d.Items() {
			kStr, kOK := starlark.AsString(item[0])
			if !kOK || kStr == "" {
				return nil, nil, nil, "", fmt.Errorf("k8s.obj.%s: from_files keys must be non-empty strings", opKind)
			}
			pStr, pOK := starlark.AsString(item[1])
			if !pOK || pStr == "" {
				return nil, nil, nil, "", fmt.Errorf("k8s.obj.%s: from_files[%q] must be a non-empty file path string", opKind, kStr)
			}
			keys = append(keys, kStr)
			keyPaths[kStr] = pStr
		}
		slices.Sort(keys)
		for _, kStr := range keys {
			raw, rErr := readCheckedFile(keyPaths[kStr])
			if rErr != nil {
				return nil, nil, nil, "", rErr
			}
			if isSec {
				fileText[kStr] = base64.StdEncoding.EncodeToString(raw)
			} else if utf8.Valid(raw) {
				fileText[kStr] = string(raw)
			} else {
				fileBinary[kStr] = base64.StdEncoding.EncodeToString(raw)
			}
		}
	}

	if fromEnvVal != nil && fromEnvVal != starlark.None {
		envPath, ok := starlark.AsString(fromEnvVal)
		if !ok {
			return nil, nil, nil, "", fmt.Errorf("k8s.obj.%s: from_env_file must be a string, got %s", opKind, fromEnvVal.Type())
		}
		if envPath != "" {
			raw, rErr := readCheckedFile(envPath)
			if rErr != nil {
				return nil, nil, nil, "", rErr
			}
			parsed, pErr := parseDotEnvContent(raw, envPath)
			if pErr != nil {
				return nil, nil, nil, "", fmt.Errorf("k8s.obj.%s: %w", opKind, pErr)
			}
			envKeys := make([]string, 0, len(parsed))
			for k := range parsed {
				envKeys = append(envKeys, k)
			}
			slices.Sort(envKeys)
			for _, k := range envKeys {
				if isSec {
					fileText[k] = base64.StdEncoding.EncodeToString([]byte(parsed[k]))
				} else {
					fileText[k] = parsed[k]
				}
			}
		}
	}

	if tlsVal != nil && tlsVal != starlark.None {
		d, ok, dErr := libkite.ValueToDict(tlsVal)
		if dErr != nil {
			return nil, nil, nil, "", fmt.Errorf("k8s.obj.secret: tls: %w", dErr)
		}
		if !ok {
			return nil, nil, nil, "", fmt.Errorf("k8s.obj.secret: tls must be a dict, got %s", tlsVal.Type())
		}
		var certPath, keyPath string
		for _, item := range d.Items() {
			kStr, _ := starlark.AsString(item[0])
			vStr, vOK := starlark.AsString(item[1])
			switch kStr {
			case "cert":
				if !vOK || vStr == "" {
					return nil, nil, nil, "", fmt.Errorf("k8s.obj.secret: tls[\"cert\"] must be a non-empty file path string")
				}
				certPath = vStr
			case "key":
				if !vOK || vStr == "" {
					return nil, nil, nil, "", fmt.Errorf("k8s.obj.secret: tls[\"key\"] must be a non-empty file path string")
				}
				keyPath = vStr
			default:
				return nil, nil, nil, "", fmt.Errorf("k8s.obj.secret: tls supports only \"cert\" and \"key\" (got %q)", kStr)
			}
		}
		if certPath == "" || keyPath == "" {
			return nil, nil, nil, "", fmt.Errorf("k8s.obj.secret: tls requires both \"cert\" and \"key\" paths")
		}
		certBytes, cErr := readCheckedFile(certPath)
		if cErr != nil {
			return nil, nil, nil, "", cErr
		}
		keyBytes, kErr := readCheckedFile(keyPath)
		if kErr != nil {
			return nil, nil, nil, "", kErr
		}
		fileText["tls.crt"] = base64.StdEncoding.EncodeToString(certBytes)
		fileText["tls.key"] = base64.StdEncoding.EncodeToString(keyBytes)
		tlsType = "kubernetes.io/tls"
	}

	return filtered, fileText, fileBinary, tlsType, nil
}

func syncSchemaAliasPair(data map[string]any, a, b string) {
	valA, hasA := data[a]
	valB, hasB := data[b]
	if hasA && !hasB {
		data[b] = valA
	} else if hasB && !hasA {
		data[a] = valB
	}
}

func syncSchemaAliases(schema *ResourceSchema, data map[string]any) {
	switch schema.Kind {
	case "SecurityContext":
		syncSchemaAliasPair(data, "read_only_root", "read_only_root_filesystem")
	case "ReferenceGrant":
		syncSchemaAliasPair(data, "from", "from_refs")
		syncSchemaAliasPair(data, "to", "to_refs")
	}
}

func syncSchemaAliasUpdate(schema *ResourceSchema, data map[string]any, key string, val any) {
	switch schema.Kind {
	case "SecurityContext":
		switch key {
		case "read_only_root":
			data["read_only_root_filesystem"] = val
		case "read_only_root_filesystem":
			data["read_only_root"] = val
		}
	case "ReferenceGrant":
		switch key {
		case "from":
			data["from_refs"] = val
		case "from_refs":
			data["from"] = val
		case "to":
			data["to_refs"] = val
		case "to_refs":
			data["to"] = val
		}
	}
}

// newKubeResource constructs a KubeResource from Starlark args/kwargs.
// Supports dual-mode: positional YAML string, dict, or existing KubeResource, plus kwargs for overrides.
func newKubeResource(schema *ResourceSchema, args starlark.Tuple, kwargs []starlark.Tuple) (*KubeResource, error) {
	return newKubeResourceWithThread(nil, schema, args, kwargs)
}

func newKubeResourceWithThread(thread *starlark.Thread, schema *ResourceSchema, args starlark.Tuple, kwargs []starlark.Tuple) (*KubeResource, error) {
	data := make(map[string]any)
	hasBase := len(args) > 0

	// Handle positional argument: YAML string, dict, or existing KubeResource
	if hasBase {
		if len(args) > 1 {
			return nil, fmt.Errorf("k8s.obj.%s: expected at most 1 positional argument, got %d", strings.ToLower(schema.Kind), len(args))
		}
		switch v := args[0].(type) {
		case *KubeResource:
			if v.schema.Kind != schema.Kind {
				return nil, fmt.Errorf("k8s.obj.%s: cannot clone %s into %s", strings.ToLower(schema.Kind), v.schema.Kind, schema.Kind)
			}
			for k, item := range v.data {
				data[k] = deepCopyKubeValue(item)
			}
		case starlark.String:
			parsed, err := parseYAML(string(v))
			if err != nil {
				return nil, fmt.Errorf("k8s.obj.%s: %w", strings.ToLower(schema.Kind), err)
			}
			m, err := startype.Dict(parsed).ToMap()
			if err != nil {
				return nil, fmt.Errorf("k8s.obj.%s: %w", strings.ToLower(schema.Kind), err)
			}
			extractFieldsFromMap(schema, m, data)
		case *starlark.Dict, *starlarkstruct.Struct, *AttrDict:
			m, _, err := libkite.ValueToMap(v)
			if err != nil {
				return nil, fmt.Errorf("k8s.obj.%s: %w", strings.ToLower(schema.Kind), err)
			}
			extractFieldsFromMap(schema, m, data)
		default:
			return nil, fmt.Errorf("k8s.obj.%s: positional arg must be YAML string, dict, struct, or k8s object, got %s", strings.ToLower(schema.Kind), v.Type())
		}
		syncSchemaAliases(schema, data)
	}

	filteredKwargs, fileText, fileBinary, tlsType, err := extractObjectFileHelpers(thread, schema, kwargs)
	if err != nil {
		return nil, err
	}
	if len(fileText) > 0 {
		if existingMap, ok := data["data"].(map[string]any); ok {
			data["data"] = yamllib.MergeMaps(existingMap, fileText, "replace", "")
		} else {
			data["data"] = fileText
		}
	}
	if len(fileBinary) > 0 {
		if existingMap, ok := data["binary_data"].(map[string]any); ok {
			data["binary_data"] = yamllib.MergeMaps(existingMap, fileBinary, "replace", "")
		} else {
			data["binary_data"] = fileBinary
		}
	}
	if tlsType != "" {
		data["type"] = tlsType
	}

	// Apply kwargs (override positional/helper data; merge map fields when cloning or using file helpers)
	mergeMapsFromHelpers := hasBase || len(fileText) > 0 || len(fileBinary) > 0
	for _, kv := range filteredKwargs {
		key := string(kv[0].(starlark.String))
		val := kv[1]

		spec, ok := schema.Fields[key]
		if !ok {
			return nil, fmt.Errorf("k8s.obj.%s: unknown field %q", strings.ToLower(schema.Kind), key)
		}

		goVal, err := starlarkToGo(val, spec.Typ)
		if err != nil {
			return nil, fmt.Errorf("k8s.obj.%s: field %q: %w", strings.ToLower(schema.Kind), key, err)
		}
		if key == "resource_claims" {
			goVal = normalizeResourceClaims(goVal)
		}
		if key == "gateway_class" || key == "gateway_class_name" || key == "policy_name" {
			if kr, ok := val.(*KubeResource); ok {
				if n, ok := kr.data["name"].(string); ok {
					goVal = n
				}
			}
		}
		if key == "role_ref" {
			if kr, ok := val.(*KubeResource); ok && (kr.schema.Kind == "Role" || kr.schema.Kind == "ClusterRole") {
				goVal = &KubeResource{
					schema: roleRefSchema,
					data: map[string]any{
						"api_group": "rbac.authorization.k8s.io",
						"kind":      kr.schema.Kind,
						"name":      kr.data["name"],
					},
				}
			}
		}
		if mergeMapsFromHelpers && mergeableObjMapFields[key] {
			if existingMap, ok := data[key].(map[string]any); ok {
				if overrideMap, ok := goVal.(map[string]any); ok {
					data[key] = yamllib.MergeMaps(existingMap, overrideMap, "replace", "")
					continue
				}
			}
		}
		data[key] = goVal
		syncSchemaAliasUpdate(schema, data, key, goVal)
	}

	// Auto-build template for workload types when containers= is provided
	if err := autoTemplate(schema, data); err != nil {
		return nil, err
	}

	// Check required fields
	for fieldName, spec := range schema.Fields {
		if spec.Required {
			if _, ok := data[fieldName]; !ok {
				return nil, fmt.Errorf("k8s.obj.%s: missing required field %q", strings.ToLower(schema.Kind), fieldName)
			}
		}
	}
	if schema.Kind == "ReferenceGrant" {
		if _, ok := data["from_refs"]; !ok {
			return nil, fmt.Errorf("k8s.obj.referencegrant: missing required field %q", "from_refs")
		}
		if _, ok := data["to_refs"]; !ok {
			return nil, fmt.Errorf("k8s.obj.referencegrant: missing required field %q", "to_refs")
		}
	}

	// Apply defaults
	for fieldName, spec := range schema.Fields {
		if spec.DefaultVal != nil {
			if _, ok := data[fieldName]; !ok {
				data[fieldName] = spec.DefaultVal
			}
		}
	}

	return &KubeResource{schema: schema, data: data}, nil
}

// extractFieldsFromMap populates data from a raw map (from YAML or dict).
func extractFieldsFromMap(schema *ResourceSchema, m map[string]any, data map[string]any) {
	if schema.IsSubObject {
		// Sub-objects: fields are at top level
		for fieldName, spec := range schema.Fields {
			if v, ok := m[spec.JSONKey]; ok {
				if fieldName == "resource_claims" {
					v = normalizeResourceClaims(v)
				}
				data[fieldName] = v
			}
		}
		if schema.Kind == "Container" {
			if res, ok := m["resources"].(map[string]any); ok {
				if cl, ok := res["claims"]; ok {
					if _, hasClaims := data["claims"]; !hasClaims {
						data["claims"] = cl
					}
				}
			}
		}
		return
	}

	// Top-level resources: extract from metadata and spec
	if metadata, ok := m["metadata"].(map[string]any); ok {
		if name, ok := metadata["name"]; ok {
			data["name"] = name
		}
		if ns, ok := metadata["namespace"]; ok {
			data["namespace"] = ns
		}
		if labels, ok := metadata["labels"]; ok {
			data["labels"] = labels
		}
		if annotations, ok := metadata["annotations"]; ok {
			data["annotations"] = annotations
		}
	}

	if spec, ok := m["spec"].(map[string]any); ok {
		for fieldName, fieldSpec := range schema.Fields {
			if !fieldSpec.SpecKey {
				continue
			}
			if v, ok := spec[fieldSpec.JSONKey]; ok {
				if fieldName == "resource_claims" {
					v = normalizeResourceClaims(v)
				}
				data[fieldName] = v
			}
		}
	}

	// Direct top-level fields (e.g., ConfigMap.data, Role.rules, PriorityClass.value, webhooks)
	for fieldName, fieldSpec := range schema.Fields {
		if fieldSpec.SpecKey {
			continue
		}
		if _, isMeta := metadataFields[fieldName]; isMeta {
			continue
		}
		switch fieldName {
		case "storage", "device_class", "count", "allocation_mode", "request_name", "device_tolerations", "claim_metadata":
			continue
		case "selectors":
			if schema.Kind == "ResourceClaim" {
				continue
			}
		}
		if v, ok := m[fieldSpec.JSONKey]; ok {
			data[fieldName] = v
		} else if v, ok := m[fieldName]; ok {
			data[fieldName] = v
		}
	}
}
