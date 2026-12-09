package k8s

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/project-starkite/starkite/libkite"
)

const (
	openAPISchemaRefPrefix = "#/components/schemas/"
	maxExplainDepth        = 12
)

type openAPIV3Doc struct {
	Components struct {
		Schemas map[string]*openAPIV3Schema `json:"schemas"`
	} `json:"components"`
}

type openAPIV3GVK struct {
	Group   string `json:"group"`
	Version string `json:"version"`
	Kind    string `json:"kind"`
}

type openAPIV3Schema struct {
	Ref                  string                      `json:"$ref"`
	Type                 string                      `json:"type"`
	Format               string                      `json:"format"`
	Description          string                      `json:"description"`
	Required             []string                    `json:"required"`
	Properties           map[string]*openAPIV3Schema `json:"properties"`
	Items                *openAPIV3Schema            `json:"items"`
	AllOf                []*openAPIV3Schema          `json:"allOf"`
	AdditionalProperties json.RawMessage             `json:"additionalProperties"`
	GVKs                 []openAPIV3GVK              `json:"x-kubernetes-group-version-kind"`
}

// explain retrieves and formats OpenAPI v3 schema documentation for a Kubernetes resource kind or nested field path.
// Signature: k8s.explain(kind, field="", recursive=False, timeout="")
// Returns: struct(kind=str, group=str, version=str, field=str, type=str, description=str, required=list[str], fields=dict)
func (c *K8sClient) explain(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := libkite.Check(thread, "k8s", "read", "explain", c.permResource()); err != nil {
		return nil, err
	}

	var p struct {
		Kind      string `name:"kind" position:"0" required:"true"`
		Field     string `name:"field"`
		Recursive bool   `name:"recursive"`
		Timeout   string `name:"timeout"`
	}
	if err := startype.Args(args, kwargs).Go(&p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Kind) == "" {
		return nil, fmt.Errorf("k8s.explain: kind must be non-empty")
	}

	_, cancel, err := c.contextWithTimeout(thread, p.Timeout)
	if err != nil {
		return nil, fmt.Errorf("k8s.explain: %w", err)
	}
	defer cancel()

	if c.disc == nil {
		return nil, fmt.Errorf("k8s.explain: discovery client unavailable")
	}

	gvr, canonKind, _, err := c.resolver.ResolveWithKind(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("k8s.explain: %w", err)
	}
	if canonKind == "" {
		canonKind = strings.TrimSpace(p.Kind)
	}

	oa3 := c.disc.OpenAPIV3()
	if oa3 == nil {
		return nil, fmt.Errorf("k8s.explain: cluster OpenAPI v3 client unavailable")
	}

	paths, err := oa3.Paths()
	if err != nil {
		return nil, fmt.Errorf("k8s.explain: failed to list OpenAPI v3 paths: %w", err)
	}

	pathKey := "api/" + gvr.Version
	if gvr.Group != "" {
		pathKey = "apis/" + gvr.Group + "/" + gvr.Version
	}
	gv, ok := paths[pathKey]
	if !ok || gv == nil {
		return nil, fmt.Errorf("k8s.explain: OpenAPI v3 document %q not found for %s", pathKey, p.Kind)
	}

	rawSchema, err := gv.Schema(runtime.ContentTypeJSON)
	if err != nil {
		return nil, fmt.Errorf("k8s.explain: failed to load OpenAPI v3 schema for %s: %w", pathKey, err)
	}

	var doc openAPIV3Doc
	if err := json.Unmarshal(rawSchema, &doc); err != nil {
		return nil, fmt.Errorf("k8s.explain: invalid OpenAPI v3 JSON for %s: %w", pathKey, err)
	}

	rootName, rootSchema := findOpenAPIRootSchema(doc.Components.Schemas, gvr.Group, gvr.Version, canonKind)
	if rootSchema == nil {
		return nil, fmt.Errorf("k8s.explain: schema for %s/%s Kind=%s not found in %s", gvr.Group, gvr.Version, canonKind, pathKey)
	}

	curSchema, curRef, curDesc, curType := resolveOpenAPISchema(doc.Components.Schemas, rootSchema, rootName)
	if p.Field != "" {
		segments := strings.Split(p.Field, ".")
		traversed := make([]string, 0, len(segments))
		for _, seg := range segments {
			if seg == "" {
				return nil, fmt.Errorf("k8s.explain: invalid field path %q", p.Field)
			}
			// Step into array element schema when traversing through slice fields (e.g. spec.containers.image).
			if curType == "array" && curSchema.Items != nil {
				curSchema, _, _, _ = resolveOpenAPISchema(doc.Components.Schemas, curSchema.Items, "")
			}
			if curSchema == nil || curSchema.Properties == nil {
				at := canonKind
				if len(traversed) > 0 {
					at += "." + strings.Join(traversed, ".")
				}
				return nil, fmt.Errorf("k8s.explain: field %q not found on %s (%s has no nested fields)", p.Field, canonKind, at)
			}
			child, exists := curSchema.Properties[seg]
			if !exists || child == nil {
				return nil, fmt.Errorf("k8s.explain: field %q not found on %s", p.Field, canonKind)
			}
			traversed = append(traversed, seg)
			curSchema, curRef, curDesc, curType = resolveOpenAPISchema(doc.Components.Schemas, child, "")
		}
	}

	propSource := curSchema
	propRef := curRef
	if curType == "array" && curSchema != nil && curSchema.Items != nil {
		propSource, propRef, _, _ = resolveOpenAPISchema(doc.Components.Schemas, curSchema.Items, "")
	}

	var requiredFields []string
	if propSource != nil && len(propSource.Required) > 0 {
		requiredFields = slices.Clone(propSource.Required)
	}

	inStack := make(map[string]bool)
	if curRef != "" {
		inStack[curRef] = true
	}
	if propRef != "" {
		inStack[propRef] = true
	}

	fieldsDict := buildExplainFieldsDict(doc.Components.Schemas, propSource, p.Recursive, 0, inStack)

	return newK8sStruct(starlark.StringDict{
		"kind":        starlark.String(canonKind),
		"group":       starlark.String(gvr.Group),
		"version":     starlark.String(gvr.Version),
		"field":       starlark.String(p.Field),
		"type":        starlark.String(curType),
		"description": starlark.String(curDesc),
		"required":    stringListValue(requiredFields),
		"fields":      fieldsDict,
	}), nil
}

