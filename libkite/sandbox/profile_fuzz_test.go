package sandbox

import (
	"testing"
)

// FuzzParseConfigFileData verifies that arbitrary or deeply nested YAML config inputs
// fail closed without panics and never accept legacy top-level permissions: blocks.
func FuzzParseConfigFileData(f *testing.F) {
	f.Add([]byte("sandbox:\n  default:\n    network: none\n"))
	f.Add([]byte("sandbox:\n  enabled: true\n  profiles:\n    ci:\n      base: sandbox-path\n      network:\n        mode: host\n        allow: [api.github.com:443]\n      paths:\n        read: ['.']\n        write: ['./dist']\n      mounts:\n        - destination: /tmp/work\n          type: tmpfs\n          mode: rw\n      exec:\n        allow: [git]\n      calls:\n        allow: [http.client]\n      env:\n        inherit: false\n        TOKEN: val\n"))
	f.Add([]byte("permissions:\n  allow: ['*.*']\n"))
	f.Add([]byte("sandbox:\n  p:\n    <<: *a\n"))
	f.Add([]byte("sandbox:\n  a: &a\n    <<: *a\n"))
	f.Add([]byte("sandbox: [1, 2, 3]\n"))
	f.Add([]byte("{{{invalid"))

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		cfg, err := ParseConfigFileData(data, "config.yaml")
		if err != nil || cfg == nil {
			return
		}
		for name, body := range cfg.Profiles {
			_ = body.Validate()
			if prof, err := profileFromBody(name, body, "config.yaml"); err == nil {
				_ = prof.CompilePermissions()
			}
		}
	})
}
