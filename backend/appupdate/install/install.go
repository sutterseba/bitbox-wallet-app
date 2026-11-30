// SPDX-License-Identifier: Apache-2.0

// Package install verifies and installs desktop updates in an independent process.
package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/BitBoxSwiss/bitbox-wallet-app/backend/appupdate"
)

const helperName = "bitbox-app-update"

// Once an in-place installer starts, a failure can leave files from different releases.
var errInstallationMayBePartial = errors.New("installation may be incomplete")

var errWalletRunning = errors.New("BitBoxApp was reopened before installation")

// Setup and the updater hold the installation exclusively while they replace files.
var errInstallationBusy = errors.New("BitBoxApp is being installed or updated")

// Setup publishes its receipt only after it has replaced every file.
var errInstallationIncomplete = errors.New("running backend does not match the installed release")

// Keep the shared installation lock for the lifetime of the Qt process.
var walletLock *os.File

// LockRunningApp excludes replacement before the wallet initializes Qt or its backend.
func LockRunningApp() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	walletLock, err = lockRunningApp(executable)
	return err
}

// ShowStartupError tells the user why the wallet does not open after LockRunningApp
// failed. Neither a window nor the translations exist yet, so the text is English.
func ShowStartupError(err error) {
	showError(startupMessage(err))
}

func startupMessage(err error) string {
	switch {
	case errors.Is(err, errInstallationBusy):
		return "BitBoxApp is being installed or updated. Wait until this has finished, then open BitBoxApp again."
	case errors.Is(err, errInstallationIncomplete):
		return "The BitBoxApp installation is incomplete. Download and run the installer from bitbox.swiss/download before reopening BitBoxApp."
	default:
		return "BitBoxApp could not verify its installation and did not start. Please try again. If the problem persists, reinstall BitBoxApp from bitbox.swiss/download."
	}
}

type manifest struct {
	Artifact   string                    `json:"artifact"`
	Version    string                    `json:"version"`
	PID        int                       `json:"pid"`
	Executable string                    `json:"executable"`
	Arguments  []string                  `json:"arguments"`
	Messages   appupdate.InstallMessages `json:"messages"`
}

type response struct {
	Ready bool   `json:"ready"`
	Error string `json:"error,omitempty"`
}

func helperPath(executable string) string {
	name := helperName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(filepath.Dir(executable), name)
}

// Available reports whether this is an installed desktop application with its updater.
func Available() bool {
	executable, err := os.Executable()
	if err != nil || walletLock == nil || validateTarget(executable) != nil {
		return false
	}
	return regularFile(helperPath(executable)) == nil
}

