// SPDX-License-Identifier: Apache-2.0

// The updater runs outside the installed app so its files can be replaced after shutdown.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/BitBoxSwiss/bitbox-wallet-app/backend/appupdate/install"
)

func main() {
	manifest := flag.String("manifest", "", "private installation manifest")
	flag.Parse()
	if err := install.Run(*manifest, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
