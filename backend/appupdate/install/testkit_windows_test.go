// SPDX-License-Identifier: Apache-2.0

//go:build appupdatetest

package install

import (
	"debug/pe"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// CI exercises the kit's trusted signatures and version resources, then proves a modified installer is rejected.
func TestWindowsUpdateKit(t *testing.T) {
	kit := os.Getenv("BITBOX_UPDATE_TEST_KIT")
	if kit == "" {
		t.Skip("set BITBOX_UPDATE_TEST_KIT to the signed Windows update test kit")
	}
	for _, version := range []string{"4.52.99", "4.53.99"} {
		t.Run(version, func(t *testing.T) {
			installer := filepath.Join(kit, "BitBox-"+version+"-win64-installer.exe")
			require.NoError(t, validateInstaller(installer, version))
			require.ErrorContains(t, validateInstaller(installer, "4.54.99"), "version does not match")
			broker := filepath.Join(kit, "bitbox-update-broker-"+version+".0.exe")
			require.NoError(t, verifyInstallerSignature(broker))

			image, err := pe.Open(installer)
			require.NoError(t, err)
			section := image.Section(".text")
			require.NotNil(t, section)
			offset := section.Offset
			require.NoError(t, image.Close())
			contents, err := os.ReadFile(installer)
			require.NoError(t, err)
			require.Less(t, uint64(offset), uint64(len(contents)))
			contents[offset] ^= 1
			tampered := filepath.Join(t.TempDir(), "tampered.exe")
			require.NoError(t, os.WriteFile(tampered, contents, 0600))
			require.Error(t, verifyInstallerSignature(tampered))
		})
	}
}
