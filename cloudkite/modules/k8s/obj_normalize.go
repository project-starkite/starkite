package k8s

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/project-starkite/starkite/libkite"
	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
)

// workloadKinds lists resource kinds that support pod field flattening.
var workloadKinds = map[string]bool{
	"Deployment":  true,
	"StatefulSet": true,
	"DaemonSet":   true,
	"Job":         true,
	"CronJob":     true,
}

// podFieldNames lists the canonical snake_case PodSpec field names consumed by autoTemplate.
var podFieldNames = func() []string {
	names := make([]string, len(podSpecFieldDefs))
	for i, def := range podSpecFieldDefs {
		names[i] = def.name
	}
	return names
}()

// normalizeResizePolicy converts user-friendly snake_case keys in container resize_policy
// (resource_name, restart_policy) to Kubernetes camelCase JSONKeys (resourceName, restartPolicy).
func normalizeResizePolicy(val any) any {
	items, ok := val.([]any)
	if !ok {
		return val
	}
	normalized := make([]any, len(items))
	for i, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			normalized[i] = item
			continue
		}
		entry := make(map[string]any, len(m))
		for k, v := range m {
			switch k {
			case "resource_name":
				entry["resourceName"] = v
			case "restart_policy":
				entry["restartPolicy"] = v
			default:
				entry[k] = v
			}
		}
		normalized[i] = entry
	}
	return normalized
}

// normalizeSecurityContext converts user-friendly snake_case keys in security_context dicts
// to Kubernetes camelCase JSONKeys.
func normalizeSecurityContext(val any) any {
	m, ok := val.(map[string]any)
	if !ok {
		return val
	}
	entry := make(map[string]any, len(m))
	for k, v := range m {
		switch k {
		case "apparmor_profile":
			entry["appArmorProfile"] = v
		case "seccomp_profile":
			entry["seccompProfile"] = v
		case "run_as_non_root":
			entry["runAsNonRoot"] = v
		case "read_only_root", "read_only_root_filesystem":
			entry["readOnlyRootFilesystem"] = v
		case "allow_privilege_escalation":
			entry["allowPrivilegeEscalation"] = v
		case "se_linux_options":
			entry["seLinuxOptions"] = v
		case "run_as_user":
			entry["runAsUser"] = v
		case "run_as_group":
			entry["runAsGroup"] = v
		case "windows_options":
			entry["windowsOptions"] = v
		case "fs_group":
			entry["fsGroup"] = v
		case "fs_group_change_policy":
			entry["fsGroupChangePolicy"] = v
		default:
			entry[k] = v
		}
	}
	return entry
}

// normalizeResourceClaims converts user-friendly snake_case keys in resource claim
// references (e.g. claim_name, template_name) to Kubernetes camelCase JSONKeys
// (resourceClaimName, resourceClaimTemplateName).
func normalizeResourceClaims(val any) any {
	items, ok := val.([]any)
	if !ok {
		return val
	}
	normalized := make([]any, len(items))
	for i, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			normalized[i] = item
			continue
		}
		entry := make(map[string]any, len(m))
		for k, v := range m {
			switch k {
			case "claim_name", "resource_claim_name":
				entry["resourceClaimName"] = v
			case "template_name", "resource_claim_template_name":
				entry["resourceClaimTemplateName"] = v
			default:
				entry[k] = v
			}
		}
		normalized[i] = entry
	}
	return normalized
}

