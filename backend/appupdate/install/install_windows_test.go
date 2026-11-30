// SPDX-License-Identifier: Apache-2.0

package install

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/BitBoxSwiss/bitbox-wallet-app/backend/versioninfo"
	"github.com/stretchr/testify/require"
)

// The wallet takes the lock only in a complete installation of its own release. A start
// after an interrupted setup is refused with the error that selects the startup dialog
// asking the user to run the installer again.
func TestLockRunningApp(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "BitBox.exe")
	lock, err := lockRunningApp(executable)
	require.NoError(t, err)
	require.Nil(t, lock)

	require.NoError(t, os.WriteFile(filepath.Join(dir, walletLockName), nil, 0600))
	_, err = lockRunningApp(executable)
	require.ErrorIs(t, err, errInstallationIncomplete)
	receipt := filepath.Join(dir, "update-version.txt")
	require.NoError(t, os.WriteFile(receipt, []byte("incomplete"), 0600))
	_, err = lockRunningApp(executable)
	require.ErrorIs(t, err, errInstallationIncomplete)

	require.NoError(t, os.WriteFile(receipt, []byte(versioninfo.Version.String()), 0600))
	lock, err = lockRunningApp(executable)
	require.NoError(t, err)
	require.NotNil(t, lock)
	require.NoError(t, lock.Close())
}
