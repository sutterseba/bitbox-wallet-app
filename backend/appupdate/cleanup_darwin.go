// SPDX-License-Identifier: Apache-2.0

package appupdate

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type bundleStage struct {
	Target string `json:"target"`
	Path   string `json:"path"`
}

// CreateBundleStage records staging on the target volume before creating it. The
// caller must hold the download lease until copying, installation and cleanup finish.
func CreateBundleStage(installer, target string) (string, error) {
	stage := bundleStage{Target: target, Path: filepath.Join(filepath.Dir(target), ".bitbox-update-"+rand.Text())}
	record, err := os.CreateTemp(installer, "bundle-stage-*.json.tmp")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(record.Name()) }()
	if err := errors.Join(json.NewEncoder(record).Encode(stage), record.Sync(), record.Close()); err != nil {
		return "", err
	}
	path := filepath.Join(installer, "bundle-stage.json")
	if err := os.Rename(record.Name(), path); err != nil {
		return "", err
	}
	// Publish a complete, durable recovery record before any bundle files exist.
	dir, err := os.Open(installer)
	if err != nil {
		return "", err
	}
	if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
		return "", err
	}
	if err := os.Mkdir(stage.Path, 0700); err != nil {
		return "", errors.Join(err, os.Remove(path))
	}
	return stage.Path, nil
}

func cleanupInstaller(stage string) error {
	if err := DetachImage(stage); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(stage, "bundle-stage.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var bundle bundleStage
	if err := json.Unmarshal(data, &bundle); err != nil {
		return err
	}
	// Recovery may only remove the recorded staging sibling, never the installed
	// app or an arbitrary path. RemoveAll does not follow symlinks inside staging.
	if !filepath.IsAbs(bundle.Path) || filepath.Clean(bundle.Path) != bundle.Path ||
		!filepath.IsAbs(bundle.Target) || filepath.Clean(bundle.Target) != bundle.Target ||
		filepath.Dir(bundle.Path) != filepath.Dir(bundle.Target) || bundle.Path == bundle.Target ||
		!strings.HasPrefix(filepath.Base(bundle.Path), ".bitbox-update-") {
		return errors.New("invalid bundle staging path")
	}
	if _, err := os.Lstat(bundle.Path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	parent := filepath.Dir(bundle.Path)
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return err
	}
	if resolved != parent {
		return errors.New("bundle staging parent must not contain symlinks")
	}
	return os.RemoveAll(bundle.Path)
}

// DetachImage releases the read-only mount during normal cleanup and crash recovery.
func DetachImage(stage string) error {
	mount := filepath.Join(stage, "mount")
	var parent, mounted unix.Stat_t
	if err := unix.Lstat(mount, &mounted); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := unix.Lstat(stage, &parent); err != nil {
		return err
	}
	if parent.Dev == mounted.Dev {
		return nil
	}
	cmd := exec.Command("/usr/bin/hdiutil", "detach", mount)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	timer := time.AfterFunc(5*time.Second, func() { _ = cmd.Process.Kill() })
	defer timer.Stop()
	return cmd.Wait()
}
