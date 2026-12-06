package sandbox

import (
	"path/filepath"
	"strings"
	"testing"
)

// FuzzDecodeMountAndExpandPath exercises mount parsing, path expansion, memory limit
// parsing, and ExecutionSpec validation across arbitrary Unix and Windows inputs.
func FuzzDecodeMountAndExpandPath(f *testing.F) {
	f.Add("tmpfs:/tmp/work:rw", "/workspace", "/home/alice", "/workspace/in", "/app/in", "bind", "ro", "512MB")
	f.Add(`C:\src\app:D:\dst\app:rw`, `C:\work`, `C:\Users\alice`, "./rel", "../dst", "tmpfs", "rw", "2GiB")
	f.Add("tmpfs:relpath:rw", "", "", "", "", "badtype", "badmode", "-10MB")
	f.Add("/src\"bad:/dst:ro", "/tmp", "/home/bob", "/src\x00x", "/dst\nx", "bind", "", "9223372036854775807GB")
	f.Add("$HOME/docs:~/out:ro", "/work", "/home/alice", "$CWD/sub", "/mnt/sub", "", "rw", "1K")
	f.Add("a:b:c:d:e", ".", "~", "", "/", "bind", "ro", "0")

	f.Fuzz(func(t *testing.T, specStr, cwd, home, src, dst, mtype, mode, memStr string) {
		_, _ = SplitMountTokens(specStr)
		_ = expandPath(src, cwd, home)
		_, _ = ParseMemoryMB(memStr)

		if m, err := ParseMountFlag(specStr, cwd, home); err == nil {
			if m.Destination == "" || !isMountAbs(m.Destination) {
				t.Fatalf("ParseMountFlag(%q) returned invalid destination %q", specStr, m.Destination)
			}
			if m.Type == MountBind && (m.Source == "" || !isMountAbs(m.Source)) {
				t.Fatalf("ParseMountFlag(%q) returned invalid bind source %q", specStr, m.Source)
			}
			if m.Mode != MountRO && m.Mode != MountRW {
				t.Fatalf("ParseMountFlag(%q) returned invalid mode %q", specStr, m.Mode)
			}
		}

		dec, decErr := decodeMount(mountSpec{
			Source:      src,
			Destination: dst,
			Type:        mtype,
			Mode:        mode,
		}, cwd, home)
		if decErr == nil {
			if dec.Destination == "" || !isContainerAbs(dec.Destination) {
				t.Fatalf("decodeMount accepted invalid destination %q", dec.Destination)
			}
			if dec.Type == MountBind && (dec.Source == "" || !isHostAbs(dec.Source)) {
				t.Fatalf("decodeMount accepted invalid bind source %q", dec.Source)
			}
			if dec.Type != MountBind && dec.Type != MountTmpfs {
				t.Fatalf("decodeMount returned invalid type %q", dec.Type)
			}
			if dec.Mode != MountRO && dec.Mode != MountRW {
				t.Fatalf("decodeMount returned invalid mode %q", dec.Mode)
			}
		} else {
			if dec.Type == MountTmpfs && src != "" {
				t.Fatalf("unexpected partial state on error")
			}
		}

		// Mirror ParseMountFlag relative/drive invariants for ExecutionSpec validation.
		spec := &ExecutionSpec{
			Command:          []string{"kite", src},
			Cwd:              cwd,
			ScriptFile:       dst,
			Image:            mtype,
			Runtime:          mode,
			Env:              []string{"K=" + memStr},
			NetworkAllow:     []string{src},
			NetworkDeny:      []string{dst},
			AllowedExecPaths: []string{src},
			Mounts: []Mount{
				{
					Source:      src,
					Destination: dst,
					Type:        MountBind,
					Mode:        MountRW,
				},
			},
		}
		if err := spec.Validate(); err == nil {
			if containsUnsafeSpecChars(cwd) || containsUnsafeSpecChars(dst) || containsUnsafeSpecChars(src) {
				t.Fatalf("ExecutionSpec.Validate accepted unsafe control/quote chars")
			}
			if strings.HasPrefix(strings.TrimSpace(mtype), "-") || strings.HasPrefix(strings.TrimSpace(mode), "-") {
				t.Fatalf("ExecutionSpec.Validate accepted leading '-' container token")
			}
			if !isHostAbs(filepath.Clean(src)) && !isHostAbs(src) {
				t.Fatalf("ExecutionSpec.Validate accepted non-absolute allowed_exec_path %q", src)
			}
		}
	})
}
