//go:build windows

package sandbox_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

type windowsLeaseRecord struct {
	ProfileName string   `json:"profile_name"`
	Paths       []string `json:"paths"`
}

// TestWindows_PostRunDACLAndLeaseCleanliness verifies that after a Windows sandbox
// execution completes, zero ephemeral AppContainer SID (S-1-15-2-...) ACEs remain on
// workspace paths and zero lease journal entries linger for that workspace.
func TestWindows_PostRunDACLAndLeaseCleanliness(t *testing.T) {
	if os.Getenv("STARKITE_SANDBOX_INTEGRATION") != "1" {
		t.Skip("set STARKITE_SANDBOX_INTEGRATION=1 to run sandbox integration tests")
	}

	kite := buildKite(t)
	workDir := createNonHomeTempDir(t)

	script := `fs.write_text("./hygiene_out.txt", "clean-dacl-check")`
	if err := os.WriteFile(filepath.Join(workDir, "hygiene.star"), []byte(script), 0o644); err != nil {
		t.Fatalf("writing hygiene.star: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), perTestTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, kite, "run", "./hygiene.star", "--sandbox-path-read=.", "--sandbox-path-write=.")
	cmd.Dir = workDir
	out, err := cmd.CombinedOutput()
	t.Logf("kite run hygiene.star output:\n%s", out)
	if err != nil {
		if sandboxUnavailable(string(out)) {
			t.Skipf("host cannot start a sandbox; skipping: %s", out)
		}
		t.Fatalf("kite run hygiene.star failed: %v\nOutput: %s", err, out)
	}

	for _, targetPath := range []string{workDir, filepath.Join(workDir, "hygiene_out.txt")} {
		sd, sdErr := windows.GetNamedSecurityInfo(targetPath, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if sdErr != nil {
			t.Fatalf("GetNamedSecurityInfo(%s) failed: %v", targetPath, sdErr)
		}
		sddl := sd.String()
		if strings.Contains(sddl, "S-1-15-2-") {
			t.Errorf("leaked ephemeral AppContainer ACE in SDDL of %s: %s", targetPath, sddl)
		}
	}

	base := os.Getenv("USERPROFILE")
	if base == "" {
		base = os.Getenv("LOCALAPPDATA")
	}
	if base != "" {
		leaseFile := filepath.Join(base, ".starkite", "run", "windows-leases.json")
		data, readErr := os.ReadFile(leaseFile)
		if readErr == nil && len(data) > 0 {
			var leases []windowsLeaseRecord
			if jsonErr := json.Unmarshal(data, &leases); jsonErr != nil {
				t.Fatalf("unmarshaling %s: %v", leaseFile, jsonErr)
			}
			cleanWorkDir := strings.ToLower(filepath.Clean(workDir))
			for _, lease := range leases {
				for _, p := range lease.Paths {
					cleanP := strings.ToLower(filepath.Clean(p))
					if cleanP == cleanWorkDir || strings.HasPrefix(cleanP, cleanWorkDir+`\`) {
						t.Errorf("stale lease entry %q remained in %s referencing %q", lease.ProfileName, leaseFile, p)
					}
				}
			}
		} else if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			t.Fatalf("reading %s: %v", leaseFile, readErr)
		}
	}
}
