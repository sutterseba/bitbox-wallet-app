// SPDX-License-Identifier: Apache-2.0

// The Windows broker verifies and runs an installer from protected staging.
package main

import (
	"os"

	"github.com/BitBoxSwiss/bitbox-wallet-app/backend/appupdate/install"
)

func main() {
	if len(os.Args) != 3 {
		os.Exit(1)
	}
	os.Exit(install.BrokerExitCode(os.Args[1], os.Args[2]))
}
