// SPDX-License-Identifier: Apache-2.0

package install

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// The protected copy stays independent of the download, and the broker rejects linked paths.
func TestCopyWindowsInstaller(t *testing.T) {
	dir := t.TempDir()
	const name = "BitBox-1.2.3-win64-installer.exe"
	source := filepath.Join(dir, name)
	target := filepath.Join(dir, "setup.exe")
	require.NoError(t, os.WriteFile(source, []byte("original"), 0600))
	require.NoError(t, copyWindowsInstaller(source, "1.2.3", target))
	require.NoError(t, os.WriteFile(source, []byte("replacement"), 0600))
	b, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "original", string(b))

	t.Run("directory link", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(dir, link); err != nil {
			t.Skipf("creating directory symlink: %v", err)
		}
		require.Error(t, copyWindowsInstaller(filepath.Join(link, name), "1.2.3", filepath.Join(dir, "other.exe")))
	})
}

// Setup and the broker use the same exit codes for success, preflight failures and repair.
func TestUpdateExitError(t *testing.T) {
	require.NoError(t, updateExitError(0))
	preflight := updateExitError(brokerPreflightFailed)
	require.Error(t, preflight)
	require.NotErrorIs(t, preflight, errInstallationMayBePartial)
	require.ErrorIs(t, updateExitError(installerWalletRunning), errWalletRunning)
	require.ErrorIs(t, updateExitError(0xc0000005), errInstallationMayBePartial)
}

// Wallet-created staging can be reopened. An existing directory with inherited permissions is rejected.
func TestStagingPermissions(t *testing.T) {
	token, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	root := t.TempDir()
	dir := filepath.Join(root, "updates")
	require.NoError(t, ensurePrivateStaging(dir, token.User.Sid))
	require.NoError(t, ensurePrivateStaging(dir, token.User.Sid))
	require.Error(t, ensurePrivateStaging(root, token.User.Sid))
}

// A writable receipt, broker, install directory or replaceable ancestor cannot
// establish a trust boundary, even when the path lies under Program Files.
func TestUpdatePermissions(t *testing.T) {
	for _, tc := range []struct {
		name     string
		sddl     string
		ancestor bool
		allowed  bool
	}{
		{"protected", "O:BAD:P(A;;FA;;;BA)(A;;FRFX;;;BU)", false, true},
		{"user owns file", "O:BUD:P(A;;FRFX;;;BU)", false, false},
		{"user may write file", "O:BAD:P(A;;FW;;;BU)", false, false},
		{"parent may delete child", "O:BAD:P(A;;0x40;;;BU)", true, false},
		{"parent permits siblings", "O:BAD:P(A;;0x4;;;BU)", true, true},
		{"new files would be writable", "O:BAD:P(A;OIIO;FW;;;BU)", false, false},
		{"creator owns inherited files", "O:BAD:P(A;OICIIO;FA;;;CO)", false, true},
	} {
		sd, err := windows.SecurityDescriptorFromString(tc.sddl)
		require.NoError(t, err)
		err = checkUpdatePermissions(sd, tc.ancestor, nil)
		require.Equal(t, tc.allowed, err == nil, "%s: %v", tc.name, err)
	}
}

// The unsigned test executable must fail native Authenticode verification.
func TestInstallerSignatureRejectsUnsigned(t *testing.T) {
	path, err := os.Executable()
	require.NoError(t, err)
	require.Error(t, verifyInstallerSignature(path))
}

// An official release exercises Authenticode validation and the pinned release key together.
func TestReleaseInstaller(t *testing.T) {
	path := os.Getenv("BITBOX_UPDATE_TEST_INSTALLER")
	if path == "" {
		t.Skip("set BITBOX_UPDATE_TEST_INSTALLER to an official release installer")
	}
	require.NoError(t, verifyInstallerSignature(path))
}
