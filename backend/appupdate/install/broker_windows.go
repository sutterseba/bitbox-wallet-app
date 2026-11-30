// SPDX-License-Identifier: Apache-2.0

package install

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"github.com/BitBoxSwiss/bitbox-wallet-app/backend/appupdate"
	"github.com/BitBoxSwiss/bitbox02-api-go/util/semver"
	"golang.org/x/sys/windows"
)

// NSIS and the broker use these exit codes before changing any installed files.
const (
	brokerPreflightFailed  = 73
	installerWalletRunning = 74
)

const brokerStaging = ".bitbox-update"

func installedBroker(dir string) (string, *semver.SemVer, error) {
	if err := checkInstallDirectory(dir); err != nil {
		return "", nil, err
	}
	receipt := filepath.Join(dir, "update-version.txt")
	if err := checkProtectedPath(receipt, false, nil); err != nil {
		return "", nil, err
	}
	if err := regularFile(receipt); err != nil {
		return "", nil, err
	}
	b, err := os.ReadFile(receipt)
	if err != nil {
		return "", nil, err
	}
	version := strings.TrimSpace(string(b))
	current, err := appupdate.ParseVersion(version)
	if err != nil {
		return "", nil, errors.New("invalid installed release version")
	}
	path := filepath.Join(dir, "bitbox-update-broker-"+version+".0.exe")
	if err := checkProtectedPath(path, false, nil); err != nil {
		return "", nil, err
	}
	if err := regularFile(path); err != nil {
		return "", nil, err
	}
	return path, current, verifyInstallerSignature(path)
}

// BrokerExitCode is the entry point of the installed Windows elevation broker.
// The caller can supply only the downloaded artifact and its expected version.
func BrokerExitCode(artifact, version string) int {
	err := applyWindows(artifact, version)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errWalletRunning):
		return installerWalletRunning
	case errors.Is(err, errInstallationMayBePartial):
		return 1
	default:
		return brokerPreflightFailed
	}
}

func applyWindows(artifact, version string) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("the update broker requires elevation")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Dir(self)
	if err := checkInstallDirectory(dir); err != nil {
		return err
	}
	// The same exclusive handle protects the receipt check, staging and every NSIS write.
	lockPath := filepath.Join(dir, walletLockName)
	if err := checkProtectedPath(lockPath, false, nil); err != nil {
		return err
	}
	lockName, err := windows.UTF16PtrFromString(lockPath)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(lockName, windows.GENERIC_READ, 0, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return errWalletRunning
	}
	if err != nil {
		return err
	}
	lock := os.NewFile(uintptr(handle), walletLockName)
	defer func() { _ = lock.Close() }()
	stage := filepath.Join(dir, brokerStaging)
	if err := ensureStagingPermissions(stage, "O:BAD:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)(A;OICI;RC;;;OW)"); err != nil {
		return err
	}
	path := filepath.Join(stage, "setup.exe")
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	defer func() { _ = os.Remove(path) }()
	if err := checkInstallationTree(dir); err != nil {
		return err
	}
	broker, current, err := installedBroker(dir)
	if err != nil {
		return err
	}
	if !strings.EqualFold(self, broker) {
		return errors.New("update broker does not belong to the installed release")
	}
	next, err := appupdate.ParseVersion(version)
	if err != nil || current.AtLeast(next) {
		return errors.New("update must be a newer stable release")
	}

	if err := copyWindowsInstaller(artifact, version, path); err != nil {
		return err
	}
	if err := validateInstaller(path, version); err != nil {
		return err
	}
	// NSIS requires /D to be last and unquoted, including paths containing spaces.
	cmd := exec.Command(path)
	cmd.Dir = stage
	// NSIS retains the lock even if the supervising broker exits.
	cmd.Stdin = lock
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: windows.EscapeArg(path) + " /S /UPDATE /D=" + dir}
	if err := cmd.Start(); err != nil {
		return err
	}
	if err := cmd.Wait(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return updateExitError(uint32(exit.ExitCode()))
		}
		return errors.Join(errInstallationMayBePartial, err)
	}
	return nil
}

func updateExitError(code uint32) error {
	switch code {
	case 0:
		return nil
	case installerWalletRunning:
		return errWalletRunning
	case brokerPreflightFailed:
		return errors.New("the installer could not prepare the update")
	default:
		return fmt.Errorf("%w: installer exited with code %d", errInstallationMayBePartial, code)
	}
}

func copyWindowsInstaller(source, version, target string) error {
	if err := checkInstallVolume(source); err != nil {
		return err
	}
	if filepath.Base(source) != "BitBox-"+version+"-win64-installer.exe" {
		return errors.New("invalid installer download path")
	}
	rootName, err := windows.UTF16PtrFromString(filepath.VolumeName(source) + `\`)
	if err != nil {
		return err
	}
	root, err := windows.CreateFile(rootName, windows.FILE_TRAVERSE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(root) }()
	name, err := windows.NewNTUnicodeString(source[3:])
	if err != nil {
		return err
	}
	// Resolve the user-supplied source once, beneath the open volume root.
	// Reject junctions and other reparse points in every path component.
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: root, ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	if err := windows.NtCreateFile(&handle, windows.FILE_GENERIC_READ, &attrs, &status, nil, 0, windows.FILE_SHARE_READ,
		windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0); err != nil {
		return err
	}
	in := os.NewFile(uintptr(handle), source)
	defer func() { _ = in.Close() }()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	const maxSize = 1 << 30
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxSize {
		return errors.New("invalid installer size or type")
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.CopyN(out, in, info.Size())
	return errors.Join(copyErr, out.Close())
}
