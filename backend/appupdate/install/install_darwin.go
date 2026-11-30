// SPDX-License-Identifier: Apache-2.0

package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/BitBoxSwiss/bitbox-wallet-app/backend/appupdate"
	"golang.org/x/mod/semver"
	"golang.org/x/sys/unix"
)

const bundleID = "ch.shiftcrypto.wallet"

func ignoreBrokenPipe() { signal.Ignore(syscall.SIGPIPE) }

// Qt can leave native sockets without close-on-exec. They must not keep the old app's
// listeners or connections alive through the helper and the subsequent relaunch.
func closeInheritedDescriptors() error {
	// List the names only. Reading the entry types stats every descriptor, which the
	// kernel refuses for descriptor types that /dev/fd cannot describe.
	dir, err := os.Open("/dev/fd")
	if err != nil {
		return err
	}
	names, err := dir.Readdirnames(-1)
	_ = dir.Close()
	if err != nil {
		return err
	}
	for _, name := range names {
		fd, err := strconv.Atoi(name)
		if err != nil || fd < 3 {
			continue
		}
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if errors.Is(err, unix.EBADF) {
			continue
		}
		if err != nil {
			return err
		}
		// The Go runtime's own descriptors have CLOEXEC set. Preserve those and the
		// standard streams, including stdout used for the readiness handshake.
		if flags&unix.FD_CLOEXEC == 0 {
			if err := unix.Close(fd); err != nil && !errors.Is(err, unix.EBADF) {
				return err
			}
		}
	}
	return nil
}

func detach(cmd *exec.Cmd, _ bool) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func bundlePath(executable string) (string, error) {
	bundle := filepath.Dir(filepath.Dir(filepath.Dir(executable)))
	if !strings.HasSuffix(bundle, ".app") || filepath.Join(bundle, "Contents", "MacOS", "BitBox") != executable {
		return "", errors.New("updates require an installed BitBox.app bundle")
	}
	return bundle, nil
}

func lockBundle(path string, mode int) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NONBLOCK|mode, 0)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return nil, errWalletRunning
	}
	if err != nil {
		return nil, err
	}
	held, err := f.Stat()
	current, statErr := os.Stat(path)
	if err != nil || statErr != nil || !os.SameFile(held, current) {
		_ = f.Close()
		return nil, errors.New("installation changed during startup")
	}
	return f, nil
}

func lockRunningApp(executable string) (*os.File, error) {
	bundle, err := bundlePath(executable)
	if err != nil {
		return nil, nil
	}
	lock, err := lockBundle(bundle, unix.O_SHLOCK)
	switch {
	case errors.Is(err, unix.ENOTSUP), errors.Is(err, unix.EOPNOTSUPP):
		// The wallet runs from a volume without lock support, but cannot update there.
		return nil, nil
	case errors.Is(err, errWalletRunning):
		// Only the updater takes the lock exclusively.
		return nil, errInstallationBusy
	}
	return lock, err
}

type bundleInfo struct {
	Identifier string `json:"CFBundleIdentifier"`
	Executable string `json:"CFBundleExecutable"`
	Version    string `json:"CFBundleShortVersionString"`
	MinimumOS  string `json:"LSMinimumSystemVersion"`
}

func readBundleInfo(bundle string) (*bundleInfo, error) {
	if err := regularFile(filepath.Join(bundle, "Contents", "MacOS", "BitBox")); err != nil {
		return nil, err
	}
	out, err := exec.Command("/usr/bin/plutil", "-convert", "json", "-o", "-", filepath.Join(bundle, "Contents", "Info.plist")).Output()
	if err != nil {
		return nil, err
	}
	var info bundleInfo
	if err := json.Unmarshal(out, &info); err != nil {
		return nil, err
	}
	if info.Identifier != bundleID || info.Executable != "BitBox" {
		return nil, errors.New("installation is not the BitBoxApp bundle")
	}
	return &info, nil
}

func validateTarget(executable string) error {
	if os.Geteuid() == 0 {
		return errors.New("in-app updates require an unprivileged process")
	}
	bundle, err := bundlePath(executable)
	if err != nil {
		return err
	}
	if _, err := readBundleInfo(bundle); err != nil {
		return err
	}
	var filesystem unix.Statfs_t
	if err := unix.Statfs(filepath.Dir(bundle), &filesystem); err != nil {
		return err
	}
	if filesystem.Flags&unix.MNT_RDONLY != 0 || strings.Contains(executable, "/AppTranslocation/") {
		return errors.New("move BitBoxApp to a writable volume before updating")
	}
	// The swap moves the bundle to another directory, which needs write access to the
	// bundle itself as well as to the directory containing it.
	if err := unix.Access(bundle, unix.W_OK); err != nil {
		return err
	}
	return unix.Access(filepath.Dir(bundle), unix.W_OK|unix.X_OK)
}

