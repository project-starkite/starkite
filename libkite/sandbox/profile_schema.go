package sandbox

import (
	"bytes"
	"errors"
	"fmt"
	"time"

	"gopkg.in/yaml.v3"
)

// UserConfigFile is the default location for user-defined sandbox
// profiles, relative to the user's home directory.
const UserConfigFile = ".starkite/config.yaml"

// errProfileNotFound reports that a named profile is not defined in any config file.
var errProfileNotFound = errors.New("sandbox: profile not found")

// SandboxConfig is the in-memory representation of the unified sandbox: section.
type SandboxConfig struct {
	Enabled  bool                   `yaml:"enabled"`
	Profiles map[string]ProfileBody `yaml:"-"`
}

// ProfileBody is the YAML schema of a capability profile definition.
type ProfileBody struct {
	Enabled          *bool           `yaml:"enabled,omitempty"`
	Base             string          `yaml:"base,omitempty"`
	Driver           string          `yaml:"driver,omitempty"`
	Image            string          `yaml:"image,omitempty"`
	Network          networkSpec     `yaml:"network,omitempty"`
	MaxMemory        string          `yaml:"max_memory,omitempty"`
	Timeout          string          `yaml:"timeout,omitempty"`
	Paths            PathsSpec       `yaml:"paths,omitempty"`
	Mounts           []mountSpec     `yaml:"mounts,omitempty"`
	Exec             ExecPolicySpec  `yaml:"exec,omitempty"`
	Calls            CallsPolicySpec `yaml:"calls,omitempty"`
	Env              envSpec         `yaml:"env,omitempty"`
	NoExec           *bool           `yaml:"no_exec,omitempty"`
	AllowedExecPaths []string        `yaml:"allowed_exec_paths,omitempty"`
}

// Validate checks that the profile body has valid network and limit specifications.
func (b *ProfileBody) Validate() error {
	_, _, err := b.validateAndParse()
	return err
}

func (b *ProfileBody) validateAndParse() (int64, time.Duration, error) {
	hasCapabilities := len(b.Paths.Read) > 0 || len(b.Paths.Write) > 0 ||
		len(b.Exec.Allow) > 0 || len(b.Exec.Deny) > 0 ||
		len(b.AllowedExecPaths) > 0 ||
		len(b.Calls.Allow) > 0 || len(b.Calls.Deny) > 0

	if (b.Enabled == nil || *b.Enabled) && b.Base == "" && b.Network.Mode == "" && len(b.Network.Allow) == 0 && len(b.Network.Deny) == 0 && !hasCapabilities {
		return 0, 0, fmt.Errorf("network mode is required")
	}
	if b.Network.Mode != "" {
		switch NetworkMode(b.Network.Mode) {
		case NetworkNone, NetworkHost, NetworkLoopback:
		default:
			return 0, 0, fmt.Errorf("unknown network mode %q (want %q, %q, or %q)",
				b.Network.Mode, NetworkNone, NetworkHost, NetworkLoopback)
		}
	}
	var maxMemMB int64
	if b.MaxMemory != "" {
		var err error
		maxMemMB, err = ParseMemoryMB(b.MaxMemory)
		if err != nil {
			return 0, 0, err
		}
	}
	var timeout time.Duration
	if b.Timeout != "" {
		var err error
		timeout, err = parseDuration(b.Timeout)
		if err != nil {
			return 0, 0, err
		}
	}
	return maxMemMB, timeout, nil
}

func isBuiltinProfile(name string) bool {
	switch name {
	case ProfileDenyAll, ProfileSandboxPath, ProfileSandboxExec, ProfileSandboxNet, ProfileUnconfined:
		return true
	default:
		return false
	}
}

type networkSpec struct {
	Mode  string   `yaml:"mode,omitempty"`
	Allow []string `yaml:"allow,omitempty"`
	Deny  []string `yaml:"deny,omitempty"`
}

func (ns *networkSpec) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		ns.Mode = node.Value
		return nil
	}
	type plain networkSpec
	var p plain
	if err := node.Decode(&p); err != nil {
		return err
	}
	*ns = networkSpec(p)
	if ns.Mode == "" && len(ns.Allow) > 0 {
		ns.Mode = string(NetworkHost)
	}
	return nil
}

type envSpec struct {
	Inherit bool
	Vars    map[string]*string
}

