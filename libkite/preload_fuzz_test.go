package libkite

import (
	"os"
	"path/filepath"
	"testing"
)

// FuzzResolveStaticLoadClosure verifies that cyclic, malformed, or path-traversing
// load() statements terminate deterministically and never include files outside allowed roots.
func FuzzResolveStaticLoadClosure(f *testing.F) {
	f.Add(`load("./helper.star", "h")`, `h = 1`)
	f.Add(`load("./helper.star", "x")`, `load("./main.star", "y")`)
	f.Add(`load("../outside/secret.star", "s")`, `x = 2`)
	f.Add(`load("/etc/passwd", "p")`, `def f(): pass`)
	f.Add(`load("./mod", "m")`, `broken syntax (((`)
	f.Add("", "")

	f.Fuzz(func(t *testing.T, mainSrc, helperSrc string) {
		if len(mainSrc) > 16<<10 || len(helperSrc) > 16<<10 {
			return
		}

		root := t.TempDir()
		workDir := filepath.Join(root, "work")
		outsideDir := filepath.Join(root, "outside")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outsideDir, 0o755); err != nil {
			t.Fatal(err)
		}

		outsideSecret := filepath.Join(outsideDir, "secret.star")
		if err := os.WriteFile(outsideSecret, []byte("SECRET = 'leak'\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		mainPath := filepath.Join(workDir, "main.star")
		if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		helperPath := filepath.Join(workDir, "helper.star")
		if err := os.WriteFile(helperPath, []byte(helperSrc), 0o644); err != nil {
			t.Fatal(err)
		}

		closure, err := ResolveStaticLoadClosure(mainPath, workDir, nil)
		if err != nil {
			return
		}

		canonSecret := CanonicalizePath(outsideSecret)
		canonOutsideDir := CanonicalizePath(outsideDir)
		for p := range closure.Files {
			cp := CanonicalizePath(p)
			if cp == canonSecret || cp == canonOutsideDir {
				t.Fatalf("security invariant violated: preload loaded outside-root file %q", p)
			}
		}
		for _, p := range closure.ReadPaths {
			cp := CanonicalizePath(p)
			if cp == canonSecret || cp == canonOutsideDir {
				t.Fatalf("security invariant violated: preload exposed outside-root ReadPath %q", p)
			}
		}
	})
}

// FuzzParseModuleManifest verifies that mod.yaml parsing and sandbox manifest validation
// handle arbitrary YAML payloads without panicking.
func FuzzParseModuleManifest(f *testing.F) {
	f.Add([]byte("namespace: acme\nname: deployer\nversion: 0.1.0\nsandbox:\n  network: host\n  paths:\n    read: ['.']\n  exec:\n    allow: [kubectl]\n  max_memory: 256MB\n  timeout: 30s\n"))
	f.Add([]byte("name: bad\nsandbox:\n  network: bogus\n"))
	f.Add([]byte("name: bad\nsandbox:\n  unknown_field: true\n"))
	f.Add([]byte("sandbox:\n  env: []\n"))
	f.Add([]byte(":::invalid"))

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 32<<10 {
			return
		}
		m, err := ParseModuleManifest(data, "mod.yaml")
		if err != nil {
			return
		}
		if m.Name == "" {
			t.Fatalf("ParseModuleManifest returned manifest with empty Name")
		}
		if m.Sandbox != nil {
			_, _ = m.Sandbox.NetworkModeAndAllow()
			_, _ = m.Sandbox.parseManifestEnv()
		}
	})
}
