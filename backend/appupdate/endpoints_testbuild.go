// SPDX-License-Identifier: Apache-2.0

//go:build appupdatetest

package appupdate

// UpdateURL points test builds at the local Windows update fixture.
const UpdateURL = "http://127.0.0.1:18453/desktop.json"

const releaseDownloads = "http://127.0.0.1:18453/download/v"