func findOpenAPIRootSchema(schemas map[string]*openAPIV3Schema, group, version, kind string) (string, *openAPIV3Schema) {
	if len(schemas) == 0 {
		return "", nil
	}
	names := make([]string, 0, len(schemas))
	for name := range schemas {
		names = append(names, name)
	}
	slices.Sort(names)

	for _, name := range names {
		s := schemas[name]
		if s == nil {
			continue
		}
		for _, gvk := range s.GVKs {
			if gvk.Group == group && gvk.Version == version && strings.EqualFold(gvk.Kind, kind) {
				return name, s
			}
		}
	}

	versionSuffix := "." + version + "." + kind
	for _, name := range names {
		if strings.HasSuffix(name, versionSuffix) {
			return name, schemas[name]
		}
	}
	kindSuffix := "." + kind
	for _, name := range names {
		if name == kind || strings.HasSuffix(name, kindSuffix) {
			return name, schemas[name]
		}
	}
	return "", nil
}

func resolveOpenAPISchema(schemas map[string]*openAPIV3Schema, s *openAPIV3Schema, initialRef string) (*openAPIV3Schema, string, string, string) {
	if s == nil {
		return nil, initialRef, "", ""
	}

	cur := s
	refName := initialRef
	desc := s.Description
	typ := s.Type
	seen := make(map[string]bool)
	if initialRef != "" {
		seen[initialRef] = true
	}

	for range 32 {
		if cur.Ref != "" {
			nextRef := strings.TrimPrefix(cur.Ref, openAPISchemaRefPrefix)
			if seen[nextRef] {
				break
			}
			target := schemas[nextRef]
			if target == nil {
				break
			}
			seen[nextRef] = true
			refName = nextRef
			cur = target
			if desc == "" {
				desc = cur.Description
			}
			if typ == "" {
				typ = cur.Type
			}
			continue
		}
		if len(cur.AllOf) == 1 && len(cur.Properties) == 0 {
			next := cur.AllOf[0]
			if next == nil {
				break
			}
			cur = next
			if desc == "" {
				desc = cur.Description
			}
			if typ == "" {
				typ = cur.Type
			}
			continue
		}
		break
	}

	if typ == "" {
		switch {
		case len(cur.Properties) > 0 || len(cur.AdditionalProperties) > 0:
			typ = "object"
		case cur.Items != nil:
			typ = "array"
		}
	}
	return cur, refName, desc, typ
}

func buildExplainFieldsDict(schemas map[string]*openAPIV3Schema, owner *openAPIV3Schema, recursive bool, depth int, inStack map[string]bool) *starlark.Dict {
	if owner == nil || len(owner.Properties) == 0 {
		return starlark.NewDict(0)
	}

	reqSet := make(map[string]bool, len(owner.Required))
	for _, r := range owner.Required {
		reqSet[r] = true
	}

	propNames := make([]string, 0, len(owner.Properties))
	for k := range owner.Properties {
		propNames = append(propNames, k)
	}
	slices.Sort(propNames)

	out := starlark.NewDict(len(propNames))
	for _, name := range propNames {
		rawProp := owner.Properties[name]
		resolved, childRef, desc, typ := resolveOpenAPISchema(schemas, rawProp, "")

		nestedFields := starlark.NewDict(0)
		if recursive && depth < maxExplainDepth && resolved != nil {
			nested := resolved
			nestedRef := childRef
			if typ == "array" && resolved.Items != nil {
				nested, nestedRef, _, _ = resolveOpenAPISchema(schemas, resolved.Items, "")
			}
			if nested != nil && len(nested.Properties) > 0 && (nestedRef == "" || !inStack[nestedRef]) {
				if nestedRef != "" {
					inStack[nestedRef] = true
				}
				nestedFields = buildExplainFieldsDict(schemas, nested, recursive, depth+1, inStack)
				if nestedRef != "" {
					delete(inStack, nestedRef)
				}
			}
		}

		_ = out.SetKey(starlark.String(name), newK8sStruct(starlark.StringDict{
			"type":        starlark.String(typ),
			"description": starlark.String(desc),
			"required":    starlark.Bool(reqSet[name]),
			"fields":      nestedFields,
		}))
	}
	return out
}
