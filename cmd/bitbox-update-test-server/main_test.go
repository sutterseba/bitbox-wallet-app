// SPDX-License-Identifier: Apache-2.0

//go:build appupdatetest

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// The announcement and download routes agree on the mock version and deliver the exact installer bytes.
func TestFixtureUpdate(t *testing.T) {
	installer := filepath.Join(t.TempDir(), installerName)
	payload := []byte("mock installer contents")
	require.NoError(t, os.WriteFile(installer, payload, 0600))
	handler, err := fixtureHandler(installer)
	require.NoError(t, err)
	server := httptest.NewServer(handler)
	defer server.Close()
	response, err := server.Client().Get(server.URL + "/desktop.json?c=0")
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	var announcement struct {
		Version     string `json:"version"`
		Description string `json:"description"`
	}
	require.NoError(t, json.NewDecoder(response.Body).Decode(&announcement))
	require.Equal(t, targetVersion, announcement.Version)
	require.Contains(t, announcement.Description, "TEST")
	response, err = server.Client().Get(server.URL + "/download/v" + announcement.Version + "/BitBox-" + announcement.Version + "-win64-installer.exe")
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	data, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, payload, data)
}

// Only the two fixture routes are exposed; unrelated files, other versions and writes are rejected.
func TestFixtureRejectsUnexpectedRequests(t *testing.T) {
	dir := t.TempDir()
	installer := filepath.Join(dir, installerName)
	require.NoError(t, os.WriteFile(installer, []byte("installer"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "private.key"), []byte("private"), 0600))
	handler, err := fixtureHandler(installer)
	require.NoError(t, err)
	for _, path := range []string{"/", "/private.key", "/download/v4.52.99/BitBox-4.52.99-win64-installer.exe", "/download/v4.53.99/../../private.key"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusNotFound, response.Code, path)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, installerURL, nil))
	require.Equal(t, http.StatusMethodNotAllowed, response.Code)
	require.Equal(t, "GET, HEAD", response.Header().Get("Allow"))
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodHead, "/desktop.json", nil))
	require.Equal(t, http.StatusOK, response.Code)
	require.Empty(t, response.Body.String())
}

// The server must fail before announcing an update when its bundled installer is absent or unusable.
func TestFixtureRequiresInstaller(t *testing.T) {
	dir := t.TempDir()
	_, err := fixtureHandler(dir)
	require.Error(t, err)
	installer := filepath.Join(dir, installerName)
	_, err = fixtureHandler(installer)
	require.Error(t, err)
	require.NoError(t, os.WriteFile(installer, nil, 0600))
	_, err = fixtureHandler(installer)
	require.Error(t, err)
}
