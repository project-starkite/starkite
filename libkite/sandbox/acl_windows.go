//go:build windows

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modAdvapi32   = windows.NewLazySystemDLL("advapi32.dll")
	procDeleteAce = modAdvapi32.NewProc("DeleteAce")
)

func deleteAce(acl *windows.ACL, aceIndex uint32) error {
	r1, _, e1 := procDeleteAce.Call(uintptr(unsafe.Pointer(acl)), uintptr(aceIndex))
	if r1 == 0 {
		if e1 != nil && e1 != windows.ERROR_SUCCESS {
			return e1
		}
		return windows.ERROR_GEN_FAILURE
	}
	return nil
}

const (
	// Standard Windows NTFS access masks for sandboxed paths.
	readOnlyAccessMask    = windows.FILE_GENERIC_READ
	readWriteAccessMask   = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE | windows.DELETE
	execAccessMask        = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE
	denyExecAccessMask    = windows.FILE_EXECUTE
	traverseDirAccessMask = windows.FILE_LIST_DIRECTORY | windows.FILE_TRAVERSE | windows.FILE_READ_ATTRIBUTES | windows.READ_CONTROL | windows.SYNCHRONIZE
)

// grantPathAccess adds an ACCESS_ALLOWED_ACE for sid to the DACL of the target path.
// When the path is a directory, inheritance flags (OBJECT_INHERIT_ACE | CONTAINER_INHERIT_ACE)
// are applied so child files and subdirectories inherit the grant.
func grantPathAccess(path string, sid *windows.SID, accessMask windows.ACCESS_MASK) error {
	return modifyPathDacl(path, sid, accessMask, windows.GRANT_ACCESS)
}

// grantDirTraverse adds a non-inheriting directory traverse ACE for sid so the directory
// can serve as the process working directory without exposing sibling files inside it.
func grantDirTraverse(path string, sid *windows.SID) error {
	return modifyPathDaclWithInheritance(path, sid, traverseDirAccessMask, windows.GRANT_ACCESS, windows.NO_INHERITANCE)
}

// denyPathAccess adds an explicit ACCESS_DENIED_ACE for sid to the DACL of the target path.
func denyPathAccess(path string, sid *windows.SID, accessMask windows.ACCESS_MASK) error {
	return modifyPathDacl(path, sid, accessMask, windows.DENY_ACCESS)
}

// setScratchDirDacl configures a scratch directory with read/write access and an explicit
// W^X FILE_EXECUTE denial in a single Win32 ACL transaction.
func setScratchDirDacl(path string, sid *windows.SID) error {
	if sid == nil || path == "" {
		return nil
	}
	cleanPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		cleanPath = filepath.Clean(path)
	}

	inheritance := uint32(windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE)
	trustee := windows.TRUSTEE{
		TrusteeForm:  windows.TRUSTEE_IS_SID,
		TrusteeType:  windows.TRUSTEE_IS_USER,
		TrusteeValue: windows.TrusteeValueFromSID(sid),
	}

	entries := [2]windows.EXPLICIT_ACCESS{
		{
			AccessPermissions: readWriteAccessMask,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       inheritance,
			Trustee:           trustee,
		},
		{
			AccessPermissions: denyExecAccessMask,
			AccessMode:        windows.DENY_ACCESS,
			Inheritance:       inheritance,
			Trustee:           trustee,
		},
	}

	return applyExplicitEntries(cleanPath, entries[:])
}

