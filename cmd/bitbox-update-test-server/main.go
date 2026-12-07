// SPDX-License-Identifier: Apache-2.0

//go:build appupdatetest

// This local fixture serves only the mock Windows release included in its test kit.
package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const (
	listenAddress = "127.0.0.1:18453"
	targetVersion = "4.53.99"
	installerName = "BitBox-" + targetVersion + "-win64-installer.exe"
	installerURL  = "/download/v" + targetVersion + "/" + installerName
	updateFeed    = `{"version":"` + targetVersion + `","description":"Windows updater TEST: install the mock 4.53.99 build. This is not a production release."}`
)

func fixtureHandler(installer string) (http.Handler, error) {
	info, err := os.Stat(installer)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, errors.New("the test kit must contain a nonempty update installer")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/desktop.json" && r.URL.Path != installerURL {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path == "/desktop.json" {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(updateFeed))
			}
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeFile(w, r, installer)
	}), nil
}

func run() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	handler, err := fixtureHandler(filepath.Join(filepath.Dir(executable), installerName))
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", listenAddress)
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()
	fmt.Printf("Windows updater TEST fixture listening on http://%s\nKeep this window open while testing.\n", listenAddress)
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	return server.Serve(listener)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
