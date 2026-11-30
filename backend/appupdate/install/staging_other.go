// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package install

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/BitBoxSwiss/bitbox-wallet-app/util/config"
)

func checkHelperSource(executable string) error {
	return regularFile(helperPath(executable))
}

// StagingDirectory resolves the private local directory for native updates.
func StagingDirectory(appDir string) (string, error) {
	// Install manifests require canonical paths, including when appDir is a symlink.
	resolved, err := filepath.EvalSymlinks(appDir)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(resolved, "updates")
	if err := config.EnsurePrivateDir(dir); err != nil {
		return "", err
	}
	// Keep cleanup inside the wallet's own updates directory. EnsurePrivateDir
	// leaves user-managed symlinks untouched.
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("app update staging must be a real directory")
	}
	return filepath.Abs(dir)
}