// snakeToCamel converts a snake_case identifier to lowerCamelCase.
func snakeToCamel(s string) string {
	if !strings.Contains(s, "_") {
		return s
	}
	var b strings.Builder
	capitalizeNext := false
	for _, r := range s {
		if r == '_' {
			capitalizeNext = true
			continue
		}
		if capitalizeNext {
			b.WriteRune(unicode.ToUpper(r))
			capitalizeNext = false
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func structToCamelDict(s *starlarkstruct.Struct) *starlark.Dict {
	names := s.AttrNames()
	d := starlark.NewDict(len(names))
	for _, k := range names {
		if fv, err := s.Attr(k); err == nil {
			_ = d.SetKey(starlark.String(snakeToCamel(k)), normalizeSnakeKeysValue(fv))
		}
	}
	return d
}

// normalizeSnakeKeys recursively converts dictionary keys in nested maps/lists
// from snake_case to Kubernetes camelCase.
func normalizeSnakeKeys(val any) any {
	switch v := val.(type) {
	case *starlark.Dict:
		d := starlark.NewDict(v.Len())
		for _, item := range v.Items() {
			k, ok := starlark.AsString(item[0])
			if ok {
				d.SetKey(starlark.String(snakeToCamel(k)), normalizeSnakeKeysValue(item[1]))
			} else {
				d.SetKey(item[0], normalizeSnakeKeysValue(item[1]))
			}
		}
		return d
	case *starlarkstruct.Struct:
		return structToCamelDict(v)
	case *starlark.List:
		elems := make([]starlark.Value, v.Len())
		for i := range v.Len() {
			elems[i] = normalizeSnakeKeysValue(v.Index(i))
		}
		return starlark.NewList(elems)
	case map[string]any:
		res := make(map[string]any, len(v))
		for k, item := range v {
			res[snakeToCamel(k)] = normalizeSnakeKeys(item)
		}
		return res
	case []any:
		res := make([]any, len(v))
		for i, item := range v {
			res[i] = normalizeSnakeKeys(item)
		}
		return res
	default:
		return val
	}
}

func normalizeSnakeKeysValue(val starlark.Value) starlark.Value {
	if d, ok, err := libkite.ValueToDict(val); err == nil && ok {
		val = d
	}
	switch v := val.(type) {
	case *starlark.Dict:
		d := starlark.NewDict(v.Len())
		for _, item := range v.Items() {
			k, ok := starlark.AsString(item[0])
			if ok {
				d.SetKey(starlark.String(snakeToCamel(k)), normalizeSnakeKeysValue(item[1]))
			} else {
				d.SetKey(item[0], normalizeSnakeKeysValue(item[1]))
			}
		}
		return d
	case *starlarkstruct.Struct:
		return structToCamelDict(v)
	case *starlark.List:
		elems := make([]starlark.Value, v.Len())
		for i := range v.Len() {
			elems[i] = normalizeSnakeKeysValue(v.Index(i))
		}
		return starlark.NewList(elems)
	default:
		return val
	}
}

// normalizeParentRefs converts parent references (strings, KubeResource, or dicts)
// to standard Gateway API parentRef structures.
func normalizeParentRefs(val any) any {
	switch v := val.(type) {
	case *starlarkstruct.Struct:
		return structToCamelDict(v)
	case *starlark.List:
		elems := make([]starlark.Value, v.Len())
		for i := range v.Len() {
			item := v.Index(i)
			switch it := item.(type) {
			case *KubeResource:
				d := starlark.NewDict(1)
				if name, ok := it.data["name"].(string); ok {
					d.SetKey(starlark.String("name"), starlark.String(name))
				}
				elems[i] = d
			case starlark.String:
				d := starlark.NewDict(1)
				d.SetKey(starlark.String("name"), it)
				elems[i] = d
			default:
				elems[i] = normalizeSnakeKeysValue(it)
			}
		}
		return starlark.NewList(elems)
	case []any:
		res := make([]any, len(v))
		for i, item := range v {
			switch it := item.(type) {
			case *KubeResource:
				name, _ := it.data["name"].(string)
				res[i] = map[string]any{"name": name}
			case string:
				res[i] = map[string]any{"name": it}
			default:
				res[i] = normalizeSnakeKeys(it)
			}
		}
		return res
	default:
		return normalizeSnakeKeys(val)
	}
}

func shouldNormalizeNestedField(fieldName string) bool {
	switch fieldName {
	case "topology_spread_constraints",
		"image_pull_secrets",
		"scheduling_gates",
		"scheduling_group",
		"readiness_gates",
		"lifecycle",
		"grpc",
		"pod_failure_policy",
		"success_policy",
		"scheduling",
		"persistent_volume_claim_retention_policy",
		"pvc_retention_policy",
		"behavior":
		return true
	default:
		return false
	}
}

// autoTemplate builds spec.template (and spec.selector) automatically when
// `containers` is provided to a workload constructor without an explicit `template`.
// For CronJob, it builds the full jobTemplate.spec.template chain.
func autoTemplate(schema *ResourceSchema, data map[string]any) error {
	if !workloadKinds[schema.Kind] {
		return nil
	}

	_, hasContainers := data["containers"]
	_, hasTemplate := data["template"]
	_, hasJobTemplate := data["job_template"]

	if !hasContainers {
		return nil // no auto-build needed
	}

	if hasTemplate {
		return fmt.Errorf("k8s.obj.%s: cannot specify both 'containers' and 'template'", strings.ToLower(schema.Kind))
	}
	if hasJobTemplate {
		return fmt.Errorf("k8s.obj.%s: cannot specify both 'containers' and 'job_template'", strings.ToLower(schema.Kind))
	}

	// Build pod spec from pod-level fields
	podSpec := map[string]any{}
	for _, field := range podFieldNames {
		if v, ok := data[field]; ok {
			spec := podTemplateFields[field]
			if field == "resource_claims" {
				podSpec[spec.JSONKey] = normalizeResourceClaims(v)
			} else if field == "security_context" {
				if _, isKR := v.(*KubeResource); !isKR {
					podSpec[spec.JSONKey] = normalizeSecurityContext(v)
				} else {
					podSpec[spec.JSONKey] = v
				}
			} else if shouldNormalizeNestedField(field) {
				podSpec[spec.JSONKey] = normalizeSnakeKeys(v)
			} else {
				podSpec[spec.JSONKey] = v
			}
			delete(data, field)
		}
	}

	// Build template metadata
	tmplLabels := data["labels"] // inherit from resource labels by default
	if tl, ok := data["template_labels"]; ok {
		tmplLabels = tl
		delete(data, "template_labels")
	}
	tmplMeta := map[string]any{}
	if tmplLabels != nil {
		tmplMeta["labels"] = tmplLabels
	}
	if ta, ok := data["template_annotations"]; ok {
		tmplMeta["annotations"] = ta
		delete(data, "template_annotations")
	}

	template := map[string]any{
		"metadata": tmplMeta,
		"spec":     podSpec,
	}

	if schema.Kind == "CronJob" {
		// CronJob: build jobTemplate.spec.template chain
		data["job_template"] = map[string]any{
			"spec": map[string]any{
				"template": template,
			},
		}
	} else {
		data["template"] = template
	}

	// Auto-derive selector if not provided
	if _, hasSelector := data["selector"]; !hasSelector && tmplLabels != nil {
		data["selector"] = map[string]any{"matchLabels": tmplLabels}
	}

	return nil
}

// goToStarlark converts a Go value to a starlark.Value with type hint.
func goToStarlark(val any, typ FieldType) (starlark.Value, error) {
	if val == nil {
		return starlark.None, nil
	}

	switch typ {
	case FieldKubeObject:
		// If it's a KubeResource, return its dict
		if kr, ok := val.(*KubeResource); ok {
			return kr.ToDict(), nil
		}
		// If it's already a starlark dict, pass through
		if d, ok := val.(*starlark.Dict); ok {
			return d, nil
		}
		// If it's a map, convert (use goToStarlarkDeep to resolve nested KubeResource)
		if m, ok := val.(map[string]any); ok {
			return goToStarlarkDeep(m)
		}
	case FieldList:
		if items, ok := val.([]any); ok {
			elems := make([]starlark.Value, 0, len(items))
			for _, item := range items {
				// Try KubeResource first
				if kr, ok := item.(*KubeResource); ok {
					elems = append(elems, kr.ToDict())
				} else {
					sv, err := startype.Go(item).ToStarlarkValue()
					if err != nil {
						return nil, err
					}
					elems = append(elems, sv)
				}
			}
			return starlark.NewList(elems), nil
		}
	case FieldDict:
		if m, ok := val.(map[string]any); ok {
			return goToStarlarkDeep(m)
		}
	case FieldAny:
		if kr, ok := val.(*KubeResource); ok {
			return kr.ToDict(), nil
		}
		if m, ok := val.(map[string]any); ok {
			return goToStarlarkDeep(m)
		}
	}

	return startype.Go(val).ToStarlarkValue()
}

// resolveStarlarkValue recursively walks a Starlark value and replaces
// KubeResource with ToDict() and structs with *starlark.Dict so conversion
// adapters see standard Starlark dicts.
func resolveStarlarkValue(v starlark.Value) starlark.Value {
	switch val := v.(type) {
	case *KubeResource:
		return val.ToDict()
	case *starlark.Dict:
		resolved := starlark.NewDict(val.Len())
		for _, kv := range val.Items() {
			_ = resolved.SetKey(kv[0], resolveStarlarkValue(kv[1]))
		}
		return resolved
	case *starlarkstruct.Struct:
		names := val.AttrNames()
		resolved := starlark.NewDict(len(names))
		for _, k := range names {
			if fv, err := val.Attr(k); err == nil {
				_ = resolved.SetKey(starlark.String(k), resolveStarlarkValue(fv))
			}
		}
		return resolved
	case *starlark.List:
		elems := make([]starlark.Value, val.Len())
		for i := range val.Len() {
			elems[i] = resolveStarlarkValue(val.Index(i))
		}
		return starlark.NewList(elems)
	case starlark.Tuple:
		elems := make([]starlark.Value, len(val))
		for i, elem := range val {
			elems[i] = resolveStarlarkValue(elem)
		}
		return starlark.Tuple(elems)
	default:
		return v
	}
}

// goToStarlarkDeep converts a Go value to a starlark.Value, handling
// nested *KubeResource in maps and slices (used by FieldDict).
func goToStarlarkDeep(val any) (starlark.Value, error) {
	switch v := val.(type) {
	case *KubeResource:
		return v.ToDict(), nil
	case map[string]any:
		d := starlark.NewDict(len(v))
		for k, item := range v {
			sv, err := goToStarlarkDeep(item)
			if err != nil {
				return nil, err
			}
			d.SetKey(starlark.String(k), sv)
		}
		return d, nil
	case []any:
		elems := make([]starlark.Value, len(v))
		for i, item := range v {
			sv, err := goToStarlarkDeep(item)
			if err != nil {
				return nil, err
			}
			elems[i] = sv
		}
		return starlark.NewList(elems), nil
	default:
		return startype.Go(val).ToStarlarkValue()
	}
}

// starlarkToGo converts a starlark.Value to a Go value with type hint.
func starlarkToGo(val starlark.Value, typ FieldType) (any, error) {
	if kr, ok := val.(*KubeResource); ok {
		if typ == FieldString {
			if n, ok := kr.data["name"].(string); ok {
				return n, nil
			}
		}
	}
	switch typ {
	case FieldKubeObject:
		if kr, ok := val.(*KubeResource); ok {
			return kr, nil
		}
		if m, ok, err := libkite.ValueToMap(resolveStarlarkValue(val)); err != nil {
			return nil, err
		} else if ok {
			return m, nil
		}
		return nil, fmt.Errorf("expected k8s object, dict, or struct, got %s", val.Type())

	case FieldList:
		if l, ok := val.(*starlark.List); ok {
			items := make([]any, 0, l.Len())
			for i := range l.Len() {
				goVal, err := starlarkToGo(l.Index(i), FieldAny)
				if err != nil {
					return nil, err
				}
				items = append(items, goVal)
			}
			return items, nil
		}
		return nil, fmt.Errorf("expected list, got %s", val.Type())

	case FieldDict:
		if m, ok, err := libkite.ValueToMap(resolveStarlarkValue(val)); err != nil {
			return nil, err
		} else if ok {
			return m, nil
		}
		return nil, fmt.Errorf("expected dict or struct, got %s", val.Type())

	case FieldAny:
		if kr, ok := val.(*KubeResource); ok {
			return kr, nil
		}
		return libkite.ValueToGo(resolveStarlarkValue(val))

	default:
		return libkite.ValueToGo(val)
	}
}