// revokePathAccess removes all explicit (ALLOW and DENY) ACEs for sid from the DACL
// of the target path. Unlike Win32 SetEntriesInAclW(REVOKE_ACCESS), which only removes
// ACCESS_ALLOWED_ACE entries, direct DeleteAce traversal strips ACCESS_DENIED_ACE
// entries (such as W^X deny-execute locks) as well.
func revokePathAccess(path string, sid *windows.SID) error {
	if sid == nil || path == "" {
		return nil
	}

	cleanPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		cleanPath = filepath.Clean(path)
	}

	if _, err := os.Stat(cleanPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}

	sd, err := windows.GetNamedSecurityInfo(
		cleanPath,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return fmt.Errorf("sandbox: GetNamedSecurityInfo(%s): %w", cleanPath, err)
	}
	if sd == nil {
		return nil
	}
	defer runtime.KeepAlive(sd)

	dacl, _, err := sd.DACL()
	if err != nil {
		if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
			return nil
		}
		return fmt.Errorf("sandbox: get DACL (%s): %w", cleanPath, err)
	}
	if dacl == nil {
		return nil
	}

	removed := false
	for i := int(dacl.AceCount) - 1; i >= 0; i-- {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(i), &ace); err != nil {
			return fmt.Errorf("sandbox: GetAce(%s, %d): %w", cleanPath, i, err)
		}
		if ace == nil || (ace.Header.AceFlags&windows.INHERITED_ACE) != 0 {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE && ace.Header.AceType != windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		// ACCESS_ALLOWED_ACE and ACCESS_DENIED_ACE share identical Header/Mask/SidStart layout.
		aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !aceSID.Equals(sid) {
			continue
		}
		if err := deleteAce(dacl, uint32(i)); err != nil {
			return fmt.Errorf("sandbox: DeleteAce(%s, %d): %w", cleanPath, i, err)
		}
		removed = true
	}

	if !removed {
		return nil
	}

	if err := windows.SetNamedSecurityInfo(
		cleanPath,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	); err != nil {
		return fmt.Errorf("sandbox: SetNamedSecurityInfo(%s): %w", cleanPath, err)
	}

	return nil
}

func modifyPathDacl(path string, sid *windows.SID, accessMask windows.ACCESS_MASK, mode windows.ACCESS_MODE) error {
	if sid == nil || path == "" {
		return nil
	}

	cleanPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		cleanPath = filepath.Clean(path)
	}

	fi, err := os.Stat(cleanPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}

	var inheritance uint32 = windows.NO_INHERITANCE
	if fi.IsDir() && mode != windows.REVOKE_ACCESS {
		inheritance = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	}

	return modifyCleanedPathDacl(cleanPath, sid, accessMask, mode, inheritance)
}

func modifyPathDaclWithInheritance(path string, sid *windows.SID, accessMask windows.ACCESS_MASK, mode windows.ACCESS_MODE, inheritance uint32) error {
	if sid == nil || path == "" {
		return nil
	}

	cleanPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		cleanPath = filepath.Clean(path)
	}

	if _, err := os.Stat(cleanPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}

	return modifyCleanedPathDacl(cleanPath, sid, accessMask, mode, inheritance)
}

func modifyCleanedPathDacl(cleanPath string, sid *windows.SID, accessMask windows.ACCESS_MASK, mode windows.ACCESS_MODE, inheritance uint32) error {
	ea := [1]windows.EXPLICIT_ACCESS{
		{
			AccessPermissions: accessMask,
			AccessMode:        mode,
			Inheritance:       inheritance,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_USER,
				TrusteeValue: windows.TrusteeValueFromSID(sid),
			},
		},
	}
	return applyExplicitEntries(cleanPath, ea[:])
}

func applyExplicitEntries(cleanPath string, entries []windows.EXPLICIT_ACCESS) error {
	if len(entries) == 0 {
		return nil
	}

	sd, err := windows.GetNamedSecurityInfo(
		cleanPath,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return fmt.Errorf("sandbox: GetNamedSecurityInfo(%s): %w", cleanPath, err)
	}

	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("sandbox: get DACL (%s): %w", cleanPath, err)
	}

	newDacl, err := windows.ACLFromEntries(entries, dacl)
	if err != nil {
		return fmt.Errorf("sandbox: ACLFromEntries(%s): %w", cleanPath, err)
	}

	err = windows.SetNamedSecurityInfo(
		cleanPath,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
		nil,
		nil,
		newDacl,
		nil,
	)
	if err != nil {
		return fmt.Errorf("sandbox: SetNamedSecurityInfo(%s): %w", cleanPath, err)
	}

	return nil
}
