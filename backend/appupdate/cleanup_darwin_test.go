// SPDX-License-Identifier: Apache-2.0

package appupdate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func bundleStageDownload(t *testing.T) (*Download, string, string) {
	t.Helper()
	download, err := newDownload(t.TempDir(), "artifact", "1.0.0")
	require.NoError(t, err)
	t.Cleanup(download.Release)
	installer := filepath.Join(download.dir, "installer")
	require.NoError(t, os.Mkdir(installer, 0700))
	parent, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	target := filepath.Join(parent, "BitBox.app")
	require.NoError(t, os.Mkdir(target, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(target, "installed"), []byte("current app"), 0600))
	stage, err := CreateBundleStage(installer, target)
	require.NoError(t, err)
	return download, target, stage
}

// Startup preserves partial bundle copies while either process holds a lease, then reclaims them.
func TestCleanupAbandonedBundleStage(t *testing.T) {
	download, target, stage := bundleStageDownload(t)
	partial := filepath.Join(stage, "BitBox.app", "Contents", "MacOS", "BitBox")
	require.NoError(t, os.MkdirAll(filepath.Dir(partial), 0700))
	require.NoError(t, os.WriteFile(partial, []byte("partial copy"), 0700))
	root := filepath.Dir(download.dir)
	require.NoError(t, CleanupAbandonedDownloads(root))
	require.FileExists(t, partial)
	helper, err := HoldDownload(download.dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = helper.Close() })
	download.Release()
	require.NoError(t, CleanupAbandonedDownloads(root))
	require.FileExists(t, partial)
	require.NoError(t, helper.Close())
	require.NoError(t, CleanupAbandonedDownloads(root))
	require.NoDirExists(t, stage)
	require.NoDirExists(t, download.dir)
	require.NoFileExists(t, download.dir+".lock")
	require.FileExists(t, filepath.Join(target, "installed"))
}

// A helper may finish bundle cleanup before crashing; recovery still removes its private download.
func TestCleanupMissingBundleStage(t *testing.T) {
	download, target, stage := bundleStageDownload(t)
	require.NoError(t, os.RemoveAll(stage))
	download.Release()
	require.NoError(t, CleanupAbandonedDownloads(filepath.Dir(download.dir)))
	require.NoDirExists(t, download.dir)
	require.FileExists(t, filepath.Join(target, "installed"))
}

// Invalid records cannot delete installed or unrelated files, and remain available for a later retry.
func TestCleanupRejectsInvalidBundleStage(t *testing.T) {
	for _, scenario := range []string{"target", "unrelated", "outside", "relative", "unclean", "symlink parent", "malformed"} {
		t.Run(scenario, func(t *testing.T) {
			download, target, stage := bundleStageDownload(t)
			record := filepath.Join(download.dir, "installer", "bundle-stage.json")
			original, err := os.ReadFile(record)
			require.NoError(t, err)
			victim := filepath.Join(filepath.Dir(target), "unrelated")
			require.NoError(t, os.Mkdir(victim, 0700))
			path := stage
			switch scenario {
			case "target":
				path = target
			case "unrelated":
				path = victim
			case "outside":
				victim = filepath.Join(t.TempDir(), ".bitbox-update-outside")
				require.NoError(t, os.Mkdir(victim, 0700))
				path = victim
			case "relative":
				path = filepath.Base(stage)
			case "unclean":
				path = filepath.Dir(stage) + "/./" + filepath.Base(stage)
			case "symlink parent":
				link := filepath.Join(t.TempDir(), "applications")
				require.NoError(t, os.Symlink(filepath.Dir(target), link))
				path = filepath.Join(link, filepath.Base(stage))
				target = filepath.Join(link, filepath.Base(target))
			}
			data, err := json.Marshal(map[string]string{"target": target, "path": path})
			require.NoError(t, err)
			if scenario == "malformed" {
				data = []byte("{")
			}
			require.NoError(t, os.WriteFile(record, data, 0600))
			download.Release()
			require.Error(t, CleanupAbandonedDownloads(filepath.Dir(download.dir)))
			require.DirExists(t, stage)
			require.DirExists(t, victim)
			require.FileExists(t, filepath.Join(target, "installed"))
			require.FileExists(t, record)
			require.FileExists(t, download.dir+".lock")
			require.NoError(t, os.WriteFile(record, original, 0600))
			require.NoError(t, CleanupAbandonedDownloads(filepath.Dir(download.dir)))
			require.NoDirExists(t, stage)
			require.NoDirExists(t, download.dir)
			require.DirExists(t, victim)
			require.FileExists(t, filepath.Join(target, "installed"))
		})
	}
}

// Replacing staging with a symlink must only unlink that symlink, never its destination.
func TestCleanupBundleStageSymlink(t *testing.T) {
	download, target, stage := bundleStageDownload(t)
	require.NoError(t, os.Remove(stage))
	require.NoError(t, os.Symlink(target, stage))
	download.Release()
	require.NoError(t, CleanupAbandonedDownloads(filepath.Dir(download.dir)))
	_, err := os.Lstat(stage)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.FileExists(t, filepath.Join(target, "installed"))
	require.NoDirExists(t, download.dir)
}
