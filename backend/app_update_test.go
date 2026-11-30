// SPDX-License-Identifier: Apache-2.0

package backend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/BitBoxSwiss/bitbox-wallet-app/backend/appupdate"
	"github.com/BitBoxSwiss/bitbox-wallet-app/backend/appupdate/install"
	"github.com/BitBoxSwiss/bitbox-wallet-app/backend/arguments"
	"github.com/BitBoxSwiss/bitbox-wallet-app/util/socksproxy"
	"github.com/BitBoxSwiss/bitbox02-api-go/util/semver"
	"github.com/stretchr/testify/require"
)

// A proxied Mac uses manual updates. A native restart receives the effective testnet mode.
func TestMacUpdateConfiguration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("macOS staging uses the wallet data directory")
	}
	native := &AppUpdateConfig{Package: appupdate.PackageDMG, Install: func(_ context.Context, _ *appupdate.Download, _ appupdate.InstallMessages, testnet bool) error {
		require.True(t, testnet)
		return nil
	}}
	b := &Backend{arguments: arguments.NewArguments(t.TempDir(), false, false, false, nil), testing: true,
		environment: environment{appUpdate: native}, updateChecker: &updateChecker{}}
	b.socksProxy = socksproxy.NewSocksProxy(true, "")
	b.configureAppUpdate()
	require.Nil(t, b.GetUpdate().Installation)
	b.socksProxy = socksproxy.NewSocksProxy(false, "")
	b.configureAppUpdate()
	require.NoError(t, b.updateChecker.install(t.Context(), nil, appupdate.InstallMessages{}))
}

// Resolve a symlinked app directory but keep staging and cleanup in a wallet-owned subdirectory.
func TestUpdateStagingDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows uses LocalAppData")
	}
	appDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	link := filepath.Join(t.TempDir(), "app")
	if err := os.Symlink(appDir, link); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	got, err := install.StagingDirectory(link)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(appDir, "updates"), got)
	require.NoError(t, os.Remove(got))
	require.NoError(t, os.Symlink(t.TempDir(), got))
	_, err = install.StagingDirectory(link)
	require.Error(t, err)
}

// A failed handoff permits a fresh download. Firmware and app installs exclude each other.
func TestAppUpdateLifecycle(t *testing.T) {
	release := &UpdateFile{NewVersion: semver.NewSemVer(4, 53, 0)}
	checker := &updateChecker{
		latest: release, installation: &AppUpdateState{Status: "available"},
		download: func(context.Context, string, string) (*appupdate.Download, error) {
			return &appupdate.Download{}, nil
		},
		install: func(context.Context, *appupdate.Download, appupdate.InstallMessages) error {
			return errors.New("could not start helper")
		},
	}
	t.Cleanup(checker.stop)
	require.True(t, checker.startDownload().Success)
	checker.downloadDone.Wait()
	ready := checker.set(release)
	require.Equal(t, "ready", ready.Installation.Status)

	checker.firmwareUpgradeLock.RLock()
	blocked := checker.installUpdate(appupdate.InstallMessages{})
	checker.firmwareUpgradeLock.RUnlock()
	require.Equal(t, "firmware-upgrade", blocked.ErrorCode)
	require.Equal(t, "install", checker.installUpdate(appupdate.InstallMessages{}).ErrorCode)
	require.Nil(t, checker.prepared)

	checker.install = func(context.Context, *appupdate.Download, appupdate.InstallMessages) error { return nil }
	require.True(t, checker.startDownload().Success)
	checker.downloadDone.Wait()
	require.True(t, checker.installUpdate(appupdate.InstallMessages{}).Success)
	require.False(t, checker.firmwareUpgradeLock.TryRLock())
	require.Equal(t, "installing", checker.get().Installation.Status)
	require.Equal(t, "ready", ready.Installation.Status, "previous snapshots are immutable")
}

// A newer announcement cancels native preparation and becomes available for download.
func TestAppUpdateSupersededDuringPreparation(t *testing.T) {
	next := &UpdateFile{NewVersion: semver.NewSemVer(4, 54, 0)}
	checker := &updateChecker{
		latest: &UpdateFile{NewVersion: semver.NewSemVer(4, 53, 0)}, prepared: &appupdate.Download{},
		installation: &AppUpdateState{Status: "ready"},
	}
	checker.install = func(ctx context.Context, _ *appupdate.Download, _ appupdate.InstallMessages) error {
		checker.set(next)
		return ctx.Err()
	}
	require.Equal(t, "unavailable", checker.installUpdate(appupdate.InstallMessages{}).ErrorCode)
	require.Equal(t, "available", checker.get().Installation.Status)
	require.Same(t, next, checker.get().Update)
	require.Nil(t, checker.prepared)
}

// Refreshing an active download reuses it; withdrawing the release prevents installation
// even if the transfer finishes successfully after cancellation.
func TestAppUpdateWithdrawnDuringDownload(t *testing.T) {
	release := &UpdateFile{NewVersion: semver.NewSemVer(4, 53, 0)}
	finish := make(chan struct{})
	var downloads atomic.Int32
	checker := &updateChecker{
		latest: release, installation: &AppUpdateState{Status: "available"},
		download: func(context.Context, string, string) (*appupdate.Download, error) {
			downloads.Add(1)
			<-finish
			return &appupdate.Download{}, nil
		},
	}
	require.True(t, checker.startDownload().Success)
	refreshed := checker.set(release)
	repeated := checker.startDownload()
	checker.set(nil)
	close(finish)
	checker.downloadDone.Wait()
	require.Equal(t, "downloading", refreshed.Installation.Status)
	require.True(t, repeated.Success)
	require.EqualValues(t, 1, downloads.Load())
	require.Nil(t, checker.prepared)
}

// Closing the app cancels in-flight network work and waits for staging cleanup before returning.
func TestAppUpdateShutdownCancelsDownload(t *testing.T) {
	var canceled atomic.Bool
	checker := &updateChecker{
		latest: &UpdateFile{NewVersion: semver.NewSemVer(4, 53, 0)}, installation: &AppUpdateState{Status: "available"},
		download: func(ctx context.Context, _, _ string) (*appupdate.Download, error) {
			<-ctx.Done()
			canceled.Store(true)
			return nil, ctx.Err()
		},
	}
	require.True(t, checker.startDownload().Success)
	checker.stop()
	require.True(t, canceled.Load(), "shutdown must wait for the download to stop")
	require.False(t, checker.startDownload().Success)
}