func validateBundle(ctx context.Context, bundle, version string) error {
	info, err := readBundleInfo(bundle)
	if err != nil {
		return err
	}
	if info.Version != version {
		return errors.New("downloaded app version does not match the selected release")
	}
	// Assessment lets Gatekeeper obtain the release ticket. The explicit notarized
	// requirement below also covers machines with a local policy exception.
	if out, err := exec.CommandContext(ctx, "/usr/sbin/spctl", "--assess", "--type", "execute", bundle).CombinedOutput(); err != nil {
		return fmt.Errorf("macOS distribution assessment: %s: %w", strings.TrimSpace(string(out)), err)
	}
	// The intermediate and leaf extensions identify a Developer ID Application signature.
	const requirement = `identifier "ch.shiftcrypto.wallet" and anchor apple generic` +
		` and certificate 1[field.1.2.840.113635.100.6.2.6] exists` +
		` and certificate leaf[field.1.2.840.113635.100.6.1.13] exists and certificate leaf[subject.OU] = "XK248TQN88"`
	if out, err := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", "-R", "="+requirement+" and notarized", bundle).CombinedOutput(); err != nil {
		return fmt.Errorf("invalid application code signature: %s: %w", strings.TrimSpace(string(out)), err)
	}
	// The signed plist records the deployment target used to build BitBox.app.
	system, err := unix.Sysctl("kern.osproductversion")
	if err != nil {
		return err
	}
	if minimum := info.MinimumOS; minimum != "" && (!semver.IsValid("v"+minimum) || semver.Compare("v"+system, "v"+minimum) < 0) {
		return fmt.Errorf("update requires macOS %s (this Mac: %s)", minimum, system)
	}
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x86_64"
	}
	if err := exec.CommandContext(ctx, "/usr/bin/codesign", "--display", "--architecture", arch, bundle).Run(); err != nil {
		return fmt.Errorf("update does not contain the running architecture %s: %w", arch, err)
	}
	return nil
}

func prepare(ctx context.Context, m manifest, dir string) (func() error, func(), error) {
	target, err := bundlePath(m.Executable)
	if err != nil {
		return nil, nil, err
	}
	mount := filepath.Join(dir, "mount")
	if err := os.Mkdir(mount, 0700); err != nil {
		return nil, nil, err
	}
	defer func() {
		if err := appupdate.DetachImage(dir); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}()
	if out, err := exec.CommandContext(ctx, "/usr/bin/hdiutil", "attach", "-readonly", "-nobrowse", "-noautoopen",
		"-mountpoint", mount, m.Artifact).CombinedOutput(); err != nil {
		return nil, nil, fmt.Errorf("mount update: %s: %w", strings.TrimSpace(string(out)), err)
	}

	// Stage on the target volume so the entire signed bundle can be swapped atomically.
	stage, err := appupdate.CreateBundleStage(dir, target)
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() {
		if err := os.RemoveAll(stage); err != nil {
			fmt.Fprintf(os.Stderr, "remove update staging %s: %v\n", stage, err)
		}
	}
	staged := filepath.Join(stage, "BitBox.app")
	if out, err := exec.CommandContext(ctx, "/usr/bin/ditto", filepath.Join(mount, "BitBox.app"), staged).CombinedOutput(); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("copy update: %s: %w", strings.TrimSpace(string(out)), err)
	}
	if err := validateBundle(ctx, staged, m.Version); err != nil {
		cleanup()
		return nil, nil, err
	}
	return func() error {
		lock, err := lockBundle(target, unix.O_EXLOCK)
		if err != nil {
			return err
		}
		defer func() { _ = lock.Close() }()
		info, err := readBundleInfo(target)
		if err != nil {
			return err
		}
		current := "v" + info.Version
		if !semver.IsValid(current) || semver.Compare(current, "v"+m.Version) >= 0 {
			return errors.New("update must be newer than the installed app")
		}
		return unix.RenamexNp(staged, target, unix.RENAME_SWAP)
	}, cleanup, nil
}

func watchParent(pid int) (func() error, func(), error) {
	fd, err := unix.Kqueue()
	if err != nil {
		return nil, nil, err
	}
	closeWait := func() { _ = unix.Close(fd) }
	change := unix.Kevent_t{Ident: uint64(pid), Filter: unix.EVFILT_PROC,
		Flags: unix.EV_ADD | unix.EV_ENABLE | unix.EV_ONESHOT, Fflags: unix.NOTE_EXIT}
	if _, err := unix.Kevent(fd, []unix.Kevent_t{change}, nil, nil); err != nil {
		closeWait()
		return nil, nil, err
	}
	return func() error {
		events := make([]unix.Kevent_t, 1)
		for {
			_, err := unix.Kevent(fd, nil, events, nil)
			if !errors.Is(err, unix.EINTR) {
				return err
			}
		}
	}, closeWait, nil
}

func showError(message string) {
	_ = exec.Command("/usr/bin/osascript", "-e",
		`on run argv
display alert "BitBoxApp" message (item 1 of argv) as critical
end run`, message).Run()
}
