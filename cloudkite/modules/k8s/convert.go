package k8s

import (
	"bytes"
	"fmt"
	"io"

	"github.com/project-starkite/starkite/libkite"
	"github.com/vladimirvivien/startype"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"gopkg.in/yaml.v3"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Type aliases for brevity across the k8s package.
type (
	unstructuredObj  = unstructured.Unstructured
	unstructuredList = unstructured.UnstructuredList
)

func newK8sStruct(fields starlark.StringDict) *starlarkstruct.Struct {
	return starlarkstruct.FromStringDict(starlarkstruct.Default, fields)
}

func stringListValue(items []string) *starlark.List {
	vals := make([]starlark.Value, len(items))
	for i, s := range items {
		vals[i] = starlark.String(s)
	}
	return starlark.NewList(vals)
}

func asStringSlice(val starlark.Value, op, field string) ([]string, error) {
	if val == nil || val == starlark.None {
		return nil, nil
	}
	switch v := val.(type) {
	case *starlark.List:
		out := make([]string, 0, v.Len())
		for i := range v.Len() {
			s, ok := starlark.AsString(v.Index(i))
			if !ok {
				return nil, fmt.Errorf("%s: %s elements must be strings, got %s", op, field, v.Index(i).Type())
			}
			out = append(out, s)
		}
		return out, nil
	case starlark.Tuple:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := starlark.AsString(item)
			if !ok {
				return nil, fmt.Errorf("%s: %s elements must be strings, got %s", op, field, item.Type())
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%s: %s must be a list of strings, got %s", op, field, val.Type())
	}
}

// dictToUnstructured converts a Starlark dictionary, AttrDict, or struct to an *unstructured.Unstructured.
func dictToUnstructured(val starlark.Value) (*unstructured.Unstructured, error) {
	if m, ok, err := libkite.ValueToMap(val); err != nil {
		return nil, fmt.Errorf("dict to map: %w", err)
	} else if ok {
		return &unstructured.Unstructured{Object: m}, nil
	}
	return nil, fmt.Errorf("expected dict, AttrDict, or struct, got %s", val.Type())
}

// unstructuredToDict converts an *unstructured.Unstructured to an *AttrDict.
func unstructuredToDict(obj *unstructured.Unstructured) (*AttrDict, error) {
	if obj == nil {
		return nil, nil
	}
	return unstructuredToAttrDict(obj), nil
}

// parseYAML parses a YAML string into a *starlark.Dict, enforcing KYAML duplicate key checks.
func parseYAML(s string) (*starlark.Dict, error) {
	var node yaml.Node
	if err := yaml.Unmarshal([]byte(s), &node); err != nil {
		return nil, fmt.Errorf("yaml parse: %w", err)
	}
	if err := checkDuplicateKeys(&node); err != nil {
		return nil, err
	}
	var m map[string]any
	if err := node.Decode(&m); err != nil {
		return nil, fmt.Errorf("yaml parse: %w", err)
	}
	return startype.Map(m).ToDict()
}

// yamlToUnstructuredList parses multi-document YAML into a list of Unstructured objects, enforcing KYAML duplicate key checks.
func yamlToUnstructuredList(yamlStr string) ([]*unstructured.Unstructured, error) {
	var result []*unstructured.Unstructured
	decoder := yaml.NewDecoder(bytes.NewReader([]byte(yamlStr)))

	for {
		var node yaml.Node
		err := decoder.Decode(&node)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("yaml decode: %w", err)
		}
		if err := checkDuplicateKeys(&node); err != nil {
			return nil, err
		}
		var doc map[string]any
		if err := node.Decode(&doc); err != nil {
			return nil, fmt.Errorf("yaml decode: %w", err)
		}
		if doc == nil {
			continue
		}
		result = append(result, &unstructured.Unstructured{Object: doc})
	}

	if len(result) == 0 {
		return nil, fmt.Errorf("no documents found in YAML")
	}

	return result, nil
}

// resolveManifest converts a Starlark value to a *starlark.Dict or *AttrDict.
// Handles KubeObject (via ToDict), *AttrDict, *starlark.Dict, *starlarkstruct.Struct, and YAML strings.
func resolveManifest(val starlark.Value) (starlark.Value, error) {
	switch v := val.(type) {
	case KubeObject:
		return v.ToDict(), nil
	case *AttrDict:
		return v, nil
	case *starlark.Dict, *starlarkstruct.Struct:
		d, _, err := libkite.ValueToDict(v)
		return d, err
	case starlark.String:
		return parseYAML(string(v))
	default:
		return nil, fmt.Errorf("expected k8s object, dict, struct, or YAML string, got %s", val.Type())
	}
}

// parseManifest converts a Starlark value to a list of Unstructured objects.
// Handles: KubeObject, *AttrDict, *starlark.Dict, *starlarkstruct.Struct, YAML string (including multi-doc), *starlark.List.
func parseManifest(val starlark.Value) ([]*unstructured.Unstructured, error) {
	switch v := val.(type) {
	case KubeObject:
		dict := v.ToDict()
		obj, err := dictToUnstructured(dict)
		if err != nil {
			return nil, err
		}
		return []*unstructured.Unstructured{obj}, nil

	case *AttrDict, *starlark.Dict, *starlarkstruct.Struct:
		obj, err := dictToUnstructured(v)
		if err != nil {
			return nil, err
		}
		return []*unstructured.Unstructured{obj}, nil

	case starlark.String:
		return yamlToUnstructuredList(string(v))

	case *starlark.List:
		var result []*unstructured.Unstructured
		for i := 0; i < v.Len(); i++ {
			objs, err := parseManifest(v.Index(i))
			if err != nil {
				return nil, fmt.Errorf("list[%d]: %w", i, err)
			}
			result = append(result, objs...)
		}
		return result, nil

	default:
		return nil, fmt.Errorf("expected k8s object, dict, struct, YAML string, or list, got %s", val.Type())
	}
}

// toYAMLString converts a Starlark value (KubeObject, AttrDict, dict, struct, or list) to a YAML string.
func toYAMLString(val starlark.Value) (string, error) {
	switch v := val.(type) {
	case KubeObject:
		m, err := libkite.ValueToGo(v.ToDict())
		if err != nil {
			return "", err
		}
		return marshalYAML(m.(map[string]any))

	case *AttrDict, *starlark.Dict, *starlarkstruct.Struct:
		m, _, err := libkite.ValueToMap(v)
		if err != nil {
			return "", err
		}
		return marshalYAML(m)

	case *starlark.List:
		var buf bytes.Buffer
		for i := 0; i < v.Len(); i++ {
			if i > 0 {
				buf.WriteString("---\n")
			}
			s, err := toYAMLString(v.Index(i))
			if err != nil {
				return "", fmt.Errorf("list[%d]: %w", i, err)
			}
			buf.WriteString(s)
		}
		return buf.String(), nil

	default:
		return "", fmt.Errorf("expected k8s object, dict, or list, got %s", val.Type())
	}
}

func marshalYAML(m map[string]any) (string, error) {
	data, err := yaml.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("yaml marshal: %w", err)
	}
	return string(data), nil
}
