// SPDX-License-Identifier: Apache-2.0

//go:build !darwin && !windows

package install

import (
	"context"
	"errors"
	"os"
	"os/exec"
)

func ignoreBrokenPipe() {}

func closeInheritedDescriptors() error { return nil }

func lockRunningApp(string) (*os.File, error) { return nil, nil }

func unsupported() error          { return errors.New("native app updates are unavailable on this platform") }
func detach(*exec.Cmd, bool)      {}
func validateTarget(string) error { return unsupported() }
func prepare(context.Context, manifest, string) (func() error, func(), error) {
	return nil, nil, unsupported()
}
func watchParent(int) (func() error, func(), error) { return nil, nil, unsupported() }
func showError(string)                              {}
