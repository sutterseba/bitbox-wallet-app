// SPDX-License-Identifier: Apache-2.0

package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// Neither an unsigned bundle nor a valid ad-hoc signature can impersonate the release publisher.
func TestRejectUntrustedBundle(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	bundle := filepath.Join(dir, "BitBox.app")
	require.NoError(t, os.MkdirAll(filepath.Join(bundle, "Contents", "MacOS"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(bundle, "Contents", "MacOS", "BitBox"), []byte("unsigned"), 0700))
	plist := `<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleExecutable</key><string>BitBox</string><key>CFBundleIdentifier</key><string>ch.shiftcrypto.wallet</string><key>CFBundleShortVersionString</key><string>4.53.0</string></dict></plist>`
	require.NoError(t, os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), []byte(plist), 0600))
	require.Error(t, validateBundle(t.Context(), bundle, "4.53.0"))
	require.ErrorContains(t, validateBundle(t.Context(), bundle, "4.54.0"), "version does not match")
	executable := filepath.Join(bundle, "Contents", "MacOS", "BitBox")
	require.NoError(t, os.Remove(executable))
	require.NoError(t, copyFile("/usr/bin/true", executable))
	output, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", bundle).CombinedOutput()
	require.NoError(t, err, string(output))
	output, err = exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", bundle).CombinedOutput()
	require.NoError(t, err, string(output))
	require.Error(t, validateBundle(t.Context(), bundle, "4.53.0"))
}

// A signed release is staged while the wallet runs and swapped after it exits.
func TestReleaseDMGInstall(t *testing.T) {
	artifact := os.Getenv("BITBOX_UPDATE_TEST_DMG")
	if artifact == "" {
		t.Skip("set BITBOX_UPDATE_TEST_DMG to an official release DMG")
	}
	match := regexp.MustCompile(`^BitBox-([0-9]+\.[0-9]+\.[0-9]+)-macOS\.dmg$`).FindStringSubmatch(filepath.Base(artifact))
	require.Len(t, match, 2)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	bundle := filepath.Join(dir, "BitBox.app")
	executable := filepath.Join(bundle, "Contents", "MacOS", "BitBox")
	require.NoError(t, os.MkdirAll(filepath.Dir(executable), 0700))
	require.NoError(t, os.WriteFile(executable, []byte("old app placeholder"), 0700))
	plist := `<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleExecutable</key><string>BitBox</string><key>CFBundleIdentifier</key><string>ch.shiftcrypto.wallet</string><key>CFBundleShortVersionString</key><string>0.0.1</string></dict></plist>`
	require.NoError(t, os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), []byte(plist), 0600))
	apply, cleanup, err := prepare(t.Context(), manifest{Artifact: artifact, Version: match[1], Executable: executable}, t.TempDir())
	require.NoError(t, err)
	defer cleanup()
	wallet, err := lockBundle(bundle, unix.O_SHLOCK)
	require.NoError(t, err)
	require.ErrorIs(t, apply(), errWalletRunning)
	require.NoError(t, wallet.Close())
	require.NoError(t, apply())
	info, err := readBundleInfo(bundle)
	require.NoError(t, err)
	require.Equal(t, match[1], info.Version)
}

// The helper closes inherited descriptors while keeping its own files and handshake output open.
func TestCloseInheritedDescriptors(t *testing.T) {
	if os.Getenv("BITBOX_UPDATE_TEST_FDS") == "" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCloseInheritedDescriptors$")
		cmd.Env = append(os.Environ(), "BITBOX_UPDATE_TEST_FDS=1")
		cmd.ExtraFiles = []*os.File{os.Stdout} // inherited by the child as fd 3
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return
	}

	local, err := os.Open(os.DevNull)
	require.NoError(t, err)
	defer local.Close()
	require.NoError(t, closeInheritedDescriptors())
	_, err = unix.FcntlInt(3, unix.F_GETFD, 0)
	require.ErrorIs(t, err, unix.EBADF)
	_, err = local.Stat()
	require.NoError(t, err)
	_, err = os.Stdout.Stat()
	require.NoError(t, err)
}