func (es *envSpec) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("env must be a mapping")
	}
	es.Vars = make(map[string]*string)
	for i := 0; i < len(node.Content); i += 2 {
		kNode := node.Content[i]
		vNode := node.Content[i+1]
		key := kNode.Value
		if key == "inherit" {
			if err := vNode.Decode(&es.Inherit); err != nil {
				return fmt.Errorf("env.inherit must be a boolean: %w", err)
			}
			continue
		}
		if vNode.Tag == "!!null" || (vNode.Kind == yaml.ScalarNode && vNode.Value == "" && vNode.Style == 0) {
			es.Vars[key] = nil
		} else {
			var val string
			if err := vNode.Decode(&val); err != nil {
				return fmt.Errorf("env.%s must be a string or empty: %w", key, err)
			}
			es.Vars[key] = &val
		}
	}
	return nil
}

// mountSpec is the YAML form of a single mount entry.
type mountSpec struct {
	Source      string `yaml:"source,omitempty"`
	Destination string `yaml:"destination"`
	Type        string `yaml:"type,omitempty"`
	Mode        string `yaml:"mode,omitempty"`
}

var (
	profileBodyFields = map[string]struct{}{
		"enabled":            {},
		"base":               {},
		"driver":             {},
		"image":              {},
		"network":            {},
		"max_memory":         {},
		"timeout":            {},
		"paths":              {},
		"mounts":             {},
		"exec":               {},
		"calls":              {},
		"env":                {},
		"no_exec":            {},
		"allowed_exec_paths": {},
	}
	networkSpecFields = map[string]struct{}{
		"mode":  {},
		"allow": {},
		"deny":  {},
	}
	pathsSpecFields = map[string]struct{}{
		"read":  {},
		"write": {},
	}
	mountSpecFields = map[string]struct{}{
		"source":      {},
		"destination": {},
		"type":        {},
		"mode":        {},
	}
	policySpecFields = map[string]struct{}{
		"allow": {},
		"deny":  {},
	}
)

const maxYAMLNodeDepth = 64

func derefYAMLNode(node *yaml.Node) (*yaml.Node, error) {
	for steps := 0; node != nil && node.Kind == yaml.AliasNode && node.Alias != nil; steps++ {
		if steps >= maxYAMLNodeDepth {
			return nil, fmt.Errorf("yaml alias depth exceeds maximum (%d)", maxYAMLNodeDepth)
		}
		node = node.Alias
	}
	return node, nil
}

func validateMappingKeys(node *yaml.Node, allowed map[string]struct{}, typeName string) error {
	return validateMappingKeysDepth(node, allowed, typeName, 0)
}

func validateMappingKeysDepth(node *yaml.Node, allowed map[string]struct{}, typeName string, depth int) error {
	if depth > maxYAMLNodeDepth {
		return fmt.Errorf("yaml nesting depth exceeds maximum (%d)", maxYAMLNodeDepth)
	}
	var err error
	node, err = derefYAMLNode(node)
	if err != nil {
		return err
	}
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(node.Content); i += 2 {
		kNode := node.Content[i]
		vNode := node.Content[i+1]
		if kNode.Tag == "!!merge" {
			target, err := derefYAMLNode(vNode)
			if err != nil {
				return err
			}
			if target != nil && target.Kind == yaml.SequenceNode {
				for _, elem := range target.Content {
					if err := validateMappingKeysDepth(elem, allowed, typeName, depth+1); err != nil {
						return err
					}
				}
			} else if err := validateMappingKeysDepth(target, allowed, typeName, depth+1); err != nil {
				return err
			}
			continue
		}
		if _, ok := allowed[kNode.Value]; !ok {
			return fmt.Errorf("yaml: unmarshal errors:\n  line %d: field %s not found in type %s", kNode.Line, kNode.Value, typeName)
		}
	}
	return nil
}

// validateProfileNode enforces KnownFields checks on an already-parsed profile
// YAML AST so DecodeConfigNode does not need to re-encode and re-parse nodes.
func validateProfileNode(node *yaml.Node) error {
	return validateProfileNodeDepth(node, 0)
}

