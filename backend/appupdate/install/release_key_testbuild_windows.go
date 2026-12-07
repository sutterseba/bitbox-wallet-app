// SPDX-License-Identifier: Apache-2.0

//go:build appupdatetest

package install

// The test-kit build writes its disposable certificate's SPKI pin here. An
// unconfigured test build rejects every signer, including production releases.
const releaseKey = ""
