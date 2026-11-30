// SPDX-License-Identifier: Apache-2.0

package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

func checkHelperSource(executable string) error {
	if err := checkInstallDirectory(filepath.Dir(executable)); err != nil {
		return err
	}
	return checkProtectedPath(helperPath(executable), false, nil)
}

// StagingDirectory chooses user-local storage with an inheritable private DACL.
// The wallet's roaming data directory may reside on a network share.
func StagingDirectory(_ string) (string, error) {
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(local, "BitBoxApp-Updates")
	if err := checkInstallVolume(dir); err != nil {
		return "", err
	}
	tokenUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	user := tokenUser.User.Sid
	if err := checkAncestors(filepath.Dir(local), user); err != nil {
		return "", err
	}
	// LocalAppData must also prevent others from pre-creating our staging root.
	if err := checkProtectedPath(local, false, user); err != nil {
		return "", err
	}
	return dir, ensurePrivateStaging(dir, user)
}

func ensurePrivateStaging(dir string, user *windows.SID) error {
	return ensureStagingPermissions(dir, fmt.Sprintf("O:%sD:P(A;OICI;FA;;;%s)(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)", user, user))
}

func ensureStagingPermissions(dir, sddl string) error {
	want, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	if err := createProtectedDirectory(dir, want); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Sys().(*syscall.Win32FileAttributeData).FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errors.New("invalid Windows update staging directory")
	}
	got, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	// Ignore auto-inheritance bookkeeping when comparing the owner, protection and every ACE.
	if err := got.SetControl(windows.SE_DACL_AUTO_INHERITED|windows.SE_DACL_AUTO_INHERIT_REQ, 0); err != nil {
		return err
	}
	if expected := want.String(); expected == "" || got.String() != expected {
		return errors.New("Windows update staging must have the private update permissions")
	}
	return nil
}