// Start prepares an independent installer and returns only once it can safely wait for shutdown.
// The caller must quit the application normally after Start succeeds.
func Start(ctx context.Context, artifactPath, version string, args []string, messages appupdate.InstallMessages) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if walletLock == nil {
		return errors.New("updates require a locked installation")
	}
	if err := checkHelperSource(executable); err != nil {
		return err
	}
	m := manifest{Artifact: artifactPath, Version: version,
		PID: os.Getpid(), Executable: executable, Arguments: args, Messages: messages}
	dir := filepath.Join(filepath.Dir(artifactPath), "installer")
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	helper := filepath.Join(dir, filepath.Base(helperPath(executable)))
	if err := copyFile(helperPath(executable), helper); err != nil {
		return fmt.Errorf("stage updater: %w", err)
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	manifestPath := filepath.Join(dir, "install.json")
	if err := os.WriteFile(manifestPath, data, 0600); err != nil {
		return err
	}
	cmd := exec.Command(helper, "--manifest", manifestPath)
	detach(cmd, true)
	// The translated dialogs are shown after the wallet and its logger have exited.
	// Keep the helper's diagnostics in the private updates directory for support.
	logFile, err := os.OpenFile(filepath.Join(filepath.Dir(filepath.Dir(artifactPath)), "installer.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = logFile.Close() }()
	if err := logFile.Chmod(0600); err != nil {
		return err
	}
	cmd.Stderr = logFile
	decision, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer func() { _ = decision.Close() }()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer func() { _ = stdout.Close() }()
	if err := cmd.Start(); err != nil {
		return err
	}
	err = confirmHandoff(ctx, stdout, decision, 5*time.Minute)
	// A rejected image can produce more diagnostics than the bounded decoder
	// consumes. Release a helper blocked writing that response before waiting.
	_ = stdout.Close()
	if err != nil {
		// EOF cancels even when Ready crossed the timeout. Native verification can
		// stall, so reap an uncommitted helper before returning staging to the wallet.
		_ = decision.Close()
		timer := time.AfterFunc(5*time.Second, func() { _ = cmd.Process.Kill() })
		defer timer.Stop()
		_ = cmd.Wait()
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func confirmHandoff(ctx context.Context, stdout io.Reader, decision io.Writer, timeout time.Duration) error {
	ready := make(chan error, 1)
	go func() {
		var result response
		if err := json.NewDecoder(io.LimitReader(stdout, 8192)).Decode(&result); err != nil {
			ready <- fmt.Errorf("updater did not become ready: %w", err)
		} else if !result.Ready {
			ready <- errors.New(result.Error)
		} else {
			ready <- nil
		}
	}()
	select {
	case err := <-ready:
		if err != nil {
			return err
		}
		// This final check commits the release selected by the backend.
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err = decision.Write([]byte{1})
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(timeout):
		return errors.New("updater preparation timed out")
	}
}

func readManifest(path string) (manifest, error) {
	var m manifest
	if err := regularFile(path); err != nil {
		return m, err
	}
	file, err := os.Open(path)
	if err != nil {
		return m, err
	}
	defer func() { _ = file.Close() }()
	decoder := json.NewDecoder(io.LimitReader(file, 65536))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil {
		return m, err
	}
	if !m.Messages.Valid() || m.PID <= 1 {
		return m, errors.New("invalid installer messages or parent process")
	}
	if _, err := appupdate.ParseVersion(m.Version); err != nil {
		return m, err
	}
	for _, path := range []string{m.Artifact, m.Executable} {
		if !filepath.IsAbs(path) {
			return m, errors.New("update paths must be absolute")
		}
		if err := regularFile(path); err != nil {
			return m, err
		}
	}
	return m, validateTarget(m.Executable)
}

func regularFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("not a regular file: %s", path)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	samePath := filepath.Clean(resolved) == filepath.Clean(path)
	if runtime.GOOS == "windows" {
		samePath = strings.EqualFold(filepath.Clean(resolved), filepath.Clean(path))
	}
	if !samePath {
		return fmt.Errorf("update paths must not contain symlinks: %s", path)
	}
	return nil
}

func copyFile(source, target string) error {
	if err := regularFile(source); err != nil {
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	return errors.Join(copyErr, out.Close())
}

// Run executes the staged installer. It must run in a separate process.
func Run(path string, input io.Reader, output io.Writer) error {
	if err := closeInheritedDescriptors(); err != nil {
		return errors.Join(err, json.NewEncoder(output).Encode(response{Error: err.Error()}))
	}
	ignoreBrokenPipe()
	m, err := readManifest(path)
	if err != nil {
		return errors.Join(err, json.NewEncoder(output).Encode(response{Error: err.Error()}))
	}
	exited, installErr := m.applyAfterShutdown(filepath.Dir(path), input, output)
	if !exited {
		return installErr
	}
	// The helper has released its mount and staging lease before the wallet's
	// next startup sweep. Windows may keep its executable mapped until exit.
	if err := os.Remove(m.Artifact); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(os.Stderr, err)
	}
	switch {
	case errors.Is(installErr, errInstallationMayBePartial):
		showError(m.Messages.RepairRequired)
		return installErr
	case errors.Is(installErr, errWalletRunning):
		showError(m.Messages.WalletRunning)
	case installErr != nil:
		showError(m.Messages.InstallFailed)
	}
	launchErr := relaunch(m)
	if launchErr != nil {
		showError(m.Messages.RelaunchFailed)
	}
	return errors.Join(installErr, launchErr)
}

func (m manifest) applyAfterShutdown(dir string, input io.Reader, output io.Writer) (bool, error) {
	owner, err := appupdate.HoldDownload(filepath.Dir(dir))
	if err != nil {
		return false, errors.Join(err, json.NewEncoder(output).Encode(response{Error: err.Error()}))
	}
	defer func() { _ = owner.Close() }()
	wait, closeWait, err := watchParent(m.PID)
	if err != nil {
		return false, errors.Join(err, json.NewEncoder(output).Encode(response{Error: err.Error()}))
	}
	defer closeWait()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	committed := make(chan bool, 1)
	go func() {
		var decision [1]byte
		_, err := io.ReadFull(input, decision[:])
		ok := err == nil && decision[0] == 1
		if !ok {
			cancel()
		}
		committed <- ok
	}()
	apply, cleanup, err := prepare(ctx, m, dir)
	if err != nil {
		return false, errors.Join(err, json.NewEncoder(output).Encode(response{Error: err.Error()}))
	}
	defer cleanup()
	if err := json.NewEncoder(output).Encode(response{Ready: true}); err != nil {
		return false, err
	}
	if !<-committed {
		return false, errors.New("update installation was canceled")
	}
	if err := wait(); err != nil {
		return false, err
	}
	return true, apply()
}

func relaunch(m manifest) error {
	cmd := exec.Command(m.Executable, m.Arguments...)
	cmd.Dir = filepath.Dir(m.Executable)
	detach(cmd, false)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
