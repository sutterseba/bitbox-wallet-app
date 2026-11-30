// SPDX-License-Identifier: Apache-2.0

package install

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func createProtectedDirectory(path string, sd *windows.SECURITY_DESCRIPTOR) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	return windows.CreateDirectory(name, &sa)
}

// Downloads and native installations must reside on a fixed local drive.
func checkInstallVolume(dir string) error {
	volume := filepath.VolumeName(dir)
	if len(volume) != 2 || volume[1] != ':' || !filepath.IsAbs(dir) || dir != filepath.Clean(dir) ||
		!filepath.IsLocal(dir[3:]) || strings.Contains(dir[2:], ":") {
		return errors.New("invalid install directory")
	}
	root, err := windows.UTF16PtrFromString(volume + `\`)
	if err != nil {
		return err
	}
	if windows.GetDriveType(root) != windows.DRIVE_FIXED {
		return errors.New("the installation must be on a local fixed disk")
	}
	return nil
}

// Ancestors may allow other users to create siblings. Only administrators may
// create entries in the install directory, replace components of its path, or
// change security on the files the broker trusts.
func checkInstallDirectory(dir string) error {
	// NSIS records the destination of every broker-equipped release in the 32-bit view.
	subkey, _ := windows.UTF16PtrFromString(`SOFTWARE\BitBoxApp`)
	var key windows.Handle
	if err := windows.RegOpenKeyEx(windows.HKEY_LOCAL_MACHINE, subkey, 0, windows.KEY_QUERY_VALUE|windows.KEY_WOW64_32KEY, &key); err != nil {
		return err
	}
	defer func() { _ = windows.RegCloseKey(key) }()
	name, _ := windows.UTF16PtrFromString("Path")
	var path [windows.MAX_LONG_PATH]uint16
	size := uint32(len(path) * 2)
	var kind uint32
	if err := windows.RegQueryValueEx(key, name, nil, &kind, (*byte)(unsafe.Pointer(&path[0])), &size); err != nil {
		return err
	}
	if kind != windows.REG_SZ || !strings.EqualFold(windows.UTF16ToString(path[:size/2]), dir) {
		return errors.New("updates require the registered BitBoxApp installation")
	}
	if err := checkInstallVolume(dir); err != nil {
		return err
	}
	if err := checkAncestors(filepath.Dir(dir), nil); err != nil {
		return err
	}
	return checkProtectedPath(dir, false, nil)
}

// The signed installer writes into the existing tree with elevation.
func checkInstallationTree(dir string) error {
	return filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		if strings.EqualFold(path, filepath.Join(dir, brokerStaging)) && entry.IsDir() {
			return filepath.SkipDir // reserved from the NSIS payload and validated by the broker
		}
		if strings.EqualFold(path, filepath.Join(dir, walletLockName)) {
			return nil // the broker checks this reserved file before locking it
		}
		if err := checkProtectedPath(path, false, nil); err != nil || entry.IsDir() {
			return err
		}
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return err
		}
		handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err != nil {
			return err
		}
		defer func() { _ = windows.CloseHandle(handle) }()
		var file windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(handle, &file); err != nil {
			return err
		}
		if file.NumberOfLinks != 1 {
			return fmt.Errorf("unexpected hard link in the installation: %s", path)
		}
		return nil
	})
}

// Validate from the volume root down, so another account cannot replace a
// directory between checking its permissions and opening its child.
func checkAncestors(path string, user *windows.SID) error {
	if parent := filepath.Dir(path); parent != path {
		if err := checkAncestors(parent, user); err != nil {
			return err
		}
	}
	return checkProtectedPath(path, true, user)
}

func checkProtectedPath(path string, ancestor bool, user *windows.SID) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attributes, err := windows.GetFileAttributes(name)
	if err != nil {
		return err
	}
	if attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("reparse point in protected update path: %s", path)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	if err := checkUpdatePermissions(sd, ancestor, user); err != nil {
		return fmt.Errorf("unsafe update path %s: %w", path, err)
	}
	return nil
}

func trustedUpdatePrincipal(sid, user *windows.SID) bool {
	const trustedInstaller = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
	return sid != nil && (sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) ||
		sid.IsWellKnown(windows.WinLocalSystemSid) || sid.String() == trustedInstaller || (user != nil && sid.Equals(user)))
}

func checkUpdatePermissions(sd *windows.SECURITY_DESCRIPTOR, ancestor bool, user *windows.SID) error {
	owner, _, err := sd.Owner()
	if err != nil || !trustedUpdatePrincipal(owner, user) {
		return errors.New("owner can change update permissions")
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return errors.New("missing update permissions")
	}
	const deleteChild = 0x40
	unsafeAccess := windows.ACCESS_MASK(windows.GENERIC_ALL | windows.GENERIC_WRITE | windows.WRITE_DAC | windows.WRITE_OWNER |
		windows.DELETE | deleteChild | windows.FILE_WRITE_ATTRIBUTES | windows.FILE_WRITE_EA)
	if !ancestor {
		unsafeAccess |= windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA
	}
	for i := uint16(0); i < dacl.AceCount; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(i), &ace); err != nil {
			return err
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return errors.New("unsupported update permissions")
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		// Only trusted creators can add payload entries. An ancestor's
		// inherit-only rules are checked on the actual child in our path.
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 && (ancestor || sid.IsWellKnown(windows.WinCreatorOwnerSid)) {
			continue
		}
		if ace.Mask&unsafeAccess != 0 && !trustedUpdatePrincipal(sid, user) {
			return errors.New("a non-administrator can modify the update path")
		}
	}
	return nil
}
