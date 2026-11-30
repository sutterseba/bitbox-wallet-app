// SPDX-License-Identifier: Apache-2.0

package install

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func testBundle(t *testing.T) (bundle, executable string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	bundle = filepath.Join(dir, "BitBox.app")
	executable = filepath.Join(bundle, "Contents", "MacOS", "BitBox")
	require.NoError(t, os.MkdirAll(filepath.Dir(executable), 0700))
	require.NoError(t, os.WriteFile(executable, []byte("app placeholder"), 0700))
	plist := `<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleExecutable</key><string>BitBox</string><key>CFBundleIdentifier</key><string>ch.shiftcrypto.wallet</string><key>CFBundleShortVersionString</key><string>4.53.0</string></dict></plist>`
	require.NoError(t, os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), []byte(plist), 0600))
	return bundle, executable
}

// The update is offered only where the swap can succeed. Replacing the bundle needs write
// access to the bundle directory itself and not only to the folder containing it, as with an
// app installed by another account. Otherwise the wallet quits for an update that then fails.
func TestValidateTargetRequiresWritableBundle(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root is refused before the permission checks")
	}
	bundle, executable := testBundle(t)
	require.NoError(t, validateTarget(executable))
	require.NoError(t, os.Chmod(bundle, 0500))
	t.Cleanup(func() { _ = os.Chmod(bundle, 0700) })
	require.ErrorIs(t, validateTarget(executable), unix.EACCES)
}

// A wallet started while the updater holds the bundle exclusively is refused with the error
// that makes the startup dialog ask the user to wait. It takes the shared lock afterwards.
func TestLockRunningAppDuringInstallation(t *testing.T) {
	bundle, executable := testBundle(t)
	updater, err := lockBundle(bundle, unix.O_EXLOCK)
	require.NoError(t, err)
	_, err = lockRunningApp(executable)
	require.ErrorIs(t, err, errInstallationBusy)
	require.NoError(t, updater.Close())
	wallet, err := lockRunningApp(executable)
	require.NoError(t, err)
	require.NotNil(t, wallet)
	require.NoError(t, wallet.Close())
}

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
// A descriptor that /dev/fd lists but cannot describe, here POSIX shared memory, does not stop it.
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
	name, err := unix.BytePtrFromString(fmt.Sprintf("/bitbox-fds-%d", os.Getpid()))
	require.NoError(t, err)
	shm, _, errno := unix.Syscall(unix.SYS_SHM_OPEN, uintptr(unsafe.Pointer(name)), uintptr(os.O_RDWR|os.O_CREATE), 0600)
	require.Zero(t, errno)
	defer func() { _ = unix.Close(int(shm)) }()
	_, _, errno = unix.Syscall(unix.SYS_SHM_UNLINK, uintptr(unsafe.Pointer(name)), 0, 0)
	require.Zero(t, errno)
	require.NoError(t, closeInheritedDescriptors())
	_, err = unix.FcntlInt(3, unix.F_GETFD, 0)
	require.ErrorIs(t, err, unix.EBADF)
	_, err = local.Stat()
	require.NoError(t, err)
	_, err = os.Stdout.Stat()
	require.NoError(t, err)
}
