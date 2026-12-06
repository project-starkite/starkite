package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/project-starkite/starkite/basekite/varstore"
	"github.com/project-starkite/starkite/cloudkite/loader"
	"github.com/project-starkite/starkite/libkite"
	"go.starlark.net/starlark"
)

func TestParseRule(t *testing.T) {
	ruleStr := "group=apps version=v1 resource=deployments operations=CREATE,UPDATE"
	rule, err := parseRule(ruleStr)
	if err != nil {
		t.Fatalf("parseRule error: %v", err)
	}

	apiGroups, ok := rule["apiGroups"].([]string)
	if !ok || len(apiGroups) != 1 || apiGroups[0] != "apps" {
		t.Fatalf("apiGroups = %v, want ['apps']", rule["apiGroups"])
	}

	apiVersions, ok := rule["apiVersions"].([]string)
	if !ok || len(apiVersions) != 1 || apiVersions[0] != "v1" {
		t.Fatalf("apiVersions = %v, want ['v1']", rule["apiVersions"])
	}

	resources, ok := rule["resources"].([]string)
	if !ok || len(resources) != 1 || resources[0] != "deployments" {
		t.Fatalf("resources = %v, want ['deployments']", rule["resources"])
	}

	ops, ok := rule["operations"].([]string)
	if !ok || len(ops) != 2 || ops[0] != "CREATE" || ops[1] != "UPDATE" {
		t.Fatalf("operations = %v, want ['CREATE', 'UPDATE']", rule["operations"])
	}

	// Invalid format
	if _, err := parseRule("invalid_rule"); err == nil {
		t.Fatal("expected error for invalid rule syntax")
	}

	// Unknown key
	if _, err := parseRule("foo=bar"); err == nil {
		t.Fatal("expected error for unknown rule key")
	}
}

func TestWriteDockerfile(t *testing.T) {
	dir := t.TempDir()
	dockerfilePath := filepath.Join(dir, "Dockerfile")

	genController = "controllers/reconciler.star"
	genResource = "crds/my_crd.star"
	defer func() {
		genController = ""
		genResource = ""
	}()

	err := writeDockerfile(dockerfilePath)
	if err != nil {
		t.Fatalf("writeDockerfile failed: %v", err)
	}

	data, err := os.ReadFile(dockerfilePath)
	if err != nil {
		t.Fatalf("read Dockerfile failed: %v", err)
	}

	content := string(data)
	if !strings.Contains(content, `COPY ["controllers/reconciler.star","/app/reconciler.star"]`) {
		t.Fatalf("Dockerfile missing expected controller EXEC COPY: %s", content)
	}
	if !strings.Contains(content, `COPY ["crds/my_crd.star","/app/my_crd.star"]`) {
		t.Fatalf("Dockerfile missing expected resource EXEC COPY: %s", content)
	}
	if !strings.Contains(content, `CMD ["run","/app/reconciler.star"]`) {
		t.Fatalf("Dockerfile missing expected EXEC CMD: %s", content)
	}

	// Reject paths with newline
	genController = "foo\nbar"
	if err := writeDockerfile(dockerfilePath); err == nil {
		t.Fatal("expected writeDockerfile to reject newline in controller path")
	}
}

func TestGenScriptsExecuteEntrypointAndOutputClean(t *testing.T) {
	runTemplate := func(name, source string, kv map[string]string) string {
		t.Helper()
		vars := varstore.New()
		for k, v := range kv {
			vars.Set(k, v)
		}
		var out strings.Builder
		reg := loader.NewCloudRegistry(&libkite.ModuleConfig{VarStore: vars})
		rt, err := libkite.New(&libkite.Config{
			Registry:    reg,
			VarStore:    vars,
			ScriptPath:  name,
			EntryPoint:  "main",
			Permissions: libkite.DenyAllPermissions(),
			Print: func(_ *starlark.Thread, msg string) {
				out.WriteString(msg)
				out.WriteByte('\n')
			},
		})
		if err != nil {
			t.Fatalf("libkite.New(%s): %v", name, err)
		}
		defer rt.Close()
		if err := rt.Execute(t.Context(), source); err != nil {
			t.Fatalf("Execute(%s): %v", name, err)
		}
		return out.String()
	}

	ctrlScript := runTemplate("controller-script", defaultGeneratorScript, map[string]string{
		"controller_script": "nested/dir/my_ctrl.star",
		"image":             "example.com/ctrl:v1",
		"namespace":         "ops",
		"replicas":          "2",
		"output_format":     "script",
	})
	for _, bad := range []string{"%!(EXTRA", "kite-cloud"} {
		if strings.Contains(ctrlScript, bad) {
			t.Fatalf("controller script contains %q:\n%s", bad, ctrlScript)
		}
	}
	if !strings.Contains(ctrlScript, "name=\"my-ctrl\"") {
		t.Fatalf("expected controller resource name derived from basename 'my-ctrl':\n%s", ctrlScript)
	}

	whYAML := runTemplate("webhook-yaml", defaultWebhookGeneratorScript, map[string]string{
		"webhook_script": "nested/dir/webhook.star",
		"webhook_name":   "guard",
		"image":          "example.com/wh:v1",
		"namespace":      "ops",
		"rules_json":     `[{"apiGroups":["apps"],"apiVersions":["v1"],"resources":["deployments"],"operations":["CREATE"]}]`,
		"output_format":  "yaml",
	})
	if strings.Contains(whYAML, "kite-cloud") {
		t.Fatalf("webhook YAML contains kite-cloud:\n%s", whYAML)
	}
	if !strings.Contains(whYAML, `args: ["run", "/app/webhook.star"]`) {
		t.Fatalf("webhook YAML missing args/basename:\n%s", whYAML)
	}
	if !strings.Contains(whYAML, "path: /healthz") || !strings.Contains(whYAML, "scheme: HTTPS") {
		t.Fatalf("webhook YAML missing HTTPS /healthz probes:\n%s", whYAML)
	}

	whScript := runTemplate("webhook-script", defaultWebhookGeneratorScript, map[string]string{
		"webhook_script": "nested/dir/webhook.star",
		"webhook_name":   "guard",
		"image":          "example.com/wh:v1",
		"namespace":      "ops",
		"rules_json":     `[]`,
		"output_format":  "script",
	})
	for _, bad := range []string{"%!(EXTRA", "kite-cloud"} {
		if strings.Contains(whScript, bad) {
			t.Fatalf("webhook script contains %q:\n%s", bad, whScript)
		}
	}
	if !strings.Contains(whScript, `"args": ["run", "/app/webhook.star"]`) {
		t.Fatalf("webhook script missing args/basename:\n%s", whScript)
	}
	if !strings.Contains(whScript, `"path": "/healthz"`) || !strings.Contains(whScript, `"scheme": "HTTPS"`) {
		t.Fatalf("webhook script missing HTTPS /healthz probes:\n%s", whScript)
	}
}
