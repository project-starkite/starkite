package k8s

import (
	"testing"

	"gopkg.in/yaml.v3"
)

// FuzzParseAndValidateYAML exercises Kubernetes manifest YAML decoding, duplicate-key
// enforcement, unambiguous KYAML encoding, and built-in GVR shortcut resolution.
func FuzzParseAndValidateYAML(f *testing.F) {
	f.Add("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: demo\ndata:\n  enabled: \"true\"\n  port: \"8080\"\n", "deployments")
	f.Add("apiVersion: v1\nkind: Secret\nmetadata:\n  name: s\n---\napiVersion: v1\nkind: Service\nmetadata:\n  name: svc\n", "svc")
	f.Add("metadata:\n  name: a\n  name: b\n", "pods")
	f.Add("a: yes\nb: no\nc: \"0123\"\nd: \"null\"\n", "nonexistentkind")
	f.Add(":::invalid yaml:::", "")

	resolver := NewResolver(nil)

	f.Fuzz(func(t *testing.T, yamlStr, kindStr string) {
		if len(yamlStr) > 32<<10 {
			return
		}

		_, _ = parseYAML(yamlStr)
		_, _ = yamlToUnstructuredList(yamlStr)
		if m, err := extractMap(yamlStr); err == nil && m != nil {
			if encoded, err := encodeKYAML(m); err == nil {
				var roundTrip any
				if err := yaml.Unmarshal(encoded, &roundTrip); err != nil {
					t.Fatalf("encodeKYAML produced invalid YAML (%v):\n%s", err, encoded)
				}
			}
		}

		if gvr, _, err := resolver.Resolve(kindStr); err == nil {
			if gvr.Resource == "" {
				t.Fatalf("Resolver.Resolve(%q) returned empty Resource", kindStr)
			}
		}
	})
}