func validateProfileNodeDepth(node *yaml.Node, depth int) error {
	if depth > maxYAMLNodeDepth {
		return fmt.Errorf("yaml nesting depth exceeds maximum (%d)", maxYAMLNodeDepth)
	}
	var err error
	node, err = derefYAMLNode(node)
	if err != nil {
		return err
	}
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	if err := validateMappingKeysDepth(node, profileBodyFields, "sandbox.ProfileBody", depth); err != nil {
		return err
	}
	for i := 0; i < len(node.Content); i += 2 {
		kNode := node.Content[i]
		vNode, err := derefYAMLNode(node.Content[i+1])
		if err != nil {
			return err
		}
		if kNode.Tag == "!!merge" {
			if vNode != nil && vNode.Kind == yaml.SequenceNode {
				for _, elem := range vNode.Content {
					if err := validateProfileNodeDepth(elem, depth+1); err != nil {
						return err
					}
				}
			} else if err := validateProfileNodeDepth(vNode, depth+1); err != nil {
				return err
			}
			continue
		}
		switch kNode.Value {
		case "network":
			if vNode != nil && vNode.Kind == yaml.MappingNode {
				if err := validateMappingKeysDepth(vNode, networkSpecFields, "sandbox.networkSpec", depth+1); err != nil {
					return err
				}
			}
		case "paths":
			if err := validateMappingKeysDepth(vNode, pathsSpecFields, "sandbox.PathsSpec", depth+1); err != nil {
				return err
			}
		case "mounts":
			if vNode != nil && vNode.Kind == yaml.SequenceNode {
				for _, elem := range vNode.Content {
					if err := validateMappingKeysDepth(elem, mountSpecFields, "sandbox.mountSpec", depth+1); err != nil {
						return err
					}
				}
			}
		case "exec":
			if err := validateMappingKeysDepth(vNode, policySpecFields, "sandbox.ExecPolicySpec", depth+1); err != nil {
				return err
			}
		case "calls":
			if err := validateMappingKeysDepth(vNode, policySpecFields, "sandbox.CallsPolicySpec", depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func decodeProfileBodyNode(name string, node *yaml.Node) (ProfileBody, error) {
	var body ProfileBody
	resolved, err := derefYAMLNode(node)
	if err != nil {
		return ProfileBody{}, fmt.Errorf("sandbox profile %q: %w", name, err)
	}
	if resolved != nil && resolved.Kind == yaml.ScalarNode {
		body.Base = resolved.Value
		return body, nil
	}
	if err := validateProfileNode(node); err != nil {
		return ProfileBody{}, fmt.Errorf("sandbox profile %q: %w", name, err)
	}
	if err := node.Decode(&body); err != nil {
		return ProfileBody{}, fmt.Errorf("sandbox profile %q: %w", name, err)
	}
	return body, nil
}

// DecodeConfigNode decodes the YAML node of a "sandbox:" section into SandboxConfig.
func DecodeConfigNode(node *yaml.Node) (*SandboxConfig, error) {
	if node == nil || node.Kind == 0 {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("sandbox section must be a mapping")
	}
	cfg := &SandboxConfig{
		Enabled:  true,
		Profiles: make(map[string]ProfileBody),
	}
	for i := 0; i < len(node.Content); i += 2 {
		kNode := node.Content[i]
		vNode := node.Content[i+1]
		key := kNode.Value
		if key == "enabled" {
			if err := vNode.Decode(&cfg.Enabled); err != nil {
				return nil, fmt.Errorf("sandbox.enabled must be a boolean: %w", err)
			}
			continue
		}
		if key == "profiles" {
			if vNode.Kind == yaml.ScalarNode && vNode.Tag == "!!null" {
				continue
			}
			if vNode.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("sandbox.profiles must be a mapping")
			}
			for j := 0; j < len(vNode.Content); j += 2 {
				pkNode := vNode.Content[j]
				pvNode := vNode.Content[j+1]
				pKey := pkNode.Value
				pBody, err := decodeProfileBodyNode(pKey, pvNode)
				if err != nil {
					return nil, err
				}
				cfg.Profiles[pKey] = pBody
			}
			continue
		}
		body, err := decodeProfileBodyNode(key, vNode)
		if err != nil {
			return nil, err
		}
		cfg.Profiles[key] = body
	}
	return cfg, nil
}

func decodeProfileYAML(name string, data []byte, origin string) (Profile, error) {
	var body ProfileBody
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&body); err != nil {
		return Profile{}, fmt.Errorf("sandbox: profile %q: %w", name, errWithOrigin(err, origin))
	}
	return profileFromBody(name, body, origin)
}

func decodeProfile(name string, data []byte, origin string) (Profile, error) {
	return decodeProfileYAML(name, data, origin)
}
